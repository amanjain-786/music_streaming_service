package store

import (
	"context"
	"database/sql"
)

// PlaylistRow is one playlist with the IDs of its songs, in playlist order.
type PlaylistRow struct {
	ID      int64
	Name    string
	SongIDs []int64
}

// Playlists returns all of a user's playlists, oldest first.
// Empty playlists are included (with no song IDs).
func (s *Store) Playlists(ctx context.Context, username string) ([]PlaylistRow, error) {
	// LEFT JOIN keeps playlists that have no songs yet.
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.id, p.name, ps.song_id
		FROM playlists p
		LEFT JOIN playlist_songs ps ON ps.playlist_id = p.id
		WHERE p.ownername = ?
		ORDER BY p.created_at, p.id, ps.position
	`, username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	playlists := []PlaylistRow{}
	index := map[int64]int{} // playlist id -> position in the slice
	for rows.Next() {
		var id int64
		var name string
		var songID sql.NullInt64
		if err := rows.Scan(&id, &name, &songID); err != nil {
			return nil, err
		}
		i, seen := index[id]
		if !seen {
			playlists = append(playlists, PlaylistRow{ID: id, Name: name})
			i = len(playlists) - 1
			index[id] = i
		}
		if songID.Valid {
			playlists[i].SongIDs = append(playlists[i].SongIDs, songID.Int64)
		}
	}
	return playlists, rows.Err()
}

// CreatePlaylist makes a playlist holding songIDs (may be empty) in that
// order and returns its ID. A playlist holds each song once, so repeats keep
// their first position. Everything happens in one transaction: if any ID is
// unknown (ErrUnknownSong) no playlist is created at all.
func (s *Store) CreatePlaylist(ctx context.Context, username, name string, songIDs []int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	result, err := tx.ExecContext(ctx,
		`INSERT INTO playlists (name, ownername) VALUES (?, ?)`, name, username)
	if err != nil {
		return 0, err
	}
	playlistID, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	seen := map[int64]bool{}
	for _, songID := range songIDs {
		if seen[songID] {
			continue
		}
		seen[songID] = true
		result, err := tx.ExecContext(ctx, `
			INSERT INTO playlist_songs (playlist_id, song_id, position)
			SELECT ?, id, ? FROM songs WHERE id = ?
		`, playlistID, len(seen)-1, songID)
		if err != nil {
			return 0, err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return 0, ErrUnknownSong
		}
	}
	return playlistID, tx.Commit()
}

// DeletePlaylist removes a playlist the user owns. Its rows in playlist_songs
// go with it through ON DELETE CASCADE. Returns ErrNotFound if the user has
// no such playlist.
func (s *Store) DeletePlaylist(ctx context.Context, username string, playlistID int64) error {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM playlists WHERE id = ? AND ownername = ?`, playlistID, username)
	if err != nil {
		return err
	}
	return requireAffected(result)
}

// AddSongToPlaylist appends a song to the end of a playlist the user owns.
// Adding a song that is already there does nothing.
func (s *Store) AddSongToPlaylist(ctx context.Context, username string, playlistID, songID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Checking ownership inside the same transaction as the write means the
	// answer can't change between the check and the insert.
	result, err := tx.ExecContext(ctx,
		`UPDATE playlists SET updated_at = CURRENT_TIMESTAMP WHERE id = ? AND ownername = ?`,
		playlistID, username)
	if err != nil {
		return err
	}
	if err := requireAffected(result); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO playlist_songs (playlist_id, song_id, position)
		VALUES (?, ?, (SELECT COALESCE(MAX(position), -1) + 1 FROM playlist_songs WHERE playlist_id = ?))
		ON CONFLICT(playlist_id, song_id) DO NOTHING
	`, playlistID, songID, playlistID); err != nil {
		return err
	}
	return tx.Commit()
}

// RemoveSongFromPlaylist removes a song from a playlist the user owns.
// Removing a song that isn't there is not an error.
func (s *Store) RemoveSongFromPlaylist(ctx context.Context, username string, playlistID, songID int64) error {
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM playlist_songs
		WHERE playlist_id = ? AND song_id = ?
		  AND playlist_id IN (SELECT id FROM playlists WHERE ownername = ?)
	`, playlistID, songID, username)
	return err
}

func requireAffected(result sql.Result) error {
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
