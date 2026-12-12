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
	mux.HandleFunc("GET /account", s.handleAccountPage)
	mux.HandleFunc("GET /admin", s.handleAdminPage)
	mux.HandleFunc("GET /favicon.svg", s.handleFavicon)
	mux.Handle("GET /static/", s.staticHandler())

	// sessions and accounts
	mux.HandleFunc("POST /api/auth/refresh", s.handleRefresh)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("PUT /api/account/password", s.handleChangePassword)
	mux.HandleFunc("POST /api/account/logout-all", s.handleLogoutEverywhere)

	// admin
	mux.HandleFunc("GET /api/admin/users", s.handleListUsers)
	mux.HandleFunc("POST /api/admin/users", s.handleCreateUser)
	mux.HandleFunc("PATCH /api/admin/users/{id}", s.handleUpdateUser)
	mux.HandleFunc("PUT /api/admin/users/{id}/password", s.handleResetPassword)
	mux.HandleFunc("DELETE /api/admin/users/{id}", s.handleDeleteUser)

	// media and playback
	mux.HandleFunc("GET /api/songs/{id}/stream", s.handleStream) // redirects to /file?t=
	mux.HandleFunc("GET /api/songs/{id}/file", s.handleFile)
	mux.HandleFunc("GET /api/songs/{id}/hls/master.m3u8", s.handleHLSMaster)
	mux.HandleFunc("GET /api/songs/{id}/hls/key", s.handleHLSKey)
	mux.HandleFunc("GET /api/songs/{id}/hls/{playlist}", s.handleHLSPlaylist) // 64.m3u8, 128.m3u8...
	mux.HandleFunc("GET /hls/{id}/{kbps}/{chunk}", s.handleHLSChunk)
	mux.HandleFunc("POST /api/plays", s.handleRecordPlay)
	mux.HandleFunc("PUT /api/playback", s.handleSavePlayback)

	// queue
	mux.HandleFunc("GET /api/queue", s.handleGetQueue)
	mux.HandleFunc("PUT /api/queue", s.handleSaveQueue)

	// playlists
	mux.HandleFunc("GET /api/playlists", s.handleListPlaylists)
	mux.HandleFunc("POST /api/playlists", s.handleCreatePlaylist)
	mux.HandleFunc("DELETE /api/playlists/{id}", s.handleDeletePlaylist)
	mux.HandleFunc("POST /api/playlists/{id}/songs", s.handleAddToPlaylist)
	mux.HandleFunc("DELETE /api/playlists/{id}/songs/{songId}", s.handleRemoveFromPlaylist)

	return auth.Middleware(s.auth, isPublicPath, s.notFoundPage(mux))
}

// isPublicPath lists what can be fetched without an access token.
// Static files (CSS, JS, icons) contain nothing private, and the refresh
// endpoint authenticates with the refresh cookie instead. HLS chunks are
// checked by their own signed ?t= token, and are encrypted anyway.
func isPublicPath(path string) bool {
	return path == "/login" || path == "/favicon.svg" || path == "/api/auth/refresh" ||
		strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/hls/")
}

func (s *Server) staticHandler() http.Handler {
	files := http.StripPrefix("/static/", http.FileServerFS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Embedded files have no modification time, so the browser can't ask
		// "has this changed?". no-cache means "check with the server every
		// time"; the files are small. (Hashed file names will fix this later.)
		// Vendored libraries have their version in the file name, so a given
		// name never changes and can be cached for a year.
		if strings.HasPrefix(r.URL.Path, "/static/vendor/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, s.static, "logo.svg")
}
