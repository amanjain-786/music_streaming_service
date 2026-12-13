package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	MediaRoots    []string `json:"media_roots"`
	DatabasePath  string   `json:"database_path"`
	Credentials   string   `json:"credentials_file"`
	ListenAddress string   `json:"listen_address"`

	// Transcoding (the "transcode" command) and encrypted HLS streaming.
	HLSDir      string `json:"hls_dir"`      // where encrypted chunks are written
	AdsDir      string `json:"ads_dir"`      // audio ads for free accounts (none: ads off)
	FFmpegPath  string `json:"ffmpeg_path"`  // "ffmpeg" finds it on PATH
	FFprobePath string `json:"ffprobe_path"` // "ffprobe" finds it on PATH
}

func Load(path string) (Config, error) {
	absoluteConfigPath, err := filepath.Abs(path)
	if err != nil {
		return Config{}, fmt.Errorf("resolve config path: %w", err)
	}
	file, err := os.Open(absoluteConfigPath)
	if err != nil {
		return Config{}, fmt.Errorf("open config %q: %w", absoluteConfigPath, err)
	}
	defer file.Close()

	var cfg Config
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config %q: %w", absoluteConfigPath, err)
	}
	baseDir := filepath.Dir(absoluteConfigPath)

	if len(cfg.MediaRoots) == 0 {
		return Config{}, fmt.Errorf("media_roots must contain at least one folder")
	}
	for i, root := range cfg.MediaRoots {
		root = strings.TrimSpace(root)
		if root == "" {
			return Config{}, fmt.Errorf("media_roots[%d] is empty", i)
		}
		cfg.MediaRoots[i], err = resolvePath(baseDir, root)
		if err != nil {
			return Config{}, fmt.Errorf("resolve media_roots[%d]: %w", i, err)
		}
	}

	if cfg.DatabasePath == "" {
		cfg.DatabasePath = "plays.db"
	}
	cfg.DatabasePath, err = resolvePath(baseDir, cfg.DatabasePath)
	if err != nil {
		return Config{}, fmt.Errorf("resolve database_path: %w", err)
	}

	if cfg.Credentials == "" {
		cfg.Credentials = "users.txt"
	}
	cfg.Credentials, err = resolvePath(baseDir, cfg.Credentials)
	if err != nil {
		return Config{}, fmt.Errorf("resolve credentials_file: %w", err)
	}

	if cfg.AdsDir == "" {
		cfg.AdsDir = "ads"
	}
	if cfg.AdsDir, err = resolvePath(baseDir, cfg.AdsDir); err != nil {
		return Config{}, fmt.Errorf("resolve ads_dir: %w", err)
	}
	if cfg.HLSDir == "" {
		cfg.HLSDir = "hls"
	}
	cfg.HLSDir, err = resolvePath(baseDir, cfg.HLSDir)
	if err != nil {
		return Config{}, fmt.Errorf("resolve hls_dir: %w", err)
	}
	// Bare program names are left alone so the OS looks them up on PATH;
	// anything that looks like a path is resolved like the other paths.
	cfg.FFmpegPath, err = programPath(baseDir, cfg.FFmpegPath, "ffmpeg")
	if err != nil {
		return Config{}, fmt.Errorf("resolve ffmpeg_path: %w", err)
	}
	cfg.FFprobePath, err = programPath(baseDir, cfg.FFprobePath, "ffprobe")
	if err != nil {
		return Config{}, fmt.Errorf("resolve ffprobe_path: %w", err)
	}

	// Only this computer by default. ":8080" would also accept other devices
	// on the same network, over plain HTTP; a Cloudflare tunnel connects
	// locally, so it works either way.
	if cfg.ListenAddress == "" {
		cfg.ListenAddress = "127.0.0.1:8080"
	}
	return cfg, nil
}

func resolvePath(baseDir, path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(baseDir, path)
	}
	return filepath.Abs(filepath.Clean(path))
}

func programPath(baseDir, path, fallback string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return fallback, nil
	}
	if !strings.ContainsAny(path, `/\`) {
		return path, nil
	}
	return resolvePath(baseDir, path)
}
