package server

import "net/http"

// contentSecurityPolicy tells the browser where this site may load things
// from. Everything comes from this server ('self'); no inline <script> or
// <style> runs, so even if an attacker managed to inject HTML into a page,
// their script would be blocked. blob: is for hls.js, which plays through
// Media Source (a blob: URL) and runs its parser in a blob: worker.
// frame-ancestors 'none' stops other sites from showing the app in a
// hidden frame and tricking clicks (clickjacking).
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"media-src 'self' blob:; worker-src 'self' blob:; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders adds the browser's security settings to every response,
// before any handler runs, so error pages and redirects get them too.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff") // a file is what its Content-Type says, never "guessed"
		h.Set("X-Frame-Options", "DENY")           // frame-ancestors for old browsers
		h.Set("Referrer-Policy", "same-origin")    // song and page URLs never leak to other sites
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin") // a page opened from elsewhere can't reach this window
		next.ServeHTTP(w, r)
	})
}
