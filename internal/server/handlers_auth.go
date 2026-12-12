package server

// Login, logout and token refresh.
//
//   GET  /login              the login form
//   POST /login              username + password (HTML form) -> cookies, redirect
//   POST /logout             end this device's login
//   POST /api/auth/refresh   refresh cookie -> new access (+ refresh) cookie
//   GET  /api/me             who am I? Used by the page to re-check its session

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"musicstream/internal/auth"
)

type loginPage struct {
	Message string
	Next    string
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	next := auth.SafeNextPath(r.URL.Query().Get("next"))
	s.render(w, http.StatusOK, "login.html", loginPage{Next: next})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if allowed, retryAfter := s.loginLimiter.Allow(r.RemoteAddr); !allowed {
		// Retry-After tells the client how many whole seconds to wait (rounded up).
		seconds := max(1, int((retryAfter+time.Second-1)/time.Second))
		w.Header().Set("Retry-After", fmt.Sprint(seconds))
		http.Error(w, "Too many login attempts", http.StatusTooManyRequests)
		return
	}

	next := auth.SafeNextPath(r.URL.Query().Get("next"))
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		s.render(w, http.StatusBadRequest, "login.html", loginPage{"Invalid login request.", next})
		return
	}
	next = auth.SafeNextPath(r.Form.Get("next"))
	username := strings.TrimSpace(r.Form.Get("username"))

	_, tokens, err := s.auth.Login(r.Context(), username, r.Form.Get("password"))
	if errors.Is(err, auth.ErrBadCredentials) {
		s.render(w, http.StatusUnauthorized, "login.html", loginPage{"Invalid username or password.", next})
		return
	}
	if err != nil {
		s.serverError(w, "Could not log in", err)
		return
	}
	auth.SetAuthCookies(w, r, tokens)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.RefreshCookie); err == nil {
		if err := s.auth.Logout(r.Context(), cookie.Value); err != nil {
			s.log.Error("could not revoke refresh token", "err", err)
		}
	}
	auth.ClearAuthCookies(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// handleRefresh trades the refresh cookie for new tokens. It's a public route
// (the access token is usually expired when this is called) and the refresh
// cookie is only ever sent to /api/auth/*.
func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !readJSON(w, r, &body) { // JSON-only, like every state-changing API call
		return
	}
	cookie, err := r.Cookie(auth.RefreshCookie)
	if err != nil {
		http.Error(w, "Not logged in", http.StatusUnauthorized)
		return
	}
	id, tokens, err := s.auth.Refresh(r.Context(), cookie.Value)
	if err != nil {
		if !errors.Is(err, auth.ErrInvalidToken) && !errors.Is(err, auth.ErrExpiredToken) &&
			!errors.Is(err, auth.ErrRevoked) && !errors.Is(err, auth.ErrTokenReuse) {
			s.serverError(w, "Could not refresh session", err)
			return
		}
		auth.ClearAuthCookies(w, r)
		http.Error(w, "Session ended, please log in again", http.StatusUnauthorized)
		return
	}
	auth.SetAuthCookies(w, r, tokens)
	w.Header().Set(auth.StatusHeader, id.Status)
	s.writeJSON(w, http.StatusOK, meResponse(id, tokens.AccessExpires))
}

type me struct {
	Username      string `json:"username"`
	Role          string `json:"role"`
	Status        string `json:"status"`
	AccessExpires int64  `json:"access_expires,omitempty"` // unix seconds
}

func meResponse(id auth.Identity, accessExpires time.Time) me {
	m := me{Username: id.Username, Role: id.Role, Status: id.Status}
	if !accessExpires.IsZero() {
		m.AccessExpires = accessExpires.Unix()
	}
	return m
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	id, ok := requireUser(w, r)
	if !ok {
		return
	}
	s.writeJSON(w, http.StatusOK, meResponse(id, time.Time{}))
}
