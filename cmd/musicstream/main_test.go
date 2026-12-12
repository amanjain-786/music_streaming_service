package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"musicstream/internal/store"
)

func TestScanCommandUsesSharedConfigAndDatabase(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sample.mp3"), []byte("sample media"), 0o600); err != nil {
		t.Fatal(err)
	}

	configBytes, err := json.Marshal(map[string]any{
		"media_roots":      []string{root},
		"database_path":    "catalog.db",
		"credentials_file": "users.txt",
		"listen_address":   ":8080",
	})
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(base, "config.json")
	if err := os.WriteFile(configPath, configBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := run(ctx, []string{"scan", "--config", configPath}); err != nil {
		t.Fatal(err)
	}

	// The database path in the config is relative to the config file.
	st, err := store.Open(ctx, filepath.Join(base, "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	songs, err := st.AvailableSongs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 {
		t.Fatalf("scan cataloged %d available songs; want 1", len(songs))
	}
}

func TestRunRejectsUnknownCommandAndUnconfirmedReset(t *testing.T) {
	ctx := context.Background()
	if err := run(ctx, []string{"dance"}); err == nil {
		t.Fatal("unknown command was accepted")
	}
	if err := run(ctx, []string{"reset-play-data"}); err == nil {
		t.Fatal("reset-play-data ran without --yes")
	}
}
