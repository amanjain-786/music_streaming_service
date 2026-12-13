package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrUsernameTaken is returned when creating a user whose name already exists.
var ErrUsernameTaken = errors.New("username already taken")

// User is one account.
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Role         string // "admin" or "user"
	Status       string // "active" or "paused"
	Plan         string // "free", "pro" or "ultra"
	TokenVersion int64
	CreatedAt    time.Time
}

const userColumns = `id, username, password_hash, role, status, plan, token_version, created_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Role, &u.Status, &u.Plan, &u.TokenVersion, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// CreateUser adds an account. passwordHash must already be hashed.
func (s *Store) CreateUser(ctx context.Context, username, passwordHash, role, plan string) (User, error) {
	result, err := s.db.ExecContext(ctx,
		`INSERT INTO users (username, password_hash, role, plan) VALUES (?, ?, ?, ?)`, username, passwordHash, role, plan)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, ErrUsernameTaken
		}
		return User{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return User{}, err
	}
	return s.UserByID(ctx, id)
}

// UserByID returns one account, or ErrNotFound.
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id))
}

// UserByUsername returns one account (case-insensitive), or ErrNotFound.
func (s *Store) UserByUsername(ctx context.Context, username string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE username = ?`, username))
}

// Users lists every account, oldest first.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+userColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// SetUserStatus pauses or resumes an account.
func (s *Store) SetUserStatus(ctx context.Context, id int64, status string) error {
	return s.execOne(ctx, `UPDATE users SET status = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, status, id)
}

// SetUserPlan changes an account's plan (free, pro or ultra).
func (s *Store) SetUserPlan(ctx context.Context, id int64, plan string) error {
	return s.execOne(ctx, `UPDATE users SET plan = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, plan, id)
}

// SetUserRole makes an account an admin or a normal user.
func (s *Store) SetUserRole(ctx context.Context, id int64, role string) error {
	return s.execOne(ctx, `UPDATE users SET role = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, role, id)
}

// SetPasswordHash changes a password and signs the account out everywhere:
// the token version goes up (old access tokens stop matching) and all
// refresh tokens are deleted. Returns the new token version.
func (s *Store) SetPasswordHash(ctx context.Context, id int64, passwordHash string) (int64, error) {
	return s.revokeAll(ctx, id, `password_hash = ?,`, passwordHash)
}

// RevokeAllSessions signs an account out on every device. Returns the new token version.
func (s *Store) RevokeAllSessions(ctx context.Context, id int64) (int64, error) {
	return s.revokeAll(ctx, id, ``)
}

func (s *Store) revokeAll(ctx context.Context, id int64, extraSet string, extraArgs ...any) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var version int64
	args := append(extraArgs, id)
	err = tx.QueryRowContext(ctx, `
		UPDATE users SET `+extraSet+` token_version = token_version + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
		RETURNING token_version`, args...).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE user_id = ?`, id); err != nil {
		return 0, err
	}
	return version, tx.Commit()
}

// DeleteUser removes an account and everything that belongs to it:
// refresh tokens (by cascade), playlists, play history and resume point.
// Global play counts stay, since they describe the songs, not the person.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var username string
	err = tx.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, id).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	for _, statement := range []string{
		`DELETE FROM playlists WHERE ownername = ?`, // playlist_songs go by cascade
		`DELETE FROM user_song_plays WHERE username = ?`,
		`DELETE FROM user_playback_state WHERE username = ?`,
	} {
		if _, err := tx.ExecContext(ctx, statement, username); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// CountAdmins returns how many admin accounts exist.
func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&n)
	return n, err
}

func (s *Store) execOne(ctx context.Context, query string, args ...any) error {
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	return requireAffected(result)
}

// ---------------------------------------------------------------- refresh tokens

// RefreshToken is a stored refresh token. The token itself is never stored,
// only its hash.
type RefreshToken struct {
	ID        int64
	UserID    int64
	Family    string
	ExpiresAt time.Time
	UsedAt    *time.Time // nil until the token has been exchanged for a new one
}

// InsertRefreshToken stores the hash of a new refresh token.
func (s *Store) InsertRefreshToken(ctx context.Context, userID int64, family, tokenHash string, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO refresh_tokens (user_id, family, token_hash, expires_at) VALUES (?, ?, ?, ?)
	`, userID, family, tokenHash, expiresAt.Unix())
	return err
}

// RefreshTokenByHash finds a stored refresh token, or ErrNotFound.
func (s *Store) RefreshTokenByHash(ctx context.Context, tokenHash string) (RefreshToken, error) {
	var t RefreshToken
	var expires int64
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, `
		SELECT id, user_id, family, expires_at, used_at FROM refresh_tokens WHERE token_hash = ?
	`, tokenHash).Scan(&t.ID, &t.UserID, &t.Family, &expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return RefreshToken{}, ErrNotFound
	}
	if err != nil {
		return RefreshToken{}, err
	}
	t.ExpiresAt = time.Unix(expires, 0)
	if used.Valid {
		usedAt := time.Unix(used.Int64, 0)
		t.UsedAt = &usedAt
	}
	return t, nil
}

// MarkRefreshTokenUsed records that a token was exchanged. It returns false
// if the token was already marked: another request got there first.
func (s *Store) MarkRefreshTokenUsed(ctx context.Context, id int64, at time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE refresh_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`, at.Unix(), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

// DeleteRefreshFamily revokes every token from one login.
func (s *Store) DeleteRefreshFamily(ctx context.Context, family string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE family = ?`, family)
	return err
}

// DeleteExpiredRefreshTokens removes tokens that can no longer be used.
func (s *Store) DeleteExpiredRefreshTokens(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM refresh_tokens WHERE expires_at < ?`, now.Unix())
	return err
}

// ---------------------------------------------------------------- secrets

// Secret returns a named random secret, creating it (size random bytes) the
// first time. Keeping it in the database means tokens survive a restart.
func (s *Store) Secret(ctx context.Context, name string, size int) ([]byte, error) {
	fresh := make([]byte, size)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	// Insert only if missing, then read whichever value is stored.
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO app_secrets (name, value) VALUES (?, ?) ON CONFLICT(name) DO NOTHING`, name, fresh); err != nil {
		return nil, err
	}
	var value []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE name = ?`, name).Scan(&value)
	return value, err
}
