// Package server is the HTTP layer: routing, handlers, and page rendering.
// All the state a handler needs lives on the Server struct instead of in
// package-level globals, so tests can build as many independent servers as
// they like.
package server

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"time"

	"musicstream/internal/ads"
	"musicstream/internal/auth"
	"musicstream/internal/cover"
	"musicstream/internal/store"
	"musicstream/web"
)

const (
	loginRateLimit  = 40 // attempts per IP...
	loginRateWindow = time.Minute
	maxFormBytes    = 4096 // ...and the largest form body any endpoint accepts

	keyRateLimit  = 60 // HLS keys per user per minute: one per song played, so this is generous
	keyRateWindow = time.Minute
)

// Config is what the server needs from the config file.
type Config struct {
	HLSDir string   // where the transcode command wrote encrypted chunks
	FFmpeg string   // ffmpeg program, used to pull cover art out of song files
	Ads    []ads.Ad // ads for free accounts; none means ads are off
}

// Server holds everything the handlers share.
type Server struct {
	store         *store.Store
	auth          *auth.Service
	loginLimiter  *auth.RateLimiter
	loginThrottle *auth.LoginThrottle // slows guessing on one username
	keyLimiter    *auth.RateLimiter
	media         *auth.MediaSigner // signs the expiring ?t= tokens on media URLs
	hlsDir        string
	covers        *cover.Extractor // cover art, cached in hls_dir/covers
	ads           []ads.Ad         // ad files (handlers_ads.go)
	adGate        *ads.Gate        // counts free listeners' songs between ads
	templates     *template.Template
	assets        assets // static files, hashed and pre-compressed
	log           *slog.Logger
}

// New builds a Server. Templates are parsed once here rather than on every request.
func New(st *store.Store, authService *auth.Service, cfg Config, logger *slog.Logger) (*Server, error) {
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	files, err := loadAssets(static)
	if err != nil {
		return nil, fmt.Errorf("load static files: %w", err)
	}
	// {{asset "app.js"}} in a template becomes /static/app.js?v=<hash>.
	templates, err := template.New("").Funcs(template.FuncMap{"asset": files.URL}).
		ParseFS(web.FS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	// A separate secret from the one that signs login tokens: each key has
	// one job, so leaking or rotating one doesn't affect the other.
	mediaSecret, err := st.Secret(context.Background(), "media_token_hs256", 32)
	if err != nil {
		return nil, fmt.Errorf("load media token secret: %w", err)
	}
	return &Server{
		store:         st,
		auth:          authService,
		loginLimiter:  auth.NewRateLimiter(loginRateLimit, loginRateWindow),
		loginThrottle: auth.NewLoginThrottle(),
		keyLimiter:    auth.NewRateLimiter(keyRateLimit, keyRateWindow),
		media:         auth.NewMediaSigner(mediaSecret),
		hlsDir:        cfg.HLSDir,
		covers:        cover.New(cfg.FFmpeg, filepath.Join(cfg.HLSDir, "covers"), coverJobs),
		ads:           cfg.Ads,
		adGate:        ads.NewGate(ads.SongsPerAd),
		templates:     templates,
		assets:        files,
		log:           logger,
	}, nil
}

// ListenAndServe serves HTTP on addr until ctx is cancelled (Ctrl+C), then
// shuts down gracefully: it stops accepting connections and gives requests
// in flight a few seconds to finish.
func (s *Server) ListenAndServe(ctx context.Context, addr string) error {
	srv := &http.Server{
		Addr:    addr,
		Handler: s.Handler(),
		// A client must send its request headers within 10s. Without this, a
		// client that sends one byte at a time can hold a connection open
		// forever, and many such clients exhaust the server ("Slowloris").
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout on purpose: sending a long video legitimately takes
		// longer than any fixed limit.
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelWarn),
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.ListenAndServe() }()
	s.log.Info("music server started", "url", "http://localhost"+addr)
	if s.auth.UserCount() == 0 {
		s.log.Warn("no accounts exist yet; create an admin with: musicstream add-user --admin <name>")
	}

	select {
	case err := <-serveErr:
		return err // could not listen, e.g. the port is already in use
	case <-ctx.Done():
	}

	s.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// Some connections (a long stream) didn't finish in time; cut them off.
		srv.Close()
	}
	if err := <-serveErr; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
