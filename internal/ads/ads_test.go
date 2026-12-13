package ads

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadListsAudioFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.mp3", "a.m4a", "clip.mp4", "notes.txt", "broken.mp3"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lengths := map[string]time.Duration{"a.m4a": 15 * time.Second, "b.mp3": 30 * time.Second}
	probe := func(_ context.Context, path string) (time.Duration, error) {
		if d, ok := lengths[filepath.Base(path)]; ok {
			return d, nil
		}
		return 0, errors.New("not audio")
	}
	got, err := Load(context.Background(), dir, probe)
	if err == nil {
		t.Error("the file ffprobe couldn't read should be reported")
	}
	if len(got) != 2 {
		t.Fatalf("ads = %+v, want a and b", got)
	}
	if got[0].ID != 1 || got[0].Title != "a" || got[0].Duration != 15*time.Second ||
		got[1].ID != 2 || got[1].Title != "b" || got[1].Duration != 30*time.Second {
		t.Fatalf("ads = %+v", got)
	}

	none, err := Load(context.Background(), filepath.Join(dir, "missing"), probe)
	if err != nil || len(none) != 0 {
		t.Fatalf("missing folder: %v, %v; want no ads and no error", none, err)
	}
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestGate() (*Gate, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	g := NewGate(SongsPerAd)
	g.now = clock.now
	return g, clock
}

func TestGateAfterThreeSongs(t *testing.T) {
	g, clock := newTestGate()
	for _, song := range []int64{1, 2, 3} {
		if !g.Started(7, song) {
			t.Fatalf("song %d refused before the limit", song)
		}
	}
	if !g.Started(7, 3) || !g.Started(7, 1) {
		t.Fatal("a song already started (seek, quality change, fresh link) was refused")
	}
	if !g.Due(7) {
		t.Fatal("not due after 3 songs")
	}
	if g.Started(7, 4) {
		t.Fatal("4th song allowed without an ad")
	}
	g.Issue(7, Ad{ID: 1, Duration: 15 * time.Second})
	clock.t = clock.t.Add(10 * time.Second)
	if err := g.Done(7); !errors.Is(err, ErrTooSoon) {
		t.Fatalf("done after 10s of a 15s ad: %v, want ErrTooSoon", err)
	}
	clock.t = clock.t.Add(3500 * time.Millisecond) // 13.5s: within the 2s slack
	if err := g.Done(7); err != nil {
		t.Fatalf("done after 13.5s: %v", err)
	}
	if g.Due(7) || !g.Started(7, 4) {
		t.Fatal("after the ad, the 4th song should play")
	}
}

func TestGateDoneNeedsIssue(t *testing.T) {
	g, clock := newTestGate()
	if err := g.Done(7); !errors.Is(err, ErrNoAdPending) {
		t.Fatalf("done with nothing issued: %v", err)
	}
	for _, song := range []int64{1, 2, 3} {
		g.Started(7, song)
	}
	g.Issue(7, Ad{ID: 1, Duration: 5 * time.Second})
	clock.t = clock.t.Add(5 * time.Second)
	if err := g.Done(7); err != nil {
		t.Fatal(err)
	}
	if err := g.Done(7); !errors.Is(err, ErrNoAdPending) {
		t.Fatalf("second done: %v, want ErrNoAdPending", err)
	}
}

func TestGateUsersAreSeparate(t *testing.T) {
	g, _ := newTestGate()
	for _, song := range []int64{1, 2, 3} {
		g.Started(1, song)
	}
	if g.Started(1, 4) {
		t.Fatal("user 1 should be at the limit")
	}
	if g.Due(2) || !g.Started(2, 4) {
		t.Fatal("user 2 is affected by user 1")
	}
}

func TestPickAvoidsTheLastAd(t *testing.T) {
	list := []Ad{{ID: 1}, {ID: 2}}
	for range 50 {
		if Pick(list, 1).ID != 2 {
			t.Fatal("picked the same ad twice in a row")
		}
	}
	if Pick(list[:1], 1).ID != 1 {
		t.Fatal("with one ad, it must be that one")
	}
}
