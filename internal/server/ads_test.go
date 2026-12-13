package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"musicstream/internal/ads"
	"musicstream/internal/catalog"
)

// adsTestApp is the test app with 4 songs and one 3-second ad, and a clock
// the test moves by hand.
type adsTestApp struct {
	*testApp
	songs []int64
	clock *time.Time
}

func newAdsTestApp(t *testing.T, withAd bool) *adsTestApp {
	t.Helper()
	app := newTestApp(t)
	for _, name := range []string{"two.mp3", "three.mp3", "four.mp3"} {
		if err := os.WriteFile(filepath.Join(app.root, name), []byte("more fake bytes "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if _, err := catalog.Scan(ctx, app.store.DB(), []string{app.root}); err != nil {
		t.Fatal(err)
	}
	available, err := app.store.AvailableSongs(ctx)
	if err != nil || len(available) != 4 {
		t.Fatalf("catalog: %d songs, %v", len(available), err)
	}
	var songs []int64
	for _, s := range available {
		songs = append(songs, s.ID)
	}

	if withAd {
		adPath := filepath.Join(t.TempDir(), "upgrade.mp3")
		if err := os.WriteFile(adPath, []byte("ad bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		app.srv.ads = []ads.Ad{{ID: 1, Title: "upgrade", Path: adPath, Duration: 3 * time.Second}}
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	app.srv.adGate.SetClock(func() time.Time { return now })
	return &adsTestApp{testApp: app, songs: songs, clock: &now}
}

// play starts a song the way the player does for an untranscoded file:
// /stream redirects to /file with a token, then the file is fetched.
func (a *adsTestApp) play(s session, songID int64) (int, string) {
	a.t.Helper()
	redirect := a.do(s, "GET", fmt.Sprintf("/api/songs/%d/stream", songID), nil)
	if redirect.Code != http.StatusFound {
		a.t.Fatalf("stream %d: %d", songID, redirect.Code)
	}
	rec := a.do(s, "GET", redirect.Header().Get("Location"), nil)
	return rec.Code, rec.Body.String()
}

func (a *adsTestApp) due(s session) bool {
	a.t.Helper()
	var status struct{ Due bool }
	rec := a.do(s, "GET", "/api/ads/status", nil)
	if rec.Code != http.StatusOK {
		a.t.Fatalf("ads status: %d", rec.Code)
	}
	json.Unmarshal(rec.Body.Bytes(), &status)
	return status.Due
}

func TestFreeUserHearsAnAdEveryThreeSongs(t *testing.T) {
	app := newAdsTestApp(t, true)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	app.setPlan(root, "alice", "free")

	for _, song := range app.songs[:3] {
		if code, _ := app.play(alice, song); code != http.StatusOK {
			t.Fatalf("song %d before the limit: %d", song, code)
		}
	}
	// The same song again (a seek, a fresh link) is fine.
	if code, _ := app.play(alice, app.songs[2]); code != http.StatusOK {
		t.Fatalf("replaying a started song: %d", code)
	}
	code, body := app.play(alice, app.songs[3])
	if code != http.StatusForbidden || !strings.Contains(body, "ad_due") {
		t.Fatalf("4th song: %d %s; want 403 ad_due", code, body)
	}
	if !app.due(alice) {
		t.Fatal("status should say an ad is due")
	}

	next := app.do(alice, "POST", "/api/ads/next", nil)
	var ad struct {
		ID       int64   `json:"id"`
		Title    string  `json:"title"`
		Duration float64 `json:"duration"`
		URL      string  `json:"url"`
	}
	json.Unmarshal(next.Body.Bytes(), &ad)
	if next.Code != http.StatusOK || ad.Title != "upgrade" || ad.Duration != 3 || !strings.HasPrefix(ad.URL, "/api/ads/1/file?t=") {
		t.Fatalf("next: %d %s", next.Code, next.Body.String())
	}
	file := app.do(alice, "GET", ad.URL, nil)
	if file.Code != http.StatusOK || file.Body.String() != "ad bytes" {
		t.Fatalf("ad file: %d %q", file.Code, file.Body.String())
	}

	if rec := app.do(alice, "POST", "/api/ads/done", nil); rec.Code != http.StatusConflict {
		t.Fatalf("done right away: %d, want 409", rec.Code)
	}
	*app.clock = app.clock.Add(3 * time.Second)
	if rec := app.do(alice, "POST", "/api/ads/done", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("done after the ad: %d %s", rec.Code, rec.Body.String())
	}
	if rec := app.do(alice, "POST", "/api/ads/done", nil); rec.Code != http.StatusConflict {
		t.Fatalf("second done: %d, want 409", rec.Code)
	}
	if code, _ := app.play(alice, app.songs[3]); code != http.StatusOK {
		t.Fatalf("4th song after the ad: %d", code)
	}
}

func TestProUserNeverSeesAds(t *testing.T) {
	app := newAdsTestApp(t, true)
	bob := app.mustLogin("bob")
	for _, song := range append(app.songs, app.songs[0]) {
		if code, _ := app.play(bob, song); code != http.StatusOK {
			t.Fatalf("pro bob song %d: %d", song, code)
		}
	}
	if app.due(bob) {
		t.Fatal("pro bob has an ad due")
	}
	if rec := app.do(bob, "POST", "/api/ads/next", nil); rec.Code != http.StatusConflict {
		t.Fatalf("next for pro: %d, want 409", rec.Code)
	}
}

func TestAdminOnFreeNotGated(t *testing.T) {
	app := newAdsTestApp(t, true)
	root := app.mustLogin("root")
	app.setPlan(root, "root", "free")
	for _, song := range app.songs {
		if code, _ := app.play(root, song); code != http.StatusOK {
			t.Fatalf("admin on free, song %d: %d", song, code)
		}
	}
}

func TestAdsOffWithoutFiles(t *testing.T) {
	app := newAdsTestApp(t, false)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	app.setPlan(root, "alice", "free")
	for _, song := range app.songs {
		if code, _ := app.play(alice, song); code != http.StatusOK {
			t.Fatalf("no ads configured, song %d: %d", song, code)
		}
	}
	if app.due(alice) {
		t.Fatal("an ad is due with no ad files")
	}
}

func TestAdFileNeedsOwnToken(t *testing.T) {
	app := newAdsTestApp(t, true)
	root, alice, bob := app.mustLogin("root"), app.mustLogin("alice"), app.mustLogin("bob")
	app.setPlan(root, "alice", "free")
	for _, song := range app.songs[:3] {
		app.play(alice, song)
	}
	var ad struct{ URL string }
	json.Unmarshal(app.do(alice, "POST", "/api/ads/next", nil).Body.Bytes(), &ad)
	if rec := app.do(bob, "GET", ad.URL, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("bob with alice's ad link: %d, want 403", rec.Code)
	}
}
