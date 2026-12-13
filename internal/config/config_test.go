package config

import (
	"os"
	"path/filepath"
	"testing"
)

// With no listen_address, the server only listens on this computer: other
// devices on the same Wi-Fi can't reach it, and a tunnel (which connects
// locally) still can.
func TestDefaultListensOnLoopback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"media_roots": ["music"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddress != "127.0.0.1:8080" {
		t.Fatalf("default listen_address = %q, want 127.0.0.1:8080", cfg.ListenAddress)
	}
}
