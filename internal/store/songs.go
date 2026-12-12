package store

import (
	"context"
	"database/sql"
	"errors"

	"musicstream/internal/catalog"
)

// ErrNotFound is returned when a row the caller asked for does not exist.
var ErrNotFound = errors.New("not found")

// AvailableSongs lists every song that has at least one file on disk.
func (s *Store) AvailableSongs(ctx context.Context) ([]catalog.Media, error) {
	return catalog.ListAvailable(ctx, s.db)
}

// SongFile returns the absolute path of a file holding the song. When the
// same content exists in several places, the oldest catalog location wins,
// so the answer is stable. ErrNotFound means the ID is unknown or none of its
// files were present at the last scan.
//
// This is the only way the server turns a client's request into a path on
// disk: the client names a song ID, and the path comes from our own database.
func (s *Store) SongFile(ctx context.Context, songID int64) (string, error) {
	var path string
	err := s.db.QueryRowContext(ctx, `
		SELECT file_path FROM media_locations
		WHERE song_id = ? AND is_available = 1
		ORDER BY id
		LIMIT 1
	`, songID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return path, err
}
