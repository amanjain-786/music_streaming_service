package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// UserPlays is one user's history for one song.
type UserPlays struct {
	Count      int
	LastPlayed time.Time
}

// RecordPlay adds one play to both the global and the per-user counters.
// Both updates run in one transaction so they can never disagree.
func (s *Store) RecordPlay(ctx context.Context, username string, songID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO song_play_counts (song_id, play_count, last_played_at)
		VALUES (?, 1, CURRENT_TIMESTAMP)
		ON CONFLICT(song_id) DO UPDATE SET
			play_count = play_count + 1,
			last_played_at = CURRENT_TIMESTAMP
	`, songID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO user_song_plays (username, song_id, play_count, last_played_at)
		VALUES (?, ?, 1, CURRENT_TIMESTAMP)
		ON CONFLICT(username, song_id) DO UPDATE SET
			play_count = play_count + 1,
			last_played_at = CURRENT_TIMESTAMP
	`, username, songID); err != nil {
		return err
	}
	return tx.Commit()
}

// GlobalPlayCounts returns every song's play count across all users.
func (s *Store) GlobalPlayCounts(ctx context.Context) (map[int64]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT song_id, play_count FROM song_play_counts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	counts := map[int64]int{}
	for rows.Next() {
		var songID int64
		var count int
		if err := rows.Scan(&songID, &count); err != nil {
			return nil, err
		}
		counts[songID] = count
	}
	return counts, rows.Err()
}

// UserPlayCounts returns one user's play history, keyed by song ID.
func (s *Store) UserPlayCounts(ctx context.Context, username string) (map[int64]UserPlays, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT song_id, play_count, last_played_at FROM user_song_plays WHERE username = ?`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	plays := map[int64]UserPlays{}
	for rows.Next() {
		var songID int64
		var item UserPlays
		// The SQLite driver returns DATETIME columns as time.Time, so scan
		// into NullTime (NULL = never played) rather than parsing text.
		var last sql.NullTime
		if err := rows.Scan(&songID, &item.Count, &last); err != nil {
			return nil, err
		}
		item.LastPlayed = last.Time
		plays[songID] = item
	}
	return plays, rows.Err()
}

// ResetPlayData clears play counts and resume positions, and drops the
// path-based tables from before the catalog existed. The catalog is kept.
func (s *Store) ResetPlayData(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, table := range []string{"user_playback_state", "user_song_plays", "song_play_counts"} {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("clear %s: %w", table, err)
		}
	}
	for _, table := range []string{"playback_state", "user_plays", "plays"} {
		if _, err := tx.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("drop legacy table %s: %w", table, err)
		}
	}
	return tx.Commit()
}
