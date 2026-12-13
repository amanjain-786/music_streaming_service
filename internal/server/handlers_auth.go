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
		setRetryAfter(w, retryAfter)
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

	// An account that is waiting after too many wrong passwords is refused
	// before the password is even checked: a right guess now reveals nothing.
	// Begin also counts this attempt as pending until it ends below, so
	// guesses sent at the same moment can't all slip through together.
	if wait := s.loginThrottle.Begin(username); wait > 0 {
		s.renderLoginWait(w, next, wait)
		return
	}
	// Whatever happens below (even a panic), the attempt must end, or the
	// account would stay "pending" forever. Failed and Succeeded end it.
	ended := false
	defer func() {
		if !ended {
			s.loginThrottle.Cancel(username)
		}
	}()
	_, tokens, err := s.auth.Login(r.Context(), username, r.Form.Get("password"))
	if errors.Is(err, auth.ErrBadCredentials) {
		ended = true
		if wait := s.loginThrottle.Failed(username); wait > 0 {
			s.renderLoginWait(w, next, wait)
			return
		}
		s.render(w, http.StatusUnauthorized, "login.html", loginPage{"Invalid username or password.", next})
		return
	}
	if err != nil {
		s.serverError(w, "Could not log in", err) // not a wrong password: the deferred Cancel gives the place back
		return
	}
	ended = true
	s.loginThrottle.Succeeded(username)
	auth.SetAuthCookies(w, r, tokens)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// renderLoginWait answers 429 with the login page and how long to wait.
func (s *Server) renderLoginWait(w http.ResponseWriter, next string, wait time.Duration) {
	seconds := setRetryAfter(w, wait)
	when := fmt.Sprintf("%d seconds", seconds)
	if seconds >= 120 {
		when = fmt.Sprintf("%d minutes", (seconds+59)/60)
	}
	s.render(w, http.StatusTooManyRequests, "login.html",
		loginPage{"Too many failed sign-ins for this account. Try again in " + when + ".", next})
}

// setRetryAfter tells the client how many whole seconds to wait (rounded up)
// and returns that number.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) int {
	seconds := max(1, int((wait+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", fmt.Sprint(seconds))
	return seconds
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
	Username      string   `json:"username"`
	Role          string   `json:"role"`
	Status        string   `json:"status"`
	Plan          string   `json:"plan"`
	Features      []string `json:"features"`                 // what the plan includes: the page shows or locks buttons by it
	AccessExpires int64    `json:"access_expires,omitempty"` // unix seconds
}

func meResponse(id auth.Identity, accessExpires time.Time) me {
	m := me{Username: id.Username, Role: id.Role, Status: id.Status, Plan: id.Plan, Features: id.Features()}
	if m.Features == nil {
		m.Features = []string{} // [] rather than null in the JSON
	}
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
