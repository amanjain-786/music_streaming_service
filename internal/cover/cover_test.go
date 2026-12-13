package cover

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const testHash = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func needFFmpeg(t *testing.T) string {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed")
	}
	return ffmpeg
}

// makeAudio writes a 2-second tone to dir/name. With picture, the file also
// carries a 64x64 red JPEG as its cover art, the way music taggers store it.
func makeAudio(t *testing.T, ffmpeg, dir, name string, picture bool) string {
	t.Helper()
	out := filepath.Join(dir, name)
	args := []string{"-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2"}
	if picture {
		args = append(args, "-f", "lavfi", "-i", "color=red:s=64x64:d=1", "-frames:v", "1",
			"-map", "0", "-map", "1", "-c:v", "mjpeg", "-disposition:v", "attached_pic")
	}
	args = append(args, "-b:a", "64k", out)
	if b, err := exec.Command(ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("make %s: %v %s", name, err, b)
	}
	return out
}

func TestPathExtractsEmbeddedPicture(t *testing.T) {
	ffmpeg := needFFmpeg(t)
	dir := t.TempDir()
	source := makeAudio(t, ffmpeg, dir, "song.mp3", true)
	covers := filepath.Join(dir, "covers")
	e := New(ffmpeg, covers, 2)

	path, err := e.Path(context.Background(), testHash, source)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(covers, testHash+".jpg"); path != want {
		t.Fatalf("path = %s, want %s", path, want)
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(data, []byte{0xFF, 0xD8}) {
		t.Fatalf("not a JPEG (err %v, % x)", err, data[:min(4, len(data))])
	}
	again, err := e.Path(context.Background(), testHash, source)
	if err != nil || again != path {
		t.Fatalf("second call: %s, %v", again, err)
	}
}

func TestPathWithoutPictureIsCachedMiss(t *testing.T) {
	ffmpeg := needFFmpeg(t)
	dir := t.TempDir()
	source := makeAudio(t, ffmpeg, dir, "plain.mp3", false)
	covers := filepath.Join(dir, "covers")

	if _, err := New(ffmpeg, covers, 2).Path(context.Background(), testHash, source); !errors.Is(err, ErrNoCover) {
		t.Fatalf("err = %v, want ErrNoCover", err)
	}
	if _, err := os.Stat(filepath.Join(covers, testHash+".none")); err != nil {
		t.Fatalf("miss not remembered: %v", err)
	}
	// An ffmpeg that can't run proves the answer came from the marker.
	broken := New(filepath.Join(dir, "no-such-ffmpeg"), covers, 2)
	if _, err := broken.Path(context.Background(), testHash, source); !errors.Is(err, ErrNoCover) {
		t.Fatalf("second call err = %v, want ErrNoCover", err)
	}
}

func TestPathRejectsBadHashAndVideos(t *testing.T) {
	dir := t.TempDir()
	e := New(filepath.Join(dir, "no-such-ffmpeg"), filepath.Join(dir, "covers"), 2)

	_, err := e.Path(context.Background(), "../x", filepath.Join(dir, "a.mp3"))
	if err == nil || errors.Is(err, ErrNoCover) {
		t.Fatalf("bad hash: err = %v, want a real error", err)
	}
	if _, err := e.Path(context.Background(), testHash, filepath.Join(dir, "clip.mp4")); !errors.Is(err, ErrNoCover) {
		t.Fatalf("video: err = %v, want ErrNoCover", err)
	}
}

func TestConcurrentCallsGetOneFile(t *testing.T) {
	ffmpeg := needFFmpeg(t)
	dir := t.TempDir()
	source := makeAudio(t, ffmpeg, dir, "song.mp3", true)
	covers := filepath.Join(dir, "covers")
	e := New(ffmpeg, covers, 2)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := e.Path(context.Background(), testHash, source)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(covers)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 1 || !strings.HasSuffix(names[0], ".jpg") {
		t.Fatalf("covers folder = %v, want exactly one .jpg", names)
	}
}
