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

// SongSource is SongFile plus the song's content hash, for work that is
// stored per song content (like its cover art). Same row choice and the
// same ErrNotFound as SongFile.
func (s *Store) SongSource(ctx context.Context, songID int64) (path, hash string, err error) {
	err = s.db.QueryRowContext(ctx, `
		SELECT ml.file_path, s.content_hash
		FROM media_locations ml
		JOIN songs s ON s.id = ml.song_id
		WHERE ml.song_id = ? AND ml.is_available = 1
		ORDER BY ml.id
		LIMIT 1
	`, songID).Scan(&path, &hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return path, hash, err
}
