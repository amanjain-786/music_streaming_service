package server

import (
	"bytes"
	"encoding/json"
	"mime"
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

// readJSON decodes a small JSON request body into dst. It answers the
// request itself (400 or 415) and returns false when the body is unusable.
//
// Requiring Content-Type: application/json is a cheap CSRF defence on top of
// the SameSite cookie: an HTML form on another site can only send form
// encodings, and a cross-site fetch() with a JSON content type is blocked by
// the browser unless the server allows it with CORS (we don't).
func readJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return readJSONLimit(w, r, dst, maxFormBytes)
}

// readJSONLimit is readJSON for the few endpoints that take lists (a queue,
// a playlist's songs) and so need more than maxFormBytes.
func readJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields() // a typo in a field name is an error, not silently ignored
	if err := decoder.Decode(dst); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return false
	}
	if decoder.More() {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

// pathID reads a positive integer from a URL wildcard such as {id} in
// "/api/songs/{id}/stream". It answers 400 itself when the value is not one.
func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid "+name, http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

// validID reports whether a JSON-supplied ID is usable.
func validID(id int64) bool { return id > 0 }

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

// requireUser returns the logged-in user. The auth middleware guarantees one
// for every non-public route, so a miss here is a programming error, answered
// with 401 rather than a crash.
func requireUser(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	id, ok := auth.FromContext(r.Context())
	if !ok {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
	}
	return id, ok
}

// requireActive is requireUser for actions a paused account may not take:
// playing music and changing playlists. It answers 403 for paused users.
func requireActive(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	id, ok := requireUser(w, r)
	if ok && !id.IsActive() {
		http.Error(w, "Your account is paused by the admin", http.StatusForbidden)
		return id, false
	}
	return id, ok
}

// requireAdmin is requireUser for the admin API. Non-admins get 404, not 403:
// they shouldn't even learn that the admin endpoints exist.
// requireFeature allows the request only if the user's plan includes the
// feature (see auth/features.go); otherwise 403 with message as JSON, so the
// page can show it. It doesn't check pausing: combine with requireActive
// where playing is involved.
func (s *Server) requireFeature(w http.ResponseWriter, r *http.Request, feature, message string) (auth.Identity, bool) {
	id, ok := requireUser(w, r)
	if !ok {
		return id, false
	}
	if !id.Can(feature) {
		s.writeJSON(w, http.StatusForbidden, map[string]string{"error": message})
		return id, false
	}
	return id, true
}

func requireAdmin(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	id, ok := requireUser(w, r)
	if ok && !id.IsAdmin() {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return id, false
	}
	return id, ok
}
