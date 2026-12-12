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
	"time"

	"musicstream/internal/auth"
	"musicstream/internal/store"
	"musicstream/web"
)

const (
	sessionLifetime = 24 * time.Hour
	loginRateLimit  = 40 // attempts per IP...
	loginRateWindow = time.Minute
	maxFormBytes    = 4096 // ...and the largest form body any endpoint accepts
)

// Config is what the server needs from the config file.
type Config struct {
	MediaRoots      []string
	CredentialsFile string
}

// Server holds everything the handlers share.
type Server struct {
	store           *store.Store
	sessions        *auth.Sessions
	loginLimiter    *auth.RateLimiter
	credentialsFile string
	mediaRoots      []string
	templates       *template.Template
	static          fs.FS
	log             *slog.Logger
}

// New builds a Server. Templates are parsed once here rather than on every request.
func New(st *store.Store, cfg Config, logger *slog.Logger) (*Server, error) {
	templates, err := template.ParseFS(web.FS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	static, err := fs.Sub(web.FS, "static")
	if err != nil {
		return nil, err
	}
	return &Server{
		store:           st,
		sessions:        auth.NewSessions(sessionLifetime),
		loginLimiter:    auth.NewRateLimiter(loginRateLimit, loginRateWindow),
		credentialsFile: cfg.CredentialsFile,
		mediaRoots:      cfg.MediaRoots,
		templates:       templates,
		static:          static,
		log:             logger,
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
