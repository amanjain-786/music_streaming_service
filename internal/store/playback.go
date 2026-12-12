package store

import (
	"context"
	"database/sql"
	"errors"
)

// PlaybackState is where a user last stopped listening.
type PlaybackState struct {
	SongID       int64
	Title        string
	Position     float64
	RootPath     string
	RelativePath string
}

// SavePlaybackPosition remembers the song and position for a user (one row per user).
func (s *Store) SavePlaybackPosition(ctx context.Context, username string, songID int64, position float64) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO user_playback_state (username, song_id, position_seconds, updated_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(username) DO UPDATE SET
			song_id = excluded.song_id,
			position_seconds = excluded.position_seconds,
			updated_at = CURRENT_TIMESTAMP
	`, username, songID, position)
	return err
}

// PlaybackState returns the user's saved position, or nil if there is none
// or the song no longer has a file on disk.
func (s *Store) PlaybackState(ctx context.Context, username string) (*PlaybackState, error) {
	var state PlaybackState
	err := s.db.QueryRowContext(ctx, `
		SELECT state.song_id, state.position_seconds, songs.title,
		       location.root_path, location.relative_path
		FROM user_playback_state state
		JOIN songs ON songs.id = state.song_id
		JOIN media_locations location
		  ON location.song_id = state.song_id AND location.is_available = 1
		WHERE state.username = ?
		ORDER BY location.id
		LIMIT 1
	`, username).Scan(&state.SongID, &state.Position, &state.Title, &state.RootPath, &state.RelativePath)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}
