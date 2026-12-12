package store

import (
	"context"
	"errors"
)

// ErrUnknownSong means a list of song IDs contained one the catalog doesn't have.
var ErrUnknownSong = errors.New("unknown song")

// Queue returns the song IDs in a user's queue, next song first.
func (s *Store) Queue(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT song_id FROM user_queue WHERE user_id = ? ORDER BY position`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ReplaceQueue makes songIDs the user's whole queue, in that order.
//
// The client always sends the complete list rather than "add X" / "remove
// Y" steps. That makes the request idempotent (sending it twice changes
// nothing), and there are no partial updates to merge or get out of order.
// Delete-then-insert happens in one transaction, so a reader sees either the
// old queue or the new one, never half of each.
func (s *Store) ReplaceQueue(ctx context.Context, userID int64, songIDs []int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM user_queue WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for position, songID := range songIDs {
		// INSERT ... SELECT inserts nothing when the song doesn't exist, which
		// we turn into ErrUnknownSong instead of a foreign-key error.
		result, err := tx.ExecContext(ctx, `
			INSERT INTO user_queue (user_id, position, song_id)
			SELECT ?, ?, id FROM songs WHERE id = ?
		`, userID, position, songID)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return ErrUnknownSong
		}
	}
	return tx.Commit()
}
