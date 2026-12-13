package auth

// How logging in works
//
// Logging in gives the browser two tokens, both in HttpOnly cookies that page
// JavaScript can never read:
//
//   access token   a JWT, valid 15 minutes, sent with every request.
//                  Checked by signature, without a database query.
//   refresh token  a random string, valid 30 days, sent only to
//                  /api/auth/refresh. Stored in the database (as a hash).
//                  Trading it in gives a new access token AND a new refresh
//                  token: "rotation".
//
// Why two? A token sent with every request is the one most likely to leak
// (logs, proxies, a debugging screenshot), so it should expire quickly. But
// nobody wants to log in every 15 minutes, so a second, rarely-sent token
// renews it.
//
// Revoking a JWT immediately
//
// A JWT is valid until it expires; the server keeps no list of them. To still
// take effect immediately when the admin removes or changes a user, the
// Service keeps every user's live state in memory: role, status, and
// token_version. Each request does one map lookup:
//   - user gone from the map         -> removed, request refused
//   - token's version != map version -> password changed or "log out
//                                       everywhere", request refused
//   - role/status come from the map, not the token, so pausing someone or
//     changing their role applies to their very next request.
// One map read per request keeps the speed of stateless tokens. (With several
// server processes this table would live in a shared cache such as Redis.)

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"musicstream/internal/store"
)

const (
	AccessTTL  = 15 * time.Minute
	RefreshTTL = 30 * 24 * time.Hour

	// refreshGrace: two tabs refreshing at the same moment both send the same
	// refresh token. The first rotates it; the second arrives seconds later
	// with an already-used token. Within this window that's treated as a race,
	// not theft.
	refreshGrace = 30 * time.Second
)

var (
	// ErrBadCredentials is returned for a wrong username or password. It never
	// says which one was wrong.
	ErrBadCredentials = errors.New("invalid username or password")
	// ErrRevoked means the token was valid but the user was removed or signed
	// out everywhere since it was issued.
	ErrRevoked = errors.New("session revoked")
	// ErrTokenReuse means an already-used refresh token came back after the
	// grace period: likely stolen, so that whole login was revoked.
	ErrTokenReuse = errors.New("refresh token reused")
)

// Identity is the logged-in user, as handlers see it.
type Identity struct {
	ID       int64
	Username string
	Role     string // "admin" or "user"
	Status   string // "active" or "paused"
	Plan     string // "free", "pro" or "ultra": which features they get (features.go)
}

// IsAdmin reports whether the user may manage accounts. A paused admin may not.
func (i Identity) IsAdmin() bool { return i.Role == "admin" && i.Status == "active" }

// IsActive reports whether the user may play music.
func (i Identity) IsActive() bool { return i.Status == "active" }

// Tokens is what a login or refresh hands to the browser.
// Refresh is empty when the refresh cookie should be left as it is.
type Tokens struct {
	Access         string
	AccessExpires  time.Time
	Refresh        string
	RefreshExpires time.Time
}

type liveUser struct {
	username string
	role     string
	status   string
	plan     string
	version  int64
}

// Service owns accounts, tokens and the in-memory table of live users.
// Every change to a user goes through it so the table stays correct.
type Service struct {
	store  *store.Store
	secret []byte
	log    *slog.Logger
	now    func() time.Time

	mu    sync.RWMutex
	users map[int64]liveUser
}

// NewService loads the signing key (created on first run) and every user.
func NewService(ctx context.Context, st *store.Store, logger *slog.Logger) (*Service, error) {
	secret, err := st.Secret(ctx, "access_token_hs256", 32)
	if err != nil {
		return nil, fmt.Errorf("load token signing key: %w", err)
	}
	s := &Service{store: st, secret: secret, log: logger, now: time.Now, users: map[int64]liveUser{}}
	all, err := st.Users(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range all {
		s.remember(u)
	}
	if err := st.DeleteExpiredRefreshTokens(ctx, s.now()); err != nil {
		return nil, err
	}
	return s, nil
}

// UserCount is how many accounts exist.
func (s *Service) UserCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.users)
}

func (s *Service) remember(u store.User) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[u.ID] = liveUser{username: u.Username, role: u.Role, status: u.Status, plan: u.Plan, version: u.TokenVersion}
}

func (s *Service) forget(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.users, id)
}

func (s *Service) live(ctx context.Context, id int64) (liveUser, bool) {
	s.mu.RLock()
	u, ok := s.users[id]
	s.mu.RUnlock()
	if ok {
		return u, true
	}
	// Not in memory: maybe created by the CLI while the server was running.
	stored, err := s.store.UserByID(ctx, id)
	if err != nil {
		return liveUser{}, false
	}
	s.remember(stored)
	return s.live(ctx, id)
}

// ---------------------------------------------------------------- sessions

// Login checks a username and password and starts a new login.
func (s *Service) Login(ctx context.Context, username, password string) (Identity, Tokens, error) {
	u, err := s.store.UserByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		// Spend the same time as a real check so timing doesn't reveal that
		// this username doesn't exist.
		CheckPassword(string(dummyHash), password)
		return Identity{}, Tokens{}, ErrBadCredentials
	}
	if err != nil {
		return Identity{}, Tokens{}, err
	}
	if CheckPassword(u.PasswordHash, password) != nil {
		return Identity{}, Tokens{}, ErrBadCredentials
	}
	s.remember(u)
	tokens, err := s.issue(ctx, u, newFamily())
	return identityOf(u), tokens, err
}

// Authenticate checks an access token and returns the user's live identity.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (Identity, error) {
	claims, err := VerifyJWT(s.secret, accessToken, s.now())
	if err != nil {
		return Identity{}, err
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	u, ok := s.live(ctx, id)
	if !ok || u.version != claims.Version {
		return Identity{}, ErrRevoked
	}
	return Identity{ID: id, Username: u.username, Role: u.role, Status: u.status, Plan: u.plan}, nil
}

// Refresh trades a refresh token for new tokens.
func (s *Service) Refresh(ctx context.Context, refreshToken string) (Identity, Tokens, error) {
	if refreshToken == "" {
		return Identity{}, Tokens{}, ErrInvalidToken
	}
	stored, err := s.store.RefreshTokenByHash(ctx, hashToken(refreshToken))
	if errors.Is(err, store.ErrNotFound) {
		return Identity{}, Tokens{}, ErrInvalidToken
	}
	if err != nil {
		return Identity{}, Tokens{}, err
	}
	now := s.now()
	if !now.Before(stored.ExpiresAt) {
		return Identity{}, Tokens{}, ErrExpiredToken
	}

	rotate := true
	if stored.UsedAt != nil {
		if now.Sub(*stored.UsedAt) > refreshGrace {
			// An old token came back long after it was replaced. Either the
			// user or a thief holds a copy; we can't tell which, so end that
			// login for both.
			s.log.Warn("refresh token reused; revoking that login", "user_id", stored.UserID)
			if err := s.store.DeleteRefreshFamily(ctx, stored.Family); err != nil {
				return Identity{}, Tokens{}, err
			}
			return Identity{}, Tokens{}, ErrTokenReuse
		}
		rotate = false // a parallel tab already rotated it moments ago
	} else {
		marked, err := s.store.MarkRefreshTokenUsed(ctx, stored.ID, now)
		if err != nil {
			return Identity{}, Tokens{}, err
		}
		rotate = marked // false: another request rotated it between our read and write
	}

	u, err := s.store.UserByID(ctx, stored.UserID)
	if errors.Is(err, store.ErrNotFound) {
		return Identity{}, Tokens{}, ErrRevoked
	}
	if err != nil {
		return Identity{}, Tokens{}, err
	}
	s.remember(u)

	if !rotate {
		// The browser already received the new refresh cookie from the first
		// request; just give this one a fresh access token.
		access, expires, err := s.accessToken(u)
		return identityOf(u), Tokens{Access: access, AccessExpires: expires}, err
	}
	tokens, err := s.issue(ctx, u, stored.Family)
	return identityOf(u), tokens, err
}

// Logout ends the login that owns this refresh token (this device only).
func (s *Service) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	stored, err := s.store.RefreshTokenByHash(ctx, hashToken(refreshToken))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.store.DeleteRefreshFamily(ctx, stored.Family)
}

// LogoutEverywhere signs the user out on every device.
func (s *Service) LogoutEverywhere(ctx context.Context, userID int64) error {
	version, err := s.store.RevokeAllSessions(ctx, userID)
	if err != nil {
		return err
	}
	s.setVersion(userID, version)
	return nil
}

// ChangePassword lets a user change their own password. Every other device is
// signed out; the returned tokens keep the current device signed in.
func (s *Service) ChangePassword(ctx context.Context, userID int64, current, next string) (Tokens, error) {
	u, err := s.store.UserByID(ctx, userID)
	if err != nil {
		return Tokens{}, err
	}
	if CheckPassword(u.PasswordHash, current) != nil {
		return Tokens{}, ErrWrongPassword
	}
	hash, err := HashPassword(next)
	if err != nil {
		return Tokens{}, err
	}
	version, err := s.store.SetPasswordHash(ctx, userID, hash)
	if err != nil {
		return Tokens{}, err
	}
	s.setVersion(userID, version)
	u.TokenVersion = version
	return s.issue(ctx, u, newFamily())
}

func (s *Service) setVersion(id int64, version int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.users[id]; ok {
		u.version = version
		s.users[id] = u
	}
}

// issue creates an access token and a refresh token in the given family.
func (s *Service) issue(ctx context.Context, u store.User, family string) (Tokens, error) {
	access, accessExpires, err := s.accessToken(u)
	if err != nil {
		return Tokens{}, err
	}
	refresh, err := randomToken()
	if err != nil {
		return Tokens{}, err
	}
	refreshExpires := s.now().Add(RefreshTTL)
	if err := s.store.InsertRefreshToken(ctx, u.ID, family, hashToken(refresh), refreshExpires); err != nil {
		return Tokens{}, err
	}
	return Tokens{Access: access, AccessExpires: accessExpires, Refresh: refresh, RefreshExpires: refreshExpires}, nil
}

func (s *Service) accessToken(u store.User) (string, time.Time, error) {
	now := s.now()
	expires := now.Add(AccessTTL)
	token, err := SignJWT(s.secret, Claims{
		Subject:   strconv.FormatInt(u.ID, 10),
		Name:      u.Username,
		Role:      u.Role,
		Version:   u.TokenVersion,
		IssuedAt:  now.Unix(),
		ExpiresAt: expires.Unix(),
	})
	return token, expires, err
}

// ---------------------------------------------------------------- admin

// Users lists every account.
func (s *Service) Users(ctx context.Context) ([]store.User, error) {
	return s.store.Users(ctx)
}

// CreateUser adds an account with a policy-checked password. An empty plan
// means free.
func (s *Service) CreateUser(ctx context.Context, username, password, role, plan string) (store.User, error) {
	if err := ValidateUsername(username); err != nil {
		return store.User{}, err
	}
	if role != "admin" && role != "user" {
		return store.User{}, errors.New("role must be admin or user")
	}
	if plan == "" {
		plan = PlanFree
	}
	if !ValidPlan(plan) {
		return store.User{}, errPlan
	}
	hash, err := HashPassword(password)
	if err != nil {
		return store.User{}, err
	}
	u, err := s.store.CreateUser(ctx, username, hash, role, plan)
	if err != nil {
		return store.User{}, err
	}
	s.remember(u)
	return u, nil
}

// SetStatus pauses ("paused") or resumes ("active") an account. The user
// stays logged in; their next request sees the new status.
func (s *Service) SetStatus(ctx context.Context, id int64, status string) error {
	if status != "active" && status != "paused" {
		return errors.New("status must be active or paused")
	}
	return s.update(ctx, id, func() error { return s.store.SetUserStatus(ctx, id, status) })
}

// SetRole makes an account an admin or a normal user.
func (s *Service) SetRole(ctx context.Context, id int64, role string) error {
	if role != "admin" && role != "user" {
		return errors.New("role must be admin or user")
	}
	return s.update(ctx, id, func() error { return s.store.SetUserRole(ctx, id, role) })
}

// SetPlan changes an account's plan. Like a role change, it applies to the
// user's very next request, without signing them out.
func (s *Service) SetPlan(ctx context.Context, id int64, plan string) error {
	if !ValidPlan(plan) {
		return errPlan
	}
	return s.update(ctx, id, func() error { return s.store.SetUserPlan(ctx, id, plan) })
}

// ResetPassword sets a new password for someone (admin action) and signs them
// out everywhere.
func (s *Service) ResetPassword(ctx context.Context, id int64, password string) error {
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	version, err := s.store.SetPasswordHash(ctx, id, hash)
	if err != nil {
		return err
	}
	s.setVersion(id, version)
	return nil
}

// DeleteUser removes an account and its data. Their tokens stop working on
// the next request.
func (s *Service) DeleteUser(ctx context.Context, id int64) error {
	if err := s.store.DeleteUser(ctx, id); err != nil {
		return err
	}
	s.forget(id)
	return nil
}

// update runs a store change, then reloads the user into the live table.
func (s *Service) update(ctx context.Context, id int64, change func() error) error {
	if err := change(); err != nil {
		return err
	}
	u, err := s.store.UserByID(ctx, id)
	if err != nil {
		return err
	}
	s.remember(u)
	return nil
}

// ---------------------------------------------------------------- helpers

func identityOf(u store.User) Identity {
	return Identity{ID: u.ID, Username: u.Username, Role: u.Role, Status: u.Status, Plan: u.Plan}
}

// randomToken returns 32 random bytes as hex: 256 bits, impossible to guess.
func randomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// hashToken is how refresh tokens are stored. If the database leaked, the
// hashes couldn't be used as tokens. (A fast hash is fine here, unlike for
// passwords: the token is 256 random bits, so there's nothing to guess.)
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newFamily() string {
	token, err := randomToken()
	if err != nil {
		// crypto/rand never fails on supported platforms; panic rather than
		// continue with a predictable family ID.
		panic(err)
	}
	return token[:32]
}
