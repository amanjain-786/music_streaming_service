package auth

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// AccessCookie holds the short-lived JWT; sent with every request.
	AccessCookie = "access_token"
	// RefreshCookie holds the long-lived refresh token. Its Path limits it to
	// the refresh/logout endpoints, so it isn't sent with every request.
	RefreshCookie = "refresh_token"
	refreshPath   = "/api/auth"

	// StatusHeader is on every authenticated response, carrying "active" or
	// "paused". The page compares it with the status it was rendered with,
	// and reloads when it changes, so a pause or resume shows up on the
	// user's next request without polling.
	StatusHeader = "X-Account-Status"
)

type contextKey struct{}

// WithIdentity returns a copy of ctx carrying the logged-in user.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

// FromContext returns the logged-in user that Middleware stored.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok && id.ID != 0
}

// Middleware lets a request through only with a valid access token, and puts
// the user's identity in the request context. isPublic paths skip the check.
//
// A missing or expired access token is not the end: page visits go to
// /login, whose script silently tries the refresh token first, and the app's
// API calls retry once after refreshing (see app.js).
func Middleware(svc *Service, isPublic func(path string) bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isPublic(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if cookie, err := r.Cookie(AccessCookie); err == nil {
			if id, err := svc.Authenticate(r.Context(), cookie.Value); err == nil {
				w.Header().Set(StatusHeader, id.Status)
				next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
				return
			}
		}

		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(r.URL.Path, "/api/") {
			target := "/login?next=" + url.QueryEscape(r.URL.RequestURI())
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	})
}

// SetAuthCookies stores the tokens in the browser.
//   - HttpOnly: page JavaScript can't read them, so an XSS bug can't steal them.
//   - SameSite=Strict: not sent on requests started by other sites (blocks CSRF).
//   - Secure: only sent over HTTPS, when the server is behind HTTPS.
func SetAuthCookies(w http.ResponseWriter, r *http.Request, t Tokens) {
	http.SetCookie(w, authCookie(r, AccessCookie, "/", t.Access, t.AccessExpires))
	if t.Refresh != "" {
		http.SetCookie(w, authCookie(r, RefreshCookie, refreshPath, t.Refresh, t.RefreshExpires))
	}
}

// ClearAuthCookies tells the browser to delete both tokens.
func ClearAuthCookies(w http.ResponseWriter, r *http.Request) {
	for name, path := range map[string]string{AccessCookie: "/", RefreshCookie: refreshPath} {
		c := authCookie(r, name, path, "", time.Time{})
		c.MaxAge = -1
		http.SetCookie(w, c)
	}
}

func authCookie(r *http.Request, name, path, value string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     path,
		Expires:  expires,
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	}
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
