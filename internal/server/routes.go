package server

import (
	"net/http"
	"strings"

	"musicstream/internal/auth"
)

// Handler returns the complete HTTP handler: every route, wrapped in the
// authentication middleware.
//
// Patterns use Go 1.22+ routing: "POST /api/plays" only matches POST, and the
// mux answers any other method with 405 Method Not Allowed by itself.
// "{id}" is a path wildcard read with r.PathValue("id"), and "/{$}" matches
// exactly "/" and nothing below it.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// pages and public files
	mux.HandleFunc("GET /{$}", s.handleIndex)
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("POST /login", s.handleLogin)
	mux.HandleFunc("POST /logout", s.handleLogout)
	mux.HandleFunc("GET /favicon.svg", s.handleFavicon)
	mux.Handle("GET /static/", s.staticHandler())

	// media and playback
	mux.HandleFunc("GET /api/songs/{id}/stream", s.handleStream)
	mux.HandleFunc("POST /api/plays", s.handleRecordPlay)
	mux.HandleFunc("PUT /api/playback", s.handleSavePlayback)

	// playlists
	mux.HandleFunc("GET /api/playlists", s.handleListPlaylists)
	mux.HandleFunc("POST /api/playlists", s.handleCreatePlaylist)
	mux.HandleFunc("DELETE /api/playlists/{id}", s.handleDeletePlaylist)
	mux.HandleFunc("POST /api/playlists/{id}/songs", s.handleAddToPlaylist)
	mux.HandleFunc("DELETE /api/playlists/{id}/songs/{songId}", s.handleRemoveFromPlaylist)

	return auth.Middleware(s.sessions, isPublicPath, s.notFoundPage(mux))
}

// isPublicPath lists what can be fetched without logging in.
// Static files (CSS, JS, icons) contain nothing private.
func isPublicPath(path string) bool {
	return path == "/login" || path == "/favicon.svg" || strings.HasPrefix(path, "/static/")
}

func (s *Server) staticHandler() http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Embedded files have no modification time, so the browser can't ask
		// "has this changed?". no-cache means "check with the server every
		// time"; the files are small. (Hashed file names will fix this later.)
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, s.static, "logo.svg")
}
