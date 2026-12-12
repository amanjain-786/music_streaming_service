package server

// Turning the "file" strings the page sends into real paths on disk.
// The browser identifies a song by a path relative to a media root
// ("Music/album/song.mp3"), so every request has to prove that path stays
// inside a configured root before it touches the file system.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"musicstream/internal/catalog"
)

// mediaRelPath is the path the page uses for a catalog location. With several
// media roots it is prefixed by a label for the root.
func (s *Server) mediaRelPath(root, rel string) string {
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if len(s.mediaRoots) <= 1 {
		return cleaned
	}
	return s.mediaRootLabel(root) + "/" + strings.TrimPrefix(cleaned, "/")
}

// mediaRootLabel is the root folder's name, plus a short hash when two
// roots have the same folder name.
func (s *Server) mediaRootLabel(root string) string {
	rootName := filepath.Base(filepath.Clean(root))
	if rootName == "" || rootName == "." || rootName == string(filepath.Separator) {
		rootName = "root"
	}
	for _, candidate := range s.mediaRoots {
		if !strings.EqualFold(filepath.Clean(candidate), filepath.Clean(root)) &&
			strings.EqualFold(filepath.Base(filepath.Clean(candidate)), rootName) {
			fingerprint := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(root))))
			return rootName + "-" + hex.EncodeToString(fingerprint[:4])
		}
	}
	return rootName
}

// safeMediaPath turns a page path into an absolute path of an existing media
// file inside one of the media roots, rejecting anything that could escape
// them ("..", drive letters, NUL bytes).
func (s *Server) safeMediaPath(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.Contains(rel, "\x00") {
		return "", errors.New("missing file")
	}

	normalized := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(rel, "\\", "/")))
	normalized = strings.TrimPrefix(normalized, "/")
	if normalized == "." || strings.HasPrefix(normalized, "../") || strings.Contains(normalized, ":") {
		return "", errors.New("bad path")
	}

	if len(s.mediaRoots) > 1 {
		for _, root := range s.mediaRoots {
			prefix := strings.TrimSuffix(filepath.ToSlash(s.mediaRootLabel(root)), "/") + "/"
			if strings.HasPrefix(strings.ToLower(normalized), strings.ToLower(prefix)) {
				return resolveMediaFile(root, normalized[len(prefix):])
			}
		}
	}
	for _, root := range s.mediaRoots {
		if full, err := resolveMediaFile(root, normalized); err == nil {
			return full, nil
		}
	}
	return "", errors.New("media not found")
}

func resolveMediaFile(root, rel string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	candidate := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(rel, "/")))
	if candidate == "." || strings.HasPrefix(candidate, "..") || strings.Contains(candidate, ":") {
		return "", errors.New("bad path")
	}

	full, err := filepath.Abs(filepath.Join(rootAbs, candidate))
	if err != nil {
		return "", err
	}
	prefix := strings.ToLower(rootAbs + string(os.PathSeparator))
	if !strings.HasPrefix(strings.ToLower(full), prefix) {
		return "", errors.New("path escapes root")
	}
	if !catalog.IsMediaFile(full) {
		return "", errors.New("not media")
	}
	if _, err := os.Stat(full); err != nil {
		return "", err
	}
	return full, nil
}
