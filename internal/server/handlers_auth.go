package server

import (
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

	ok, err := auth.CheckCredentials(s.credentialsFile, username, r.Form.Get("password"))
	if err != nil {
		s.log.Error("authentication is not configured", "file", s.credentialsFile, "err", err)
		http.Error(w, "Authentication is not configured. Check users.txt.", http.StatusServiceUnavailable)
		return
	}
	if !ok {
		s.render(w, http.StatusUnauthorized, "login.html", loginPage{"Invalid username or password.", next})
		return
	}

	token, expires, err := s.sessions.Create(username)
	if err != nil {
		s.serverError(w, "Could not create session", err)
		return
	}
	auth.SetSessionCookie(w, r, token, expires)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.CookieName); err == nil {
		s.sessions.Delete(cookie.Value)
	}
	auth.ClearSessionCookie(w, r)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}
