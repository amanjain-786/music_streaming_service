package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"

	"musicstream/internal/auth"
)

// writeJSON sends value as a JSON response with the given status code.
func (s *Server) writeJSON(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		s.serverError(w, "Could not encode response", err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	w.Write(append(body, '\n'))
}

// render executes a template into a buffer first, so a template error
// becomes a clean 500 instead of a half-written page.
func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf bytes.Buffer
	if err := s.templates.ExecuteTemplate(&buf, name, data); err != nil {
		s.serverError(w, "Could not render page", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

// serverError logs the real error and sends the client only a generic
// message: internal details (SQL errors, file paths) stay out of responses.
func (s *Server) serverError(w http.ResponseWriter, message string, err error) {
	s.log.Error(message, "err", err)
	http.Error(w, message, http.StatusInternalServerError)
}

// requireUser returns the logged-in username. The auth middleware guarantees
// one for every non-public route, so a miss here is a programming error,
// answered with 401 rather than a crash.
func requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	username, ok := auth.User(r.Context())
	if !ok {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	}
	return username, ok
}

// parseForm reads a form body of at most maxFormBytes.
func parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Bad form", http.StatusBadRequest)
		return false
	}
	return true
}

// formID reads a positive integer ID from a parsed form.
func formID(r *http.Request, key string) (int64, bool) {
	id, err := strconv.ParseInt(r.Form.Get(key), 10, 64)
	return id, err == nil && id > 0
}
