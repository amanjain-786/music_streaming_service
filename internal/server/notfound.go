package server

import (
	"net/http"
	"strings"
)

// notFoundPage shows the friendly 404 page when someone visits a page that
// doesn't exist.
//
// Only requests that match no route at all get it. A route that exists but
// was called with the wrong method still gets the mux's 405, and API calls
// (/api/...) always get a plain-text 404, because a script calling the API
// wants a status code, not a web page.
//
// How it tells the cases apart: mux.Handler(r) reports which pattern would
// serve the request, or "" when none does. For those requests the mux's own
// reply is either 404 or 405; we let it write into a small wrapper, and if
// the status turns out to be 404 we throw its text away and render our page.
func (s *Server) notFoundPage(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		if pattern != "" || strings.HasPrefix(r.URL.Path, "/api/") {
			mux.ServeHTTP(w, r)
			return
		}
		intercept := &notFoundInterceptor{ResponseWriter: w}
		mux.ServeHTTP(intercept, r)
		if intercept.notFound {
			s.render(w, http.StatusNotFound, "404.html", struct{ Path string }{r.URL.Path})
		}
	})
}

// notFoundInterceptor passes everything through except a 404 response,
// which it swallows so the caller can write its own page instead.
type notFoundInterceptor struct {
	http.ResponseWriter
	notFound bool
}

func (w *notFoundInterceptor) WriteHeader(status int) {
	if status == http.StatusNotFound {
		w.notFound = true
		// http.NotFound already set a plain-text Content-Type; render sets HTML.
		w.Header().Del("Content-Type")
		return
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *notFoundInterceptor) Write(b []byte) (int, error) {
	if w.notFound {
		return len(b), nil // discard the default "404 page not found" text
	}
	return w.ResponseWriter.Write(b)
}
