package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musicstream/internal/auth"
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

// writeConfig makes a config in a temp dir and returns its path.
func writeConfig(t *testing.T) (string, string) {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	configBytes, _ := json.Marshal(map[string]any{
		"media_roots":   []string{root},
		"database_path": "app.db",
	})
	path := filepath.Join(base, "config.json")
	if err := os.WriteFile(path, configBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return base, path
}

func runWithInput(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	stdin, stdout, lineReader = strings.NewReader(input), &out, nil
	t.Cleanup(func() { stdin, stdout, lineReader = os.Stdin, os.Stdout, nil })
	err := run(context.Background(), args)
	return out.String(), err
}

func TestUserCommands(t *testing.T) {
	auth.UseFastHashingForTests()
	ctx := context.Background()
	base, config := writeConfig(t)

	if _, err := runWithInput(t, "longenough1\nlongenough1\n", "add-user", "--config", config, "--admin", "boss"); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithInput(t, "longenough1\ndifferent99\n", "add-user", "--config", config, "typo"); err == nil {
		t.Fatal("mismatched passwords were accepted")
	}
	if _, err := runWithInput(t, "short\n", "add-user", "--config", config, "weak"); err == nil {
		t.Fatal("a short password was accepted")
	}
	if _, err := runWithInput(t, "longenough1\nlongenough1\n", "add-user", "--config", config, "--plan", "pro", "carol"); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithInput(t, "longenough1\nlongenough1\n", "add-user", "--config", config, "dave"); err != nil {
		t.Fatal(err)
	}
	if _, err := runWithInput(t, "longenough1\nlongenough1\n", "add-user", "--config", config, "--plan", "gold", "erin"); err == nil {
		t.Fatal("plan gold was accepted")
	}

	users := filepath.Join(base, "users.txt")
	os.WriteFile(users, []byte("aman abc\nguest guestpass1\nbad name x\n"), 0o600)
	out, err := runWithInput(t, "", "import-users", "--config", config, "--file", users, "--admin-user", "aman")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `imported admin "aman" (weak password`) || !strings.Contains(out, `imported user "guest"`) {
		t.Fatalf("import output:\n%s", out)
	}
	if out, _ := runWithInput(t, "", "import-users", "--config", config, "--file", users); !strings.Contains(out, "already exists") {
		t.Fatalf("second import should skip existing users:\n%s", out)
	}

	if _, err := runWithInput(t, "brandnewpass\nbrandnewpass\n", "reset-password", "--config", config, "guest"); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, filepath.Join(base, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc, err := auth.NewService(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	for user, pass := range map[string]string{"boss": "longenough1", "aman": "abc", "guest": "brandnewpass"} {
		if _, _, err := svc.Login(ctx, user, pass); err != nil {
			t.Errorf("login %s: %v", user, err)
		}
	}
	boss, _ := st.UserByUsername(ctx, "boss")
	aman, _ := st.UserByUsername(ctx, "aman")
	if boss.Role != "admin" || aman.Role != "admin" || strings.Contains(aman.PasswordHash, "abc") {
		t.Fatalf("boss %s, aman %s %q", boss.Role, aman.Role, aman.PasswordHash)
	}
	// --plan sets the plan; without it a new account is free. Imported
	// accounts are the people who used the app before plans: pro.
	carol, _ := st.UserByUsername(ctx, "carol")
	dave, _ := st.UserByUsername(ctx, "dave")
	guest, _ := st.UserByUsername(ctx, "guest")
	if carol.Plan != "pro" || dave.Plan != "free" || guest.Plan != "pro" {
		t.Fatalf("plans: carol %q dave %q guest %q; want pro, free, pro", carol.Plan, dave.Plan, guest.Plan)
	}
}
