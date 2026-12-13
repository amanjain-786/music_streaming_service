package server

// Account management, for admins only. Non-admins get 404 for all of these.
//
//   GET    /admin                          the admin page
//   GET    /api/admin/users                list accounts
//   POST   /api/admin/users                {"username", "password", "role"}
//   PATCH  /api/admin/users/{id}           {"status": "paused"|"active"}, {"role": ...} and/or {"plan": "free"|"pro"|"ultra"}
//   PUT    /api/admin/users/{id}/password  {"password"}  (signs them out everywhere)
//   DELETE /api/admin/users/{id}           remove the account and its data
//
// An admin can't pause, demote or delete themselves. That rule also
// guarantees at least one admin always exists, so nobody gets locked out.

import (
	"errors"
	"net/http"
	"time"

	"musicstream/internal/auth"
	"musicstream/internal/store"
)

type adminUser struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	Status    string    `json:"status"`
	Plan      string    `json:"plan"`
	CreatedAt time.Time `json:"created_at"`
}

func toAdminUser(u store.User) adminUser {
	return adminUser{ID: u.ID, Username: u.Username, Role: u.Role, Status: u.Status, Plan: u.Plan, CreatedAt: u.CreatedAt}
}

func (s *Server) handleAdminPage(w http.ResponseWriter, r *http.Request) {
	id, ok := auth.FromContext(r.Context())
	if !ok || !id.IsAdmin() {
		s.render(w, http.StatusNotFound, "404.html", struct{ Path string }{r.URL.Path})
		return
	}
	s.render(w, http.StatusOK, "admin.html", accountPage{Me: id})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireAdmin(w, r); !ok {
		return
	}
	users, err := s.auth.Users(r.Context())
	if err != nil {
		s.serverError(w, "Could not list users", err)
		return
	}
	out := make([]adminUser, 0, len(users))
	for _, u := range users {
		out = append(out, toAdminUser(u))
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireAdmin(w, r); !ok {
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
		Plan     string `json:"plan"` // empty: free
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Role == "" {
		body.Role = "user"
	}
	u, err := s.auth.CreateUser(r.Context(), body.Username, body.Password, body.Role, body.Plan)
	if errors.Is(err, store.ErrUsernameTaken) {
		http.Error(w, "That username is already taken", http.StatusConflict)
		return
	}
	if err != nil {
		// Everything else CreateUser rejects is a validation message.
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.writeJSON(w, http.StatusCreated, toAdminUser(u))
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := requireAdmin(w, r)
	if !ok {
		return
	}
	target, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	// Pointers tell "not sent" apart from an empty string: PATCH changes only
	// the fields that are present.
	var body struct {
		Status *string `json:"status"`
		Role   *string `json:"role"`
		Plan   *string `json:"plan"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	// Changing your own plan is fine (an admin gets everything anyway).
	if target == admin.ID && (body.Status != nil || body.Role != nil) {
		http.Error(w, "You can't pause or demote yourself", http.StatusBadRequest)
		return
	}
	if body.Status == nil && body.Role == nil && body.Plan == nil {
		http.Error(w, "Nothing to change", http.StatusBadRequest)
		return
	}
	if body.Status != nil {
		if !s.adminWrite(w, s.auth.SetStatus(r.Context(), target, *body.Status)) {
			return
		}
	}
	if body.Role != nil {
		if !s.adminWrite(w, s.auth.SetRole(r.Context(), target, *body.Role)) {
			return
		}
	}
	if body.Plan != nil {
		if !s.adminWrite(w, s.auth.SetPlan(r.Context(), target, *body.Plan)) {
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireAdmin(w, r); !ok {
		return
	}
	target, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if err := auth.ValidatePassword(body.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.adminWrite(w, s.auth.ResetPassword(r.Context(), target, body.Password)) {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	admin, ok := requireAdmin(w, r)
	if !ok {
		return
	}
	target, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if target == admin.ID {
		http.Error(w, "You can't remove yourself", http.StatusBadRequest)
		return
	}
	if s.adminWrite(w, s.auth.DeleteUser(r.Context(), target)) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// adminWrite turns an auth.Service error into a response. It returns true
// when there was no error.
func (s *Server) adminWrite(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, store.ErrNotFound):
		http.Error(w, "User not found", http.StatusNotFound)
	default:
		// SetStatus/SetRole validation messages, or a real failure.
		s.log.Warn("admin action failed", "err", err)
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
	return false
}
