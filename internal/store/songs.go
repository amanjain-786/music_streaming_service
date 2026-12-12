package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"

	"musicstream/internal/catalog"
)

// ErrNotFound is returned when a row the caller asked for does not exist.
var ErrNotFound = errors.New("not found")

// AvailableSongs lists every song that has at least one file on disk.
func (s *Store) AvailableSongs(ctx context.Context) ([]catalog.Media, error) {
	return catalog.ListAvailable(ctx, s.db)
}

// SongIDForPath returns the song stored at an absolute file path, if that
// location is currently available.
func (s *Store) SongIDForPath(ctx context.Context, fullPath string) (int64, error) {
	var songID int64
	err := s.db.QueryRowContext(ctx, `
		SELECT song_id FROM media_locations
		WHERE file_path = ? AND is_available = 1
	`, filepath.Clean(fullPath)).Scan(&songID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return songID, err
}
