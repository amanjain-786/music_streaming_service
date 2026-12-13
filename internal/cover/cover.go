// Package cover finds the picture embedded in a song file (the "cover art"
// that taggers store in MP3s and M4As) and keeps a copy of it on disk.
//
// The work happens once per song, the first time someone asks:
//
//	song.mp3 ──ffmpeg──► covers/<content_hash>.jpg     (has a picture)
//	                 └─► covers/<content_hash>.none    (has none: don't ask again)
//
// Keying by content hash means a renamed or moved file keeps its cover, and
// the same song in two folders is only extracted once.
package cover

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"musicstream/internal/catalog"
)

// ErrNoCover means the song has no picture to show (or is a video, which
// shows its own picture).
var ErrNoCover = errors.New("no cover art")

var contentHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Extractor runs ffmpeg to pull covers out of song files.
type Extractor struct {
	ffmpeg string
	dir    string
	// jobs is a semaphore: a slot must be taken before ffmpeg starts, so at
	// most cap(jobs) ffmpeg processes run at once however many requests come
	// in (someone scrolling through 200 songs can't start 200 processes).
	jobs chan struct{}
}

// New makes an Extractor that writes into dir and runs at most maxJobs
// ffmpeg processes at the same time.
func New(ffmpeg, dir string, maxJobs int) *Extractor {
	return &Extractor{ffmpeg: ffmpeg, dir: dir, jobs: make(chan struct{}, max(1, maxJobs))}
}

// Path returns where the song's cover is on disk, extracting it on the
// first call. hash is the song's content hash and source its file.
func (e *Extractor) Path(ctx context.Context, hash, source string) (string, error) {
	// The hash becomes part of a file name, so it must be exactly a hash:
	// nothing like "../" can ever reach the file system.
	if !contentHash.MatchString(hash) {
		return "", fmt.Errorf("cover: bad content hash %q", hash)
	}
	if catalog.IsVideoFile(source) {
		return "", ErrNoCover
	}
	final := filepath.Join(e.dir, hash+".jpg")
	none := filepath.Join(e.dir, hash+".none")
	if path, err, done := cached(final, none); done {
		return path, err
	}

	select {
	case e.jobs <- struct{}{}:
		defer func() { <-e.jobs }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	// While we waited for a slot, another request may have done the work.
	if path, err, done := cached(final, none); done {
		return path, err
	}
	return final, e.extract(ctx, source, final, none)
}

// cached answers from the files a previous call left, if there are any.
func cached(final, none string) (path string, err error, done bool) {
	if _, err := os.Stat(final); err == nil {
		return final, nil, true
	}
	if _, err := os.Stat(none); err == nil {
		return "", ErrNoCover, true
	}
	return "", nil, false
}

func (e *Extractor) extract(ctx context.Context, source, final, none string) error {
	if err := os.MkdirAll(e.dir, 0o755); err != nil {
		return err
	}
	// ffmpeg writes to a temporary name, and only a finished file is renamed
	// into place. A rename is atomic, so a reader never sees half a picture,
	// and two requests racing each other both end with the same whole file.
	tmp, err := os.CreateTemp(e.dir, ".tmp-*.jpg")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpName) // no-op once renamed

	// -map 0:v:0 picks the first picture stream (in a song, the cover).
	// It is always re-encoded as JPEG, so a PNG cover is served correctly as
	// image/jpeg too; one small image costs a few milliseconds.
	cmd := exec.CommandContext(ctx, e.ffmpeg, "-v", "error", "-y", "-i", source,
		"-an", "-map", "0:v:0", "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "3",
		"-f", "image2", tmpName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		// "matches no streams": the file has no picture. Remember that, so
		// ffmpeg never runs for this song again. Any other failure (ffmpeg
		// missing, file unreadable) might be fixed later, so it isn't kept.
		if strings.Contains(string(out), "matches no streams") {
			if werr := os.WriteFile(none, nil, 0o644); werr != nil {
				return werr
			}
			return ErrNoCover
		}
		return fmt.Errorf("cover: ffmpeg: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return os.Rename(tmpName, final)
}
