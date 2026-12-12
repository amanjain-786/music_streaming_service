package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"musicstream/internal/auth"
	"musicstream/internal/catalog"
	"musicstream/internal/store"
)

// testApp is a real Server on a temporary database and media folder holding
// one song, with two accounts: alice / pw and bob / pw2.
type testApp struct {
	t      *testing.T
	h      http.Handler
	songID int64
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	ctx := context.Background()
	base := t.TempDir()
	root := filepath.Join(base, "music")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "song.mp3"), []byte("fake mp3 bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	users := filepath.Join(base, "users.txt")
	if err := os.WriteFile(users, []byte("alice pw\nbob pw2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(ctx, filepath.Join(base, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := catalog.Scan(ctx, st.DB(), []string{root}); err != nil {
		t.Fatal(err)
	}
	songs, err := st.AvailableSongs(ctx)
	if err != nil || len(songs) != 1 {
		t.Fatalf("test catalog: %v songs, err %v", len(songs), err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(st, Config{MediaRoots: []string{root}, CredentialsFile: users}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return &testApp{t: t, h: srv.Handler(), songID: songs[0].ID}
}

// login posts the login form and returns the response and session cookie.
func (a *testApp) login(user, pass string) (*httptest.ResponseRecorder, *http.Cookie) {
	a.t.Helper()
	form := url.Values{"username": {user}, "password": {pass}, "next": {"/?song=1"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			return rec, c
		}
	}
	return rec, nil
}

func (a *testApp) mustLogin(user, pass string) *http.Cookie {
	a.t.Helper()
	_, cookie := a.login(user, pass)
	if cookie == nil {
		a.t.Fatalf("login as %s failed", user)
	}
	return cookie
}

// do sends a request as the given session. A non-nil body is sent as JSON.
func (a *testApp) do(cookie *http.Cookie, method, target string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		reader = strings.NewReader(string(encoded))
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func TestLoginFlow(t *testing.T) {
	app := newTestApp(t)

	if rec, cookie := app.login("alice", "nope"); rec.Code != http.StatusUnauthorized || cookie != nil {
		t.Fatalf("wrong password: %d, cookie %v; want 401 and no cookie", rec.Code, cookie)
	}
	rec, cookie := app.login("alice", "pw")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?song=1" || cookie == nil {
		t.Fatalf("login: %d to %q, cookie %v; want 303 to next with a cookie", rec.Code, rec.Header().Get("Location"), cookie)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie is missing HttpOnly or SameSite=Strict: %+v", cookie)
	}
}

func TestIndexIdentifiesSongsByID(t *testing.T) {
	app := newTestApp(t)
	page := app.do(app.mustLogin("alice", "pw"), "GET", "/", nil)
	body := page.Body.String()
	if page.Code != http.StatusOK || !strings.Contains(body, fmt.Sprintf(`data-song-id="%d"`, app.songID)) {
		t.Fatalf("index: %d; want 200 with data-song-id=%d", page.Code, app.songID)
	}
	if strings.Contains(body, "data-file") || strings.Contains(body, "song.mp3") {
		t.Fatal("index still exposes file names or paths")
	}
}

func TestStreamByID(t *testing.T) {
	app := newTestApp(t)
	cookie := app.mustLogin("alice", "pw")

	rec := app.do(cookie, "GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "fake mp3 bytes" || rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("stream: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	req := httptest.NewRequest("GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil)
	req.AddCookie(cookie)
	req.Header.Set("Range", "bytes=5-7")
	ranged := httptest.NewRecorder()
	app.h.ServeHTTP(ranged, req)
	if ranged.Code != http.StatusPartialContent || ranged.Body.String() != "mp3" {
		t.Fatalf("range request: %d %q; want 206 \"mp3\"", ranged.Code, ranged.Body.String())
	}

	for target, want := range map[string]int{
		"/api/songs/999999/stream":     http.StatusNotFound,   // no such song
		"/api/songs/abc/stream":        http.StatusBadRequest, // not a number
		"/api/songs/-1/stream":         http.StatusBadRequest,
		"/api/songs/..%2Fusers/stream": http.StatusBadRequest, // there are no paths to traverse
		"/stream?file=../users.txt":    http.StatusNotFound,   // the old route is gone
	} {
		if rec := app.do(cookie, "GET", target, nil); rec.Code != want {
			t.Errorf("GET %s = %d; want %d", target, rec.Code, want)
		}
	}
}

func TestPlaysAndPlaybackTakeJSONSongIDs(t *testing.T) {
	app := newTestApp(t)
	cookie := app.mustLogin("alice", "pw")

	if rec := app.do(cookie, "POST", "/api/plays", map[string]any{"song_id": app.songID}); rec.Code != http.StatusNoContent {
		t.Fatalf("record play: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(cookie, "POST", "/api/plays", map[string]any{"song_id": 999999}); rec.Code != http.StatusNotFound {
		t.Fatalf("play of unknown song: %d; want 404", rec.Code)
	}
	if rec := app.do(cookie, "POST", "/api/plays", map[string]any{"song": app.songID}); rec.Code != http.StatusBadRequest {
		t.Fatalf("misspelled field: %d; want 400", rec.Code)
	}

	// A form post (what a malicious page on another site could send) is refused.
	req := httptest.NewRequest("POST", "/api/plays", strings.NewReader(fmt.Sprintf("song_id=%d", app.songID)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(cookie)
	form := httptest.NewRecorder()
	app.h.ServeHTTP(form, req)
	if form.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form-encoded play: %d; want 415", form.Code)
	}

	save := map[string]any{"song_id": app.songID, "position": 81.5}
	if rec := app.do(cookie, "PUT", "/api/playback", save); rec.Code != http.StatusNoContent {
		t.Fatalf("save playback: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(cookie, "PUT", "/api/playback", map[string]any{"song_id": app.songID, "position": -3}); rec.Code != http.StatusBadRequest {
		t.Fatalf("negative position: %d; want 400", rec.Code)
	}
	page := app.do(cookie, "GET", "/", nil).Body.String()
	if !strings.Contains(page, fmt.Sprintf(`id="savedPlaybackState"
          data-song-id="%d"`, app.songID)) || !strings.Contains(page, `data-position="81.500"`) {
		t.Fatal("index does not offer the saved resume point")
	}
}

func TestPlaylistsAPI(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice", "pw")
	bob := app.mustLogin("bob", "pw2")

	created := app.do(alice, "POST", "/api/playlists", map[string]any{"name": "  Road trip  "})
	var p playlist
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &p) != nil || p.Name != "Road trip" {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	songsURL := fmt.Sprintf("/api/playlists/%d/songs", p.ID)

	if rec := app.do(alice, "POST", songsURL, map[string]any{"song_id": app.songID}); rec.Code != http.StatusNoContent {
		t.Fatalf("add song: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(alice, "POST", songsURL, map[string]any{"song_id": 999999}); rec.Code != http.StatusNotFound {
		t.Fatalf("add unknown song: %d; want 404", rec.Code)
	}

	var lists []playlist
	listed := app.do(alice, "GET", "/api/playlists", nil)
	if json.Unmarshal(listed.Body.Bytes(), &lists) != nil || len(lists) != 1 || len(lists[0].Songs) != 1 ||
		lists[0].Songs[0].ID != app.songID || lists[0].Songs[0].Kind != "audio" {
		t.Fatalf("list: %s", listed.Body)
	}

	// Bob can't see, change or delete Alice's playlist; it looks like it doesn't exist.
	if body := app.do(bob, "GET", "/api/playlists", nil).Body.String(); strings.TrimSpace(body) != "[]" {
		t.Fatalf("bob sees playlists: %s", body)
	}
	if rec := app.do(bob, "POST", songsURL, map[string]any{"song_id": app.songID}); rec.Code != http.StatusNotFound {
		t.Fatalf("bob adds to alice's playlist: %d; want 404", rec.Code)
	}
	if rec := app.do(bob, "DELETE", fmt.Sprintf("/api/playlists/%d", p.ID), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("bob deletes alice's playlist: %d; want 404", rec.Code)
	}

	if rec := app.do(alice, "DELETE", fmt.Sprintf("%s/%d", songsURL, app.songID), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("remove song: %d", rec.Code)
	}
	if rec := app.do(alice, "DELETE", fmt.Sprintf("/api/playlists/%d", p.ID), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete playlist: %d", rec.Code)
	}
	if rec := app.do(alice, "POST", "/api/playlists", map[string]any{"name": "   "}); rec.Code != http.StatusBadRequest {
		t.Fatalf("blank name: %d; want 400", rec.Code)
	}
}

func TestNotFoundPage(t *testing.T) {
	app := newTestApp(t)
	cookie := app.mustLogin("alice", "pw")

	page := app.do(cookie, "GET", "/no/such/page", nil)
	if page.Code != http.StatusNotFound || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(page.Body.String(), "This track doesn't exist.") ||
		!strings.Contains(page.Body.String(), "/no/such/page") {
		t.Fatalf("404 page: %d %q", page.Code, page.Header().Get("Content-Type"))
	}

	// The requested path is shown on the page, so it must be HTML-escaped.
	xss := app.do(cookie, "GET", "/%3Cscript%3Ealert(1)%3C%2Fscript%3E", nil)
	if strings.Contains(xss.Body.String(), "<script>alert(1)") {
		t.Fatal("404 page reflects the path without escaping it")
	}

	// The API gets plain text, and a wrong method still gets 405.
	if api := app.do(cookie, "GET", "/api/nothing", nil); api.Code != http.StatusNotFound || strings.Contains(api.Body.String(), "<html") {
		t.Fatalf("API 404: %d %q", api.Code, api.Body.String())
	}
	if wrong := app.do(cookie, "GET", "/api/plays", nil); wrong.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/plays = %d; want 405", wrong.Code)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	app := newTestApp(t)
	var last *httptest.ResponseRecorder
	for i := 0; i <= loginRateLimit; i++ {
		last, _ = app.login("alice", "wrong")
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Fatalf("attempt %d: %d; want 429 with Retry-After", loginRateLimit+1, last.Code)
	}
}

func TestPublicAndProtectedRoutes(t *testing.T) {
	app := newTestApp(t)
	cases := []struct {
		method, target string
		want           int
	}{
		{"GET", "/static/app.js", http.StatusOK}, // public, no login needed
		{"GET", "/favicon.svg", http.StatusOK},
		{"GET", "/login", http.StatusOK},
		{"GET", "/", http.StatusSeeOther},             // needs login
		{"GET", "/no/such/page", http.StatusSeeOther}, // 404s aren't revealed before login
		{"POST", "/api/plays", http.StatusUnauthorized},
	}
	for _, c := range cases {
		if rec := app.do(nil, c.method, c.target, nil); rec.Code != c.want {
			t.Errorf("%s %s = %d; want %d", c.method, c.target, rec.Code, c.want)
		}
	}
}
