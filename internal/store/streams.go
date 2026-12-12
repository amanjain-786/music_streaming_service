package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SongStream describes a song that has been transcoded into encrypted HLS.
type SongStream struct {
	SongID      int64
	ContentHash string // names the folder: hls_dir/<ContentHash>/<kbps>/
	Key         []byte // AES-128 key of every chunk
	Levels      []int  // bitrates in kbps, lowest first, e.g. [64 128]
	SourceKbps  int
	Duration    float64 // seconds
	SizeBytes   int64
}

// HasLevel reports whether the song was transcoded at that bitrate.
func (s SongStream) HasLevel(kbps int) bool {
	for _, level := range s.Levels {
		if level == kbps {
			return true
		}
	}
	return false
}

// SongStream returns the stream of an available song. ErrNotFound means the
// song is unknown, has no file on disk any more, or isn't transcoded yet.
func (s *Store) SongStream(ctx context.Context, songID int64) (SongStream, error) {
	var stream SongStream
	var levels string
	err := s.db.QueryRowContext(ctx, `
		SELECT st.song_id, s.content_hash, st.aes_key, st.levels, st.source_kbps,
		       st.duration_seconds, st.size_bytes
		FROM song_streams st
		JOIN songs s ON s.id = st.song_id
		WHERE st.song_id = ?
		  AND EXISTS (SELECT 1 FROM media_locations l
		              WHERE l.song_id = st.song_id AND l.is_available = 1)
	`, songID).Scan(&stream.SongID, &stream.ContentHash, &stream.Key, &levels,
		&stream.SourceKbps, &stream.Duration, &stream.SizeBytes)
	if errors.Is(err, sql.ErrNoRows) {
		return SongStream{}, ErrNotFound
	}
	if err != nil {
		return SongStream{}, err
	}
	stream.Levels, err = parseLevels(levels)
	return stream, err
}

// SaveSongStream records (or replaces) a song's transcoded stream.
func (s *Store) SaveSongStream(ctx context.Context, st SongStream) error {
	if len(st.Key) != 16 {
		return fmt.Errorf("AES-128 key must be 16 bytes, got %d", len(st.Key))
	}
	levels := make([]string, len(st.Levels))
	for i, level := range st.Levels {
		levels[i] = strconv.Itoa(level)
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO song_streams (song_id, aes_key, levels, source_kbps, duration_seconds, size_bytes)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (song_id) DO UPDATE SET
			aes_key = excluded.aes_key, levels = excluded.levels,
			source_kbps = excluded.source_kbps, duration_seconds = excluded.duration_seconds,
			size_bytes = excluded.size_bytes, created_at = CURRENT_TIMESTAMP
	`, st.SongID, st.Key, strings.Join(levels, ","), st.SourceKbps, st.Duration, st.SizeBytes)
	return err
}

// DeleteSongStream forgets a song's stream (its folder must be removed separately).
func (s *Store) DeleteSongStream(ctx context.Context, songID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM song_streams WHERE song_id = ?`, songID)
	return err
}

// StreamedSongs maps the ID of every transcoded song to its content hash,
// whether or not its original file is still available.
func (s *Store) StreamedSongs(ctx context.Context) (map[int64]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT st.song_id, s.content_hash
		FROM song_streams st JOIN songs s ON s.id = st.song_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	streamed := map[int64]string{}
	for rows.Next() {
		var id int64
		var hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, err
		}
		streamed[id] = hash
	}
	return streamed, rows.Err()
}

func parseLevels(text string) ([]int, error) {
	var levels []int
	for _, part := range strings.Split(text, ",") {
		kbps, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return nil, fmt.Errorf("bad levels %q in song_streams", text)
		}
		levels = append(levels, kbps)
	}
	return levels, nil
}
