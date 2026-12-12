package server

// The signed-in user's own account.
//
//   GET  /account                    the account page
//   PUT  /api/account/password       {"current_password", "new_password"}
//   POST /api/account/logout-all     sign out on every device

import (
	"errors"
	"net/http"

	"musicstream/internal/auth"
)

type accountPage struct {
	Me auth.Identity
}

func (s *Server) handleAccountPage(w http.ResponseWriter, r *http.Request) {
	id, ok := requireUser(w, r)
	if !ok {
		return
	}
	s.render(w, http.StatusOK, "account.html", accountPage{Me: id})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	id, ok := requireUser(w, r) // a paused user may still change their password
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if err := auth.ValidatePassword(body.NewPassword); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	tokens, err := s.auth.ChangePassword(r.Context(), id.ID, body.CurrentPassword, body.NewPassword)
	if errors.Is(err, auth.ErrWrongPassword) {
		http.Error(w, "Current password is wrong", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.serverError(w, "Could not change password", err)
		return
	}
	// Every other device is now signed out; this one gets fresh tokens.
	auth.SetAuthCookies(w, r, tokens)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleLogoutEverywhere(w http.ResponseWriter, r *http.Request) {
	id, ok := requireUser(w, r)
	if !ok {
		return
	}
	if err := s.auth.LogoutEverywhere(r.Context(), id.ID); err != nil {
		s.serverError(w, "Could not sign out", err)
		return
	}
	auth.ClearAuthCookies(w, r)
	w.WriteHeader(http.StatusNoContent)
}
