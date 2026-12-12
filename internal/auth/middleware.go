package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CookieName is the name of the browser cookie that holds the session token.
const CookieName = "music_session"

type contextKey struct{}

// WithUser returns a copy of ctx that carries the logged-in username.
func WithUser(ctx context.Context, username string) context.Context {
	return context.WithValue(ctx, contextKey{}, username)
}

// User returns the logged-in username that Middleware stored in the request context.
func User(ctx context.Context) (string, bool) {
	username, ok := ctx.Value(contextKey{}).(string)
	return username, ok && username != ""
}

// Middleware lets a request through only if it has a valid session cookie,
// and puts the username in the request context for the handlers.
// Paths for which isPublic returns true (the login page, the favicon) skip the check.
func Middleware(sessions *Sessions, isPublic func(path string) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublic(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if cookie, err := r.Cookie(CookieName); err == nil {
			if username, ok := sessions.Lookup(cookie.Value); ok {
				next.ServeHTTP(w, r.WithContext(WithUser(r.Context(), username)))
				return
			}
		}

		// Not logged in: send page visits to the login form and come back
		// afterwards; API calls just get 401.
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			target := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	})
}

// SetSessionCookie stores the session token in the browser.
//   - HttpOnly: page JavaScript can't read it, so an XSS bug can't steal it.
//   - SameSite=Strict: the browser doesn't send it on requests started by
//     other sites, which blocks cross-site request forgery (CSRF).
//   - Secure: only sent over HTTPS, when the server is behind HTTPS.
func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

// ClearSessionCookie tells the browser to delete the session cookie.
func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

// SafeNextPath returns candidate if it is a path on this site, otherwise "/".
// Without this check, a link like /login?next=https://evil.example would send
// the user to another site right after they log in (an "open redirect").
func SafeNextPath(candidate string) string {
	if candidate == "" || !strings.HasPrefix(candidate, "/") || strings.HasPrefix(candidate, "//") || strings.Contains(candidate, "\\") {
		return "/"
	}
	parsed, err := url.Parse(candidate)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return "/"
	}
	return candidate
}
