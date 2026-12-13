package store

import (
	"context"
	"database/sql"
	"fmt"

	"musicstream/internal/catalog"
)

// Schema versioning
//
// SQLite keeps one integer in the database file header, PRAGMA user_version.
// We use it to record which schema changes a database has already had, so
// each change runs exactly once, in order, even on a database created by an
// old build.
//
// Versions 0–2 predate this system: version 0 is any database made by the
// unversioned builds, and versions 1–2 were set by an experimental playlist
// build that never shipped. All of them are brought to baselineVersion by
// migrateBaseline, which only creates tables that are missing.
const baselineVersion = 3

// migration changes the schema by one step. Each runs in its own transaction
// and is never edited once released: to change the schema again, append a
// new one.
type migration func(ctx context.Context, tx *sql.Tx) error

// migrations[i] moves the database from baselineVersion+i to baselineVersion+i+1.
var migrations = []migration{
	migrateUsersAndTokens, // 3 -> 4
	migrateSongStreams,    // 4 -> 5
	migrateUserQueue,      // 5 -> 6
	migrateUserPlans,      // 6 -> 7
}

// latestVersion is the schema version this build expects.
func latestVersion() int { return baselineVersion + len(migrations) }

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > latestVersion() {
		return fmt.Errorf("database schema version %d is newer than this program (%d); upgrade the program", version, latestVersion())
	}
	if version < baselineVersion {
		if err := runMigration(ctx, db, migrateBaseline, baselineVersion); err != nil {
			return fmt.Errorf("create baseline schema: %w", err)
		}
		version = baselineVersion
	}
	for ; version < latestVersion(); version++ {
		if err := runMigration(ctx, db, migrations[version-baselineVersion], version+1); err != nil {
			return fmt.Errorf("migrate schema to version %d: %w", version+1, err)
		}
	}
	return nil
}

// runMigration applies one step and records the new version in the same
// transaction: either both happen or neither does.
func runMigration(ctx context.Context, db *sql.DB, step migration, newVersion int) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := step(ctx, tx); err != nil {
		return err
	}
	// PRAGMA does not accept "?" placeholders; the value is an int we control.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, newVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// migrateBaseline is the schema as it existed before versioning was added.
// It uses IF NOT EXISTS so databases from older builds, which already have
// these tables, upgrade without losing data.
func migrateBaseline(ctx context.Context, tx *sql.Tx) error {
	if err := catalog.EnsureSchema(ctx, tx); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS song_play_counts (
			song_id        INTEGER PRIMARY KEY REFERENCES songs(id),
			play_count     INTEGER NOT NULL DEFAULT 0,
			last_played_at DATETIME
		);

		CREATE TABLE IF NOT EXISTS user_song_plays (
			username       TEXT NOT NULL,
			song_id        INTEGER NOT NULL REFERENCES songs(id),
			play_count     INTEGER NOT NULL DEFAULT 0,
			last_played_at DATETIME,
			PRIMARY KEY (username, song_id)
		);

		CREATE TABLE IF NOT EXISTS user_playback_state (
			username         TEXT PRIMARY KEY,
			song_id          INTEGER NOT NULL REFERENCES songs(id),
			position_seconds REAL NOT NULL DEFAULT 0,
			updated_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS playlists (
			id         INTEGER PRIMARY KEY,
			name       TEXT NOT NULL,
			ownername  TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE IF NOT EXISTS playlist_songs (
			playlist_id INTEGER NOT NULL,
			song_id     INTEGER NOT NULL,
			position    INTEGER NOT NULL,
			PRIMARY KEY (playlist_id, song_id),
			FOREIGN KEY (playlist_id) REFERENCES playlists(id) ON DELETE CASCADE,
			FOREIGN KEY (song_id) REFERENCES songs(id)
		);
	`)
	return err
}

// migrateUsersAndTokens moves accounts from the plain-text users.txt into the
// database, and adds storage for refresh tokens and server secrets.
func migrateUsersAndTokens(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE users (
			id            INTEGER PRIMARY KEY,
			-- COLLATE NOCASE: "Aman" and "aman" are the same account
			username      TEXT NOT NULL UNIQUE COLLATE NOCASE,
			password_hash TEXT NOT NULL,              -- bcrypt, never the password
			role          TEXT NOT NULL DEFAULT 'user'   CHECK (role IN ('admin', 'user')),
			status        TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
			-- Every access token carries the version it was issued with.
			-- Bumping it (password change, "log out everywhere") makes all
			-- older tokens invalid at once.
			token_version INTEGER NOT NULL DEFAULT 1,
			created_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at    DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);

		CREATE TABLE refresh_tokens (
			id         INTEGER PRIMARY KEY,
			user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			-- All tokens descended from one login share a family. If an old
			-- token is ever reused, the whole family (that login) is revoked.
			family     TEXT NOT NULL,
			token_hash TEXT NOT NULL UNIQUE,         -- SHA-256 of the token
			expires_at INTEGER NOT NULL,             -- unix seconds
			used_at    INTEGER,                      -- set when rotated
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE INDEX idx_refresh_tokens_family ON refresh_tokens(family);
		CREATE INDEX idx_refresh_tokens_user ON refresh_tokens(user_id);

		-- Random server-side secrets, e.g. the key that signs access tokens.
		CREATE TABLE app_secrets (
			name  TEXT PRIMARY KEY,
			value BLOB NOT NULL
		);
	`)
	return err
}

// migrateSongStreams records which songs have been transcoded into encrypted
// HLS, with the AES key their chunks are encrypted with. The chunks
// themselves live on disk in hls_dir/<content_hash>/<kbps>/.
func migrateSongStreams(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE song_streams (
			song_id          INTEGER PRIMARY KEY REFERENCES songs(id),
			-- The AES-128 key for every chunk of this song. It exists only
			-- here: never in the hls folder, never in a URL.
			aes_key          BLOB NOT NULL CHECK (length(aes_key) = 16),
			levels           TEXT NOT NULL,     -- bitrates made, e.g. "64,128"
			source_kbps      INTEGER NOT NULL,  -- bitrate of the original file
			duration_seconds REAL NOT NULL,
			size_bytes       INTEGER NOT NULL,  -- all chunks of all levels
			created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	`)
	return err
}

// migrateUserQueue stores each user's "up next" list so it survives reloads
// and follows them to other devices. It is keyed by user ID (not username,
// like the older tables), so deleting the user deletes their queue through
// ON DELETE CASCADE.
func migrateUserQueue(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE user_queue (
			user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			position INTEGER NOT NULL,  -- 0 = plays next
			song_id  INTEGER NOT NULL REFERENCES songs(id),
			PRIMARY KEY (user_id, position)
		);
	`)
	return err
}

// migrateUserPlans gives every account a plan (free, pro or ultra), which
// decides the features it gets (see auth/features.go). New accounts start
// free; accounts that already existed become pro, so nobody loses anything.
func migrateUserPlans(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		ALTER TABLE users ADD COLUMN plan TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'pro', 'ultra'));
		-- Everyone who had an account before plans keeps everything they had.
		UPDATE users SET plan = 'pro';
	`)
	return err
}
