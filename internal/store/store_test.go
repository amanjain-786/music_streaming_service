package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func insertSong(t *testing.T, st *Store, hash string) int64 {
	t.Helper()
	result, err := st.db.Exec(`INSERT INTO songs (content_hash, title) VALUES (?, ?)`, hash, "track "+hash)
	if err != nil {
		t.Fatal(err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestMigrationsSetVersionAndReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "m.db")
	for i := 0; i < 2; i++ { // the second open must find nothing to do
		st, err := Open(ctx, path)
		if err != nil {
			t.Fatalf("open #%d: %v", i+1, err)
		}
		var version int
		if err := st.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != latestVersion() {
			t.Fatalf("user_version = %d; want %d", version, latestVersion())
		}
		st.Close()
	}
}

func TestLegacyVersionedDatabaseIsUpgraded(t *testing.T) {
	// A database left at user_version 2 by the unreleased experimental build,
	// missing some tables, must reach the baseline with all tables present.
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// Make it look like a database from before versioning: no tables added by
	// later migrations, playlist_songs missing, version 2.
	for _, statement := range []string{
		`DROP TABLE playlist_songs`, `DROP TABLE refresh_tokens`, `DROP TABLE users`,
		`DROP TABLE app_secrets`, `DROP TABLE song_streams`, `PRAGMA user_version = 2`,
	} {
		if _, err := st.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	st, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var version, tables int
	st.db.QueryRow(`PRAGMA user_version`).Scan(&version)
	st.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'playlist_songs'`).Scan(&tables)
	if version != latestVersion() || tables != 1 {
		t.Fatalf("after upgrade: version %d, playlist_songs tables %d; want %d and 1", version, tables, latestVersion())
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "future.db")
	st, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA user_version = 999`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if st, err := Open(ctx, path); err == nil {
		st.Close()
		t.Fatal("opened a database from a newer program version")
	}
}

func TestResetPlayDataClearsCountsAndPreservesCatalog(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	songID := insertSong(t, st, "hash")

	if err := st.RecordPlay(ctx, "user", songID); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePlaybackPosition(ctx, "user", songID, 45); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`CREATE TABLE plays (rel_path TEXT PRIMARY KEY)`,
		`CREATE TABLE user_plays (rel_path TEXT PRIMARY KEY)`,
		`CREATE TABLE playback_state (rel_path TEXT PRIMARY KEY)`,
	} {
		if _, err := st.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}

	if err := st.ResetPlayData(ctx); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"song_play_counts", "user_song_plays", "user_playback_state"} {
		var count int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("table %s has %d rows after reset; want 0", table, count)
		}
	}
	var legacyTables int
	if err := st.db.QueryRow(`
		SELECT COUNT(*) FROM sqlite_master
		WHERE type = 'table' AND name IN ('plays', 'user_plays', 'playback_state')
	`).Scan(&legacyTables); err != nil {
		t.Fatal(err)
	}
	if legacyTables != 0 {
		t.Fatalf("found %d legacy tables after reset; want none", legacyTables)
	}
	var catalogCount int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM songs WHERE id = ?`, songID).Scan(&catalogCount); err != nil {
		t.Fatal(err)
	}
	if catalogCount != 1 {
		t.Fatal("reset removed the song catalog")
	}
}

func TestRecordPlayCountsPerUserAndGlobally(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	songID := insertSong(t, st, "h")
	for _, user := range []string{"alice", "alice", "bob"} {
		if err := st.RecordPlay(ctx, user, songID); err != nil {
			t.Fatal(err)
		}
	}
	global, err := st.GlobalPlayCounts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := st.UserPlayCounts(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if global[songID] != 3 || alice[songID].Count != 2 || alice[songID].LastPlayed.IsZero() {
		t.Fatalf("global=%d alice=%+v; want 3 and 2 with a last-played time", global[songID], alice[songID])
	}
}

func TestPlaylistsAreIsolatedPerUser(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	song1 := insertSong(t, st, "a")
	song2 := insertSong(t, st, "b")

	id, err := st.CreatePlaylist(ctx, "alice", "Road trip")
	if err != nil {
		t.Fatal(err)
	}
	// Bob can't add to, or delete, Alice's playlist.
	if err := st.AddSongToPlaylist(ctx, "bob", id, song1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob adding to alice's playlist: err = %v; want ErrNotFound", err)
	}
	if err := st.DeletePlaylist(ctx, "bob", id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob deleting alice's playlist: err = %v; want ErrNotFound", err)
	}

	// Order is kept, and adding a song twice does nothing.
	for _, song := range []int64{song2, song1, song2} {
		if err := st.AddSongToPlaylist(ctx, "alice", id, song); err != nil {
			t.Fatal(err)
		}
	}
	lists, err := st.Playlists(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(lists) != 1 || len(lists[0].SongIDs) != 2 || lists[0].SongIDs[0] != song2 || lists[0].SongIDs[1] != song1 {
		t.Fatalf("alice's playlists = %+v; want one playlist [song2, song1]", lists)
	}
	if bobs, _ := st.Playlists(ctx, "bob"); len(bobs) != 0 {
		t.Fatalf("bob sees %d playlists; want 0", len(bobs))
	}

	// Deleting removes the playlist's songs too (ON DELETE CASCADE).
	if err := st.DeletePlaylist(ctx, "alice", id); err != nil {
		t.Fatal(err)
	}
	var leftover int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM playlist_songs`).Scan(&leftover); err != nil {
		t.Fatal(err)
	}
	if leftover != 0 {
		t.Fatalf("%d playlist_songs rows left after delete; want 0", leftover)
	}
}
