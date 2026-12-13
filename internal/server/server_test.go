package server

import (
	"bytes"
	"compress/gzip"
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
	"slices"
	"strings"
	"testing"
	"time"

	"musicstream/internal/auth"
	"musicstream/internal/catalog"
	"musicstream/internal/hls"
	"musicstream/internal/store"
)

func init() { auth.UseFastHashingForTests() }

// testApp is a real Server on a temporary database and media folder holding
// one song, with three accounts: root (admin), alice and bob.
type testApp struct {
	t      *testing.T
	h      http.Handler
	srv    *Server
	auth   *auth.Service
	store  *store.Store
	hlsDir string
	root   string // the media folder
	songID int64
	hash   string           // the song's content hash
	ids    map[string]int64 // username -> user ID
}

// session is the cookies a browser would hold after logging in.
type session []*http.Cookie

var passwords = map[string]string{"root": "rootpass1", "alice": "alicepass", "bob": "bobpass12"}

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
	svc, err := auth.NewService(ctx, st, logger)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, name := range []string{"root", "alice", "bob"} {
		role := "user"
		if name == "root" {
			role = "admin"
		}
		u, err := svc.CreateUser(ctx, name, passwords[name], role, "pro") // pro: every feature, as before plans
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = u.ID
	}
	hlsDir := filepath.Join(base, "hls")
	srv, err := New(st, svc, Config{HLSDir: hlsDir}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return &testApp{t: t, h: srv.Handler(), srv: srv, auth: svc, store: st, hlsDir: hlsDir, root: root,
		songID: songs[0].ID, hash: songs[0].ContentHash, ids: ids}
}

// login posts the login form and returns the response and the cookies set.
func (a *testApp) login(user, pass string) (*httptest.ResponseRecorder, session) {
	a.t.Helper()
	form := url.Values{"username": {user}, "password": {pass}, "next": {"/?song=1"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec, session(rec.Result().Cookies())
}

func (a *testApp) mustLogin(user string) session {
	a.t.Helper()
	_, s := a.login(user, passwords[user])
	if s.get(auth.AccessCookie) == nil || s.get(auth.RefreshCookie) == nil {
		a.t.Fatalf("login as %s failed", user)
	}
	return s
}

func (s session) get(name string) *http.Cookie {
	for _, c := range s {
		if c.Name == name && c.MaxAge >= 0 {
			return c
		}
	}
	return nil
}

// with returns the session updated by the Set-Cookie headers of a response.
func (s session) with(rec *httptest.ResponseRecorder) session {
	out := session{}
	updated := map[string]*http.Cookie{}
	for _, c := range rec.Result().Cookies() {
		updated[c.Name] = c
	}
	for _, c := range s {
		if u, ok := updated[c.Name]; ok {
			c = u
			delete(updated, c.Name)
		}
		out = append(out, c)
	}
	for _, c := range updated {
		out = append(out, c)
	}
	return out
}

// do sends a request with the session's cookies. A non-nil body is sent as JSON.
func (a *testApp) do(s session, method, target string, body any) *httptest.ResponseRecorder {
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
	for _, c := range s {
		if c.MaxAge >= 0 && c.Value != "" {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func TestLoginFlow(t *testing.T) {
	app := newTestApp(t)

	if rec, s := app.login("alice", "nope"); rec.Code != http.StatusUnauthorized || len(s) != 0 {
		t.Fatalf("wrong password: %d, cookies %v; want 401 and no cookies", rec.Code, s)
	}
	rec, s := app.login("alice", "alicepass")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?song=1" {
		t.Fatalf("login: %d to %q; want 303 to next", rec.Code, rec.Header().Get("Location"))
	}
	access, refresh := s.get(auth.AccessCookie), s.get(auth.RefreshCookie)
	if access == nil || refresh == nil {
		t.Fatalf("login set cookies %v; want access and refresh", s)
	}
	for _, c := range []*http.Cookie{access, refresh} {
		if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode {
			t.Fatalf("cookie %s is missing HttpOnly or SameSite=Strict", c.Name)
		}
	}
	if access.Path != "/" || refresh.Path != "/api/auth" {
		t.Fatalf("cookie paths: access %q, refresh %q; want / and /api/auth", access.Path, refresh.Path)
	}

	// Refresh rotates the refresh token; logout revokes it.
	refreshed := app.do(s, "POST", "/api/auth/refresh", map[string]any{})
	if refreshed.Code != http.StatusOK {
		t.Fatalf("refresh: %d %s", refreshed.Code, refreshed.Body)
	}
	next := s.with(refreshed)
	if next.get(auth.RefreshCookie).Value == refresh.Value {
		t.Fatal("refresh did not rotate the refresh token")
	}
	if rec := app.do(next, "GET", "/api/me", nil); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"alice"`) {
		t.Fatalf("/api/me after refresh: %d %s", rec.Code, rec.Body)
	}
	app.do(next, "POST", "/logout", nil)
	if rec := app.do(next, "POST", "/api/auth/refresh", map[string]any{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("refresh after logout: %d; want 401", rec.Code)
	}
}

func TestIndexIdentifiesSongsByID(t *testing.T) {
	app := newTestApp(t)
	page := app.do(app.mustLogin("alice"), "GET", "/", nil)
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
	me := app.mustLogin("alice")

	// The stable URL redirects to the file under an expiring token.
	redirect := app.do(me, "GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil)
	fileURL := redirect.Header().Get("Location")
	if redirect.Code != http.StatusFound || !strings.HasPrefix(fileURL, fmt.Sprintf("/api/songs/%d/file?t=", app.songID)) {
		t.Fatalf("stream: %d to %q; want 302 to the file with a token", redirect.Code, fileURL)
	}
	rec := app.do(me, "GET", fileURL, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "fake mp3 bytes" || rec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("file: %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	req := httptest.NewRequest("GET", fileURL, nil)
	req.AddCookie(me.get(auth.AccessCookie))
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
		if rec := app.do(me, "GET", target, nil); rec.Code != want {
			t.Errorf("GET %s = %d; want %d", target, rec.Code, want)
		}
	}
}

func TestPlaysAndPlaybackTakeJSONSongIDs(t *testing.T) {
	app := newTestApp(t)
	me := app.mustLogin("alice")

	if rec := app.do(me, "POST", "/api/plays", map[string]any{"song_id": app.songID}); rec.Code != http.StatusNoContent {
		t.Fatalf("record play: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(me, "POST", "/api/plays", map[string]any{"song_id": 999999}); rec.Code != http.StatusNotFound {
		t.Fatalf("play of unknown song: %d; want 404", rec.Code)
	}
	if rec := app.do(me, "POST", "/api/plays", map[string]any{"song": app.songID}); rec.Code != http.StatusBadRequest {
		t.Fatalf("misspelled field: %d; want 400", rec.Code)
	}

	// A form post (what a malicious page on another site could send) is refused.
	req := httptest.NewRequest("POST", "/api/plays", strings.NewReader(fmt.Sprintf("song_id=%d", app.songID)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(me.get(auth.AccessCookie))
	form := httptest.NewRecorder()
	app.h.ServeHTTP(form, req)
	if form.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form-encoded play: %d; want 415", form.Code)
	}

	save := map[string]any{"song_id": app.songID, "position": 81.5}
	if rec := app.do(me, "PUT", "/api/playback", save); rec.Code != http.StatusNoContent {
		t.Fatalf("save playback: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(me, "PUT", "/api/playback", map[string]any{"song_id": app.songID, "position": -3}); rec.Code != http.StatusBadRequest {
		t.Fatalf("negative position: %d; want 400", rec.Code)
	}
	// Templates checked out with Windows line endings render "\r\n".
	page := strings.ReplaceAll(app.do(me, "GET", "/", nil).Body.String(), "\r", "")
	if !strings.Contains(page, fmt.Sprintf(`id="savedPlaybackState"
          data-song-id="%d"`, app.songID)) || !strings.Contains(page, `data-position="81.500"`) {
		t.Fatal("index does not offer the saved resume point")
	}
}

func TestPlaylistsAPI(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice")
	bob := app.mustLogin("bob")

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
	me := app.mustLogin("alice")

	page := app.do(me, "GET", "/no/such/page", nil)
	if page.Code != http.StatusNotFound || !strings.HasPrefix(page.Header().Get("Content-Type"), "text/html") ||
		!strings.Contains(page.Body.String(), "This track doesn't exist.") ||
		!strings.Contains(page.Body.String(), "/no/such/page") {
		t.Fatalf("404 page: %d %q", page.Code, page.Header().Get("Content-Type"))
	}

	// The requested path is shown on the page, so it must be HTML-escaped.
	xss := app.do(me, "GET", "/%3Cscript%3Ealert(1)%3C%2Fscript%3E", nil)
	if strings.Contains(xss.Body.String(), "<script>alert(1)") {
		t.Fatal("404 page reflects the path without escaping it")
	}

	// The API gets plain text, and a wrong method still gets 405.
	if api := app.do(me, "GET", "/api/nothing", nil); api.Code != http.StatusNotFound || strings.Contains(api.Body.String(), "<html") {
		t.Fatalf("API 404: %d %q", api.Code, api.Body.String())
	}
	if wrong := app.do(me, "GET", "/api/plays", nil); wrong.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /api/plays = %d; want 405", wrong.Code)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	app := newTestApp(t)
	var last *httptest.ResponseRecorder
	// A different username each time, so the per-username backoff never
	// kicks in and this tests only the per-address limit.
	for i := 0; i <= loginRateLimit; i++ {
		last, _ = app.login(fmt.Sprintf("guess%d", i), "wrongpass")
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
		{"GET", "/", http.StatusSeeOther}, // needs login
		{"GET", "/admin", http.StatusSeeOther},
		{"GET", "/api/me", http.StatusUnauthorized},   // API calls get 401, not a redirect
		{"GET", "/no/such/page", http.StatusSeeOther}, // 404s aren't revealed before login
		{"POST", "/api/plays", http.StatusUnauthorized},
	}
	for _, c := range cases {
		if rec := app.do(nil, c.method, c.target, nil); rec.Code != c.want {
			t.Errorf("%s %s = %d; want %d", c.method, c.target, rec.Code, c.want)
		}
	}
}

func TestAdminAPIIsForAdminsOnly(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice")

	// Non-admins can't even tell the admin area exists.
	if rec := app.do(alice, "GET", "/api/admin/users", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("alice lists users: %d; want 404", rec.Code)
	}
	if rec := app.do(alice, "POST", "/api/admin/users", map[string]any{"username": "eve", "password": "evepass123"}); rec.Code != http.StatusNotFound {
		t.Fatalf("alice creates a user: %d; want 404", rec.Code)
	}
	if rec := app.do(alice, "GET", "/admin", nil); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "This track doesn't exist") {
		t.Fatalf("alice opens /admin: %d; want the 404 page", rec.Code)
	}
	if page := app.do(alice, "GET", "/", nil).Body.String(); strings.Contains(page, `href="/admin"`) {
		t.Fatal("the menu shows 'Manage users' to a non-admin")
	}

	root := app.mustLogin("root")
	if rec := app.do(root, "GET", "/admin", nil); rec.Code != http.StatusOK {
		t.Fatalf("root opens /admin: %d", rec.Code)
	}
	if page := app.do(root, "GET", "/", nil).Body.String(); !strings.Contains(page, `href="/admin"`) {
		t.Fatal("the menu hides 'Manage users' from the admin")
	}
	listed := app.do(root, "GET", "/api/admin/users", nil)
	if listed.Code != http.StatusOK || strings.Contains(listed.Body.String(), "password") {
		t.Fatalf("list users: %d %s (must never include password hashes)", listed.Code, listed.Body)
	}
}

func TestAdminCreatesUsers(t *testing.T) {
	app := newTestApp(t)
	root := app.mustLogin("root")

	created := app.do(root, "POST", "/api/admin/users", map[string]any{"username": "carol", "password": "carolpass1"})
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"role":"user"`) {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if _, s := app.login("carol", "carolpass1"); s.get(auth.AccessCookie) == nil {
		t.Fatal("the new user can't log in")
	}
	for name, body := range map[string]map[string]any{
		"duplicate (any case)": {"username": "Carol", "password": "carolpass1"},
		"short password":       {"username": "dave", "password": "short"},
		"bad username":         {"username": "d a v e", "password": "davepass12"},
		"bad role":             {"username": "dave", "password": "davepass12", "role": "superuser"},
	} {
		if rec := app.do(root, "POST", "/api/admin/users", body); rec.Code < 400 {
			t.Errorf("%s: %d; want an error", name, rec.Code)
		}
	}
}

func TestPausedUserCanBrowseButNotPlay(t *testing.T) {
	app := newTestApp(t)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	stream := fmt.Sprintf("/api/songs/%d/stream", app.songID)
	userURL := fmt.Sprintf("/api/admin/users/%d", app.ids["alice"])

	if rec := app.do(root, "PATCH", userURL, map[string]any{"status": "paused"}); rec.Code != http.StatusNoContent {
		t.Fatalf("pause: %d %s", rec.Code, rec.Body)
	}

	// Alice's existing session sees the change on her very next request.
	rec := app.do(alice, "GET", stream, nil)
	if rec.Code != http.StatusForbidden || rec.Header().Get(auth.StatusHeader) != "paused" {
		t.Fatalf("paused stream: %d, status header %q; want 403 and paused", rec.Code, rec.Header().Get(auth.StatusHeader))
	}
	for _, c := range []struct{ method, target string }{{"POST", "/api/plays"}, {"POST", "/api/playlists"}} {
		if rec := app.do(alice, c.method, c.target, map[string]any{"song_id": app.songID, "name": "x"}); rec.Code != http.StatusForbidden {
			t.Errorf("paused %s %s: %d; want 403", c.method, c.target, rec.Code)
		}
	}
	page := app.do(alice, "GET", "/", nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "Your account is paused") ||
		!strings.Contains(page.Body.String(), `data-account-status="paused"`) {
		t.Fatalf("paused library page: %d, banner missing", page.Code)
	}
	if rec := app.do(alice, "GET", "/api/playlists", nil); rec.Code != http.StatusOK {
		t.Fatalf("paused user listing playlists: %d; want 200 (browsing is allowed)", rec.Code)
	}
	if _, s := app.login("alice", "alicepass"); s.get(auth.AccessCookie) == nil {
		t.Fatal("a paused user can't log in")
	}

	if rec := app.do(root, "PATCH", userURL, map[string]any{"status": "active"}); rec.Code != http.StatusNoContent {
		t.Fatalf("resume: %d", rec.Code)
	}
	if rec := app.do(alice, "GET", stream, nil); rec.Code != http.StatusFound || rec.Header().Get(auth.StatusHeader) != "active" {
		t.Fatalf("after resume: %d %q", rec.Code, rec.Header().Get(auth.StatusHeader))
	}
}

func TestRemovedUserIsSignedOutImmediately(t *testing.T) {
	app := newTestApp(t)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	app.do(alice, "POST", "/api/playlists", map[string]any{"name": "Mine"})

	if rec := app.do(root, "DELETE", fmt.Sprintf("/api/admin/users/%d", app.ids["alice"]), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("remove: %d %s", rec.Code, rec.Body)
	}
	// Her access token hasn't expired, but it stops working at once...
	if rec := app.do(alice, "GET", "/api/me", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("removed user's next request: %d; want 401", rec.Code)
	}
	// ...and the refresh token can't bring her back.
	if rec := app.do(alice, "POST", "/api/auth/refresh", map[string]any{}); rec.Code != http.StatusUnauthorized {
		t.Fatalf("removed user's refresh: %d; want 401", rec.Code)
	}
	if rec, _ := app.login("alice", "alicepass"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("removed user logging in: %d; want 401", rec.Code)
	}
	if rec := app.do(root, "DELETE", fmt.Sprintf("/api/admin/users/%d", app.ids["alice"]), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("removing her twice: %d; want 404", rec.Code)
	}
}

func TestAdminCantLockThemselvesOut(t *testing.T) {
	app := newTestApp(t)
	root := app.mustLogin("root")
	me := fmt.Sprintf("/api/admin/users/%d", app.ids["root"])
	for _, c := range []struct {
		method string
		body   any
	}{
		{"PATCH", map[string]any{"status": "paused"}},
		{"PATCH", map[string]any{"role": "user"}},
		{"DELETE", nil},
	} {
		if rec := app.do(root, c.method, me, c.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s on myself %v: %d; want 400", c.method, c.body, rec.Code)
		}
	}
	// Promoting someone else works, and takes effect on their next request.
	alice := app.mustLogin("alice")
	app.do(root, "PATCH", fmt.Sprintf("/api/admin/users/%d", app.ids["alice"]), map[string]any{"role": "admin"})
	if rec := app.do(alice, "GET", "/api/admin/users", nil); rec.Code != http.StatusOK {
		t.Fatalf("newly promoted alice lists users: %d; want 200", rec.Code)
	}
}

func TestPasswordChangesSignOutOtherDevices(t *testing.T) {
	app := newTestApp(t)
	laptop, phone := app.mustLogin("alice"), app.mustLogin("alice")

	if rec := app.do(laptop, "PUT", "/api/account/password",
		map[string]any{"current_password": "wrong", "new_password": "newalicepass"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("wrong current password: %d; want 400", rec.Code)
	}
	rec := app.do(laptop, "PUT", "/api/account/password",
		map[string]any{"current_password": "alicepass", "new_password": "newalicepass"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("change password: %d %s", rec.Code, rec.Body)
	}
	laptop = laptop.with(rec)
	if rec := app.do(laptop, "GET", "/api/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("the device that changed the password: %d; want still signed in", rec.Code)
	}
	if rec := app.do(phone, "GET", "/api/me", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the other device: %d; want signed out", rec.Code)
	}
	if _, s := app.login("alice", "newalicepass"); s.get(auth.AccessCookie) == nil {
		t.Fatal("can't log in with the new password")
	}

	// Admin reset works the same way, for someone else.
	root := app.mustLogin("root")
	if rec := app.do(root, "PUT", fmt.Sprintf("/api/admin/users/%d/password", app.ids["alice"]),
		map[string]any{"password": "resetpass1"}); rec.Code != http.StatusNoContent {
		t.Fatalf("admin reset: %d %s", rec.Code, rec.Body)
	}
	if rec := app.do(laptop, "GET", "/api/me", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("after admin reset, alice's laptop: %d; want signed out", rec.Code)
	}
}

// transcodeForTest makes a tiny encrypted HLS stream for the test song, the
// way the transcode command would, without needing ffmpeg: one level (128k)
// with two chunks of fake TS bytes.
func (a *testApp) transcodeForTest() (key []byte, plain [][]byte) {
	a.t.Helper()
	key = []byte("0123456789abcdef")
	dir := filepath.Join(a.hlsDir, a.hash, "128")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		a.t.Fatal(err)
	}
	playlist := "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n" +
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:6.0,\nseg_00000.ts\n#EXTINF:2.5,\nseg_00001.ts\n#EXT-X-ENDLIST\n"
	os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte(playlist), 0o644)
	for i := range 2 {
		chunk := []byte(strings.Repeat(fmt.Sprintf("chunk %d ", i), 30))
		enc, err := hls.EncryptChunk(key, uint64(i), chunk)
		if err != nil {
			a.t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("seg_%05d.ts", i)), enc, 0o644)
		plain = append(plain, chunk)
	}
	err := a.store.SaveSongStream(context.Background(), store.SongStream{
		SongID: a.songID, Key: key, Levels: []int{128}, SourceKbps: 192, Duration: 8.5, SizeBytes: 1,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return key, plain
}

// playlistURLs returns the key URL and chunk URLs of a served media playlist.
func playlistURLs(t *testing.T, playlist string) (key string, chunks []string) {
	t.Helper()
	for _, line := range strings.Split(playlist, "\n") {
		if after, ok := strings.CutPrefix(line, `#EXT-X-KEY:METHOD=AES-128,URI="`); ok {
			key = strings.TrimSuffix(after, `"`)
		} else if strings.HasPrefix(line, "/hls/") {
			chunks = append(chunks, line)
		}
	}
	if key == "" || len(chunks) == 0 {
		t.Fatalf("playlist has no key or chunks:\n%s", playlist)
	}
	return key, chunks
}

func TestHLSPlayback(t *testing.T) {
	app := newTestApp(t)
	key, plain := app.transcodeForTest()
	alice := app.mustLogin("alice")
	base := fmt.Sprintf("/api/songs/%d/hls/", app.songID)

	// The library tells the page to use HLS for this song.
	if page := app.do(alice, "GET", "/", nil).Body.String(); !strings.Contains(page, `data-stream="hls"`) {
		t.Fatal(`library page doesn't mark the song data-stream="hls"`)
	}

	master := app.do(alice, "GET", base+"master.m3u8", nil)
	if master.Code != http.StatusOK || !strings.Contains(master.Body.String(), "\n128.m3u8\n") ||
		master.Header().Get("Content-Type") != "application/vnd.apple.mpegurl" {
		t.Fatalf("master: %d %q\n%s", master.Code, master.Header().Get("Content-Type"), master.Body)
	}
	media := app.do(alice, "GET", base+"128.m3u8", nil)
	if media.Code != http.StatusOK || media.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("media playlist: %d %q", media.Code, media.Header().Get("Cache-Control"))
	}
	keyURL, chunks := playlistURLs(t, media.Body.String())
	if len(chunks) != 2 || !strings.Contains(chunks[0], "?t=") || !strings.HasPrefix(keyURL, "key?t=") {
		t.Fatalf("playlist URLs lack tokens: key %q, chunks %v", keyURL, chunks)
	}

	// The player's steps: key (with login), then chunks (token only), then decrypt.
	gotKey := app.do(alice, "GET", base+keyURL, nil)
	if gotKey.Code != http.StatusOK || !bytes.Equal(gotKey.Body.Bytes(), key) || gotKey.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("key: %d %q", gotKey.Code, gotKey.Header().Get("Cache-Control"))
	}
	for i, chunkURL := range chunks {
		rec := app.do(nil, "GET", chunkURL, nil) // no cookies at all
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "video/mp2t" {
			t.Fatalf("chunk %d: %d", i, rec.Code)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("chunk")) {
			t.Fatalf("chunk %d was sent unencrypted", i)
		}
		decrypted, err := hls.DecryptChunk(gotKey.Body.Bytes(), uint64(i), rec.Body.Bytes())
		if err != nil || !bytes.Equal(decrypted, plain[i]) {
			t.Fatalf("chunk %d doesn't decrypt with the key and its number: %v", i, err)
		}
	}

	// The original file is not available for a transcoded song.
	if rec := app.do(alice, "GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("direct stream of a transcoded song: %d; want 404", rec.Code)
	}
}

func TestHLSKeyAndChunksAreProtected(t *testing.T) {
	app := newTestApp(t)
	app.transcodeForTest()
	alice, bob := app.mustLogin("alice"), app.mustLogin("bob")
	base := fmt.Sprintf("/api/songs/%d/hls/", app.songID)
	keyURL, chunks := playlistURLs(t, app.do(alice, "GET", base+"128.m3u8", nil).Body.String())
	token := strings.TrimPrefix(keyURL, "key?t=")

	cases := []struct {
		name string
		s    session
		url  string
		want int
	}{
		{"master without login", nil, base + "master.m3u8", http.StatusUnauthorized},
		{"key without login", nil, base + keyURL, http.StatusUnauthorized},
		{"key without token", alice, base + "key", http.StatusForbidden},
		{"alice's key link used by bob", bob, base + keyURL, http.StatusForbidden},
		{"tampered token", alice, base + "key?t=" + token + "x", http.StatusForbidden},
		{"chunk without token", nil, strings.Split(chunks[0], "?")[0], http.StatusForbidden},
		{"chunk token for another song", nil, strings.Replace(chunks[0], fmt.Sprintf("/hls/%d/", app.songID), "/hls/999/", 1), http.StatusForbidden},
		{"level the song doesn't have", nil, strings.Replace(chunks[0], "/128/", "/256/", 1), http.StatusNotFound},
		{"chunk name that isn't a chunk", nil, strings.Replace(chunks[0], "seg_00000.ts", "index.m3u8", 1), http.StatusNotFound},
		{"path traversal", nil, strings.Replace(chunks[0], "seg_00000.ts", "..%2F..%2Fplays.db", 1), http.StatusNotFound},
		{"unknown level playlist", alice, base + "999.m3u8", http.StatusNotFound},
	}
	for _, c := range cases {
		if rec := app.do(c.s, "GET", c.url, nil); rec.Code != c.want {
			t.Errorf("%s: %d; want %d (%s)", c.name, rec.Code, c.want, strings.TrimSpace(rec.Body.String()))
		}
	}

	// Paused: no playlist, no key, even with a valid link.
	app.auth.SetStatus(context.Background(), app.ids["alice"], "paused")
	for _, target := range []string{base + "master.m3u8", base + keyURL} {
		if rec := app.do(alice, "GET", target, nil); rec.Code != http.StatusForbidden {
			t.Errorf("paused %s: %d; want 403", target, rec.Code)
		}
	}
}

func TestFileLinksExpireAndAreBoundToTheUser(t *testing.T) {
	app := newTestApp(t)
	alice, bob := app.mustLogin("alice"), app.mustLogin("bob")
	fileURL := app.do(alice, "GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil).Header().Get("Location")

	if rec := app.do(bob, "GET", fileURL, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("alice's file link used by bob: %d; want 403", rec.Code)
	}
	if rec := app.do(alice, "GET", strings.Split(fileURL, "?")[0], nil); rec.Code != http.StatusForbidden {
		t.Fatalf("file without token: %d; want 403", rec.Code)
	}
	if rec := app.do(nil, "GET", fileURL, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("file link without login: %d; want 401", rec.Code)
	}
}

// addSong puts another file in the media folder, rescans, and returns its ID.
func (a *testApp) addSong(name string) int64 {
	a.t.Helper()
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(a.root, name), []byte("bytes of "+name), 0o600); err != nil {
		a.t.Fatal(err)
	}
	if _, err := catalog.Scan(ctx, a.store.DB(), []string{a.root}); err != nil {
		a.t.Fatal(err)
	}
	songs, err := a.store.AvailableSongs(ctx)
	if err != nil {
		a.t.Fatal(err)
	}
	for _, song := range songs {
		if filepath.Base(song.FilePath) == name {
			return song.ID
		}
	}
	a.t.Fatalf("song %s not cataloged", name)
	return 0
}

// songIDs reads the IDs out of a JSON list of songs.
func songIDs(t *testing.T, body []byte) []int64 {
	t.Helper()
	var songs []struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &songs); err != nil {
		t.Fatalf("decode songs %s: %v", body, err)
	}
	ids := []int64{}
	for _, s := range songs {
		ids = append(ids, s.ID)
	}
	return ids
}

func TestQueueIsSavedPerUser(t *testing.T) {
	app := newTestApp(t)
	second, third := app.addSong("two.mp3"), app.addSong("three.mp3")
	alice, bob := app.mustLogin("alice"), app.mustLogin("bob")

	if rec := app.do(alice, "GET", "/api/queue", nil); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty queue: %d %s; want 200 []", rec.Code, rec.Body)
	}
	want := []int64{third, app.songID, second}
	if rec := app.do(alice, "PUT", "/api/queue", map[string]any{"song_ids": want}); rec.Code != http.StatusNoContent {
		t.Fatalf("save queue: %d %s", rec.Code, rec.Body)
	}
	// Another login of alice (her phone) sees it, in order; bob doesn't.
	phone := app.mustLogin("alice")
	if got := songIDs(t, app.do(phone, "GET", "/api/queue", nil).Body.Bytes()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("alice's queue on another device = %v; want %v", got, want)
	}
	if got := songIDs(t, app.do(bob, "GET", "/api/queue", nil).Body.Bytes()); len(got) != 0 {
		t.Fatalf("bob sees %v; want his own empty queue", got)
	}

	// A song whose file is gone is left out when the queue is read.
	os.Remove(filepath.Join(app.root, "two.mp3"))
	catalog.Scan(context.Background(), app.store.DB(), []string{app.root})
	if got := songIDs(t, app.do(alice, "GET", "/api/queue", nil).Body.Bytes()); fmt.Sprint(got) != fmt.Sprint([]int64{third, app.songID}) {
		t.Fatalf("queue after a file was removed = %v", got)
	}

	tooMany := make([]int64, maxListSongs+1)
	for i := range tooMany {
		tooMany[i] = app.songID
	}
	for name, c := range map[string]struct {
		s    session
		body any
		want int
	}{
		"not logged in":  {nil, map[string]any{"song_ids": want}, http.StatusUnauthorized},
		"unknown song":   {alice, map[string]any{"song_ids": []int64{app.songID, 99999}}, http.StatusBadRequest},
		"invalid id":     {alice, map[string]any{"song_ids": []int64{-1}}, http.StatusBadRequest},
		"too many songs": {alice, map[string]any{"song_ids": tooMany}, http.StatusBadRequest},
		"wrong field":    {alice, map[string]any{"songs": want}, http.StatusBadRequest},
	} {
		if rec := app.do(c.s, "PUT", "/api/queue", c.body); rec.Code != c.want {
			t.Errorf("%s: %d; want %d", name, rec.Code, c.want)
		}
	}
	// The failed updates left the queue alone.
	if got := songIDs(t, app.do(alice, "GET", "/api/queue", nil).Body.Bytes()); len(got) != 2 {
		t.Fatalf("queue after rejected updates = %v; want unchanged", got)
	}
}

func TestSaveQueueAsPlaylist(t *testing.T) {
	app := newTestApp(t)
	second := app.addSong("two.mp3")
	alice := app.mustLogin("alice")

	rec := app.do(alice, "POST", "/api/playlists", map[string]any{
		"name": "Sunday queue", "song_ids": []int64{second, app.songID, second},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create with songs: %d %s", rec.Code, rec.Body)
	}
	var created struct {
		Name  string `json:"name"`
		Songs []struct {
			ID int64 `json:"id"`
		} `json:"songs"`
	}
	json.Unmarshal(rec.Body.Bytes(), &created)
	if created.Name != "Sunday queue" || len(created.Songs) != 2 || created.Songs[0].ID != second {
		t.Fatalf("created = %+v; want 2 songs, %d first (repeat dropped)", created, second)
	}
	if body := app.do(alice, "GET", "/api/playlists", nil).Body.String(); !strings.Contains(body, "Sunday queue") {
		t.Fatalf("playlist not listed: %s", body)
	}

	// An unknown song rejects the whole thing: no half-made playlist.
	if rec := app.do(alice, "POST", "/api/playlists", map[string]any{"name": "Bad", "song_ids": []int64{99999}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown song: %d; want 400", rec.Code)
	}
	if body := app.do(alice, "GET", "/api/playlists", nil).Body.String(); strings.Contains(body, `"Bad"`) {
		t.Fatal("a rejected playlist was created anyway")
	}
	// The old way, a name only, still makes an empty playlist.
	if rec := app.do(alice, "POST", "/api/playlists", map[string]any{"name": "Empty"}); rec.Code != http.StatusCreated ||
		!strings.Contains(rec.Body.String(), `"songs":[]`) {
		t.Fatalf("name only: %d %s", rec.Code, rec.Body)
	}
}

func TestRemovingAUserDeletesTheirQueue(t *testing.T) {
	app := newTestApp(t)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	app.do(alice, "PUT", "/api/queue", map[string]any{"song_ids": []int64{app.songID}})
	app.do(root, "DELETE", fmt.Sprintf("/api/admin/users/%d", app.ids["alice"]), nil)
	if q, err := app.store.Queue(context.Background(), app.ids["alice"]); err != nil || len(q) != 0 {
		t.Fatalf("removed user's queue = %v, %v; want gone", q, err)
	}
}

// get sends a GET with extra headers and the session's cookies.
func (a *testApp) get(s session, target string, headers map[string]string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range s {
		if c.MaxAge >= 0 && c.Value != "" {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func gunzip(t *testing.T, body []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestResponsesAreCompressed(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice")
	gz := map[string]string{"Accept-Encoding": "gzip, deflate, br"}

	page := app.get(alice, "/", gz)
	if page.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(page.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("page headers: %v", page.Header())
	}
	if html := gunzip(t, page.Body.Bytes()); !strings.Contains(html, "<html") {
		t.Fatal("compressed page doesn't decompress to HTML")
	}
	if plain := app.get(alice, "/", nil); plain.Header().Get("Content-Encoding") != "" || !strings.Contains(plain.Body.String(), "<html") {
		t.Fatal("a client without gzip got a compressed page")
	}
	if rec := app.get(alice, "/api/playlists", gz); rec.Header().Get("Content-Encoding") != "gzip" || gunzip(t, rec.Body.Bytes()) != "[]\n" {
		t.Fatalf("JSON: %q", rec.Header().Get("Content-Encoding"))
	}

	// Media is never gzipped: it's already compressed, and Range must keep working.
	fileURL := app.do(alice, "GET", fmt.Sprintf("/api/songs/%d/stream", app.songID), nil).Header().Get("Location")
	if rec := app.get(alice, fileURL, gz); rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != "fake mp3 bytes" {
		t.Fatalf("media file was compressed: %q", rec.Header().Get("Content-Encoding"))
	}
	ranged := app.get(alice, fileURL, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=5-7"})
	if ranged.Code != http.StatusPartialContent || ranged.Body.String() != "mp3" {
		t.Fatalf("range with gzip accepted: %d %q", ranged.Code, ranged.Body.String())
	}
	if rec := app.do(alice, "PUT", "/api/queue", map[string]any{"song_ids": []int64{}}); rec.Header().Get("Content-Encoding") != "" {
		t.Fatal("204 response got a Content-Encoding")
	}
}

func TestStaticFilesAreHashedAndCached(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice")
	page := app.get(alice, "/", nil).Body.String()

	start := strings.Index(page, "/static/app.js?v=")
	if start < 0 {
		t.Fatal("page doesn't link app.js with a version hash")
	}
	url := page[start : start+strings.Index(page[start:], `"`)]

	rec := app.get(nil, url, map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" ||
		rec.Header().Get("Content-Encoding") != "gzip" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("hashed asset: %d %v", rec.Code, rec.Header())
	}
	if js := gunzip(t, rec.Body.Bytes()); !strings.Contains(js, "function playTrack") {
		t.Fatal("pre-compressed app.js doesn't decompress to the script")
	}

	// Without the hash (or with an old one): cacheable only after checking.
	plain := app.get(nil, "/static/app.js?v=old", nil)
	etag := plain.Header().Get("ETag")
	if plain.Header().Get("Cache-Control") != "no-cache" || etag == "" || plain.Header().Get("Content-Encoding") != "" {
		t.Fatalf("unversioned asset: %v", plain.Header())
	}
	if rec := app.get(nil, "/static/app.js", map[string]string{"If-None-Match": etag}); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Fatalf("revalidation: %d with %d bytes; want 304 and empty", rec.Code, rec.Body.Len())
	}
	if rec := app.get(nil, "/static/nope.js", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("missing asset: %d", rec.Code)
	}
	if rec := app.get(nil, "/favicon.svg", nil); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/svg+xml" {
		t.Fatalf("favicon: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestRecentlyPlayedIsNewestFirstAndCapped(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var songs []Song
	for i := 0; i < 14; i++ {
		song := Song{ID: int64(i + 1)}
		if i%7 != 0 { // songs 1 and 8 were never played
			song.PlayCount = 20 - i // play counts don't matter here, only time
			song.LastPlayed = base.Add(time.Duration(i) * time.Hour)
		}
		songs = append(songs, song)
	}
	recent := recentlyPlayed(songs, recentLimit)
	var got []int64
	for _, song := range recent {
		got = append(got, song.ID)
	}
	want := []int64{14, 13, 12, 11, 10, 9, 7, 6, 5, 4} // newest first, 10 at most, unplayed left out
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("recently played = %v, want %v", got, want)
	}
}

func TestPageShowsRecentlyPlayed(t *testing.T) {
	app := newTestApp(t)
	alice := app.mustLogin("alice")
	if page := app.do(alice, "GET", "/", nil).Body.String(); !strings.Contains(page, "Songs you play will show up here.") {
		t.Fatal("a new user should see the empty recently-played message")
	}
	if rec := app.do(alice, "POST", "/api/plays", map[string]any{"song_id": app.songID}); rec.Code != http.StatusNoContent {
		t.Fatalf("record play: %d", rec.Code)
	}
	page := app.do(alice, "GET", "/", nil).Body.String()
	start := strings.Index(page, `id="recentPlayed"`)
	if start < 0 {
		t.Fatal("no recently played strip")
	}
	strip := page[start : start+strings.Index(page[start:], "</section>")]
	if !strings.Contains(strip, fmt.Sprintf(`data-song-id="%d"`, app.songID)) || strings.Contains(strip, `data-played-at="0"`) {
		t.Fatalf("played song missing from the strip, or without a time:\n%s", strip)
	}
	// Another user's history is separate.
	if page := app.do(app.mustLogin("bob"), "GET", "/", nil).Body.String(); !strings.Contains(page, "Songs you play will show up here.") {
		t.Fatal("bob sees alice's recently played songs")
	}
}

func TestCoverRoute(t *testing.T) {
	app := newTestApp(t)
	s := app.mustLogin("alice")
	coverURL := fmt.Sprintf("/api/songs/%d/cover", app.songID)

	if rec := app.do(nil, "GET", coverURL, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("logged out: %d, want 401", rec.Code)
	}
	if rec := app.do(s, "GET", "/api/songs/99999/cover", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown song: %d, want 404", rec.Code)
	}

	// A cover extracted earlier is served from disk (no ffmpeg needed).
	covers := filepath.Join(app.hlsDir, "covers")
	if err := os.MkdirAll(covers, 0o755); err != nil {
		t.Fatal(err)
	}
	picture := []byte("\xFF\xD8\xFF fake jpeg")
	if err := os.WriteFile(filepath.Join(covers, app.hash+".jpg"), picture, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := app.do(s, "GET", coverURL, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("cover: %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("Cache-Control = %q, want immutable", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), picture) {
		t.Errorf("body = %q", rec.Body.Bytes())
	}

	// A song known to have no picture answers 404.
	otherID := app.addSong("other.mp3")
	songs, err := app.store.AvailableSongs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, song := range songs {
		if song.ID == otherID {
			if err := os.WriteFile(filepath.Join(covers, song.ContentHash+".none"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rec := app.do(s, "GET", fmt.Sprintf("/api/songs/%d/cover", otherID), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("no picture: %d, want 404", rec.Code)
	}
}

func TestLoginBackoffPerUsername(t *testing.T) {
	app := newTestApp(t)
	for i := 1; i <= 5; i++ {
		if rec, _ := app.login("alice", "wrongpass"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password %d: %d, want 401", i, rec.Code)
		}
	}
	rec, _ := app.login("alice", "wrongpass")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "10" {
		t.Fatalf("6th wrong password: %d Retry-After %q, want 429 and 10", rec.Code, rec.Header().Get("Retry-After"))
	}
	// The right password doesn't help while the account waits, and isn't even checked.
	rec, s := app.login("alice", passwords["alice"])
	if rec.Code != http.StatusTooManyRequests || s.get(auth.AccessCookie) != nil {
		t.Fatalf("correct password while waiting: %d, cookie %v; want 429 and no login", rec.Code, s.get(auth.AccessCookie))
	}
	if !strings.Contains(rec.Body.String(), "Too many failed sign-ins for this account") {
		t.Errorf("429 page doesn't explain the wait")
	}
	// Other accounts are not affected.
	app.mustLogin("bob")
}

func TestLoginBackoffUnknownUserLooksTheSame(t *testing.T) {
	app := newTestApp(t)
	for i := 1; i <= 5; i++ {
		if rec, _ := app.login("nosuchuser", "wrongpass"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d, want 401", i, rec.Code)
		}
	}
	if rec, _ := app.login("NoSuchUser", "wrongpass"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: %d, want 429 like a real account", rec.Code)
	}
}

const wantCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"media-src 'self' blob:; worker-src 'self' blob:; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func TestSecurityHeaders(t *testing.T) {
	app := newTestApp(t)
	for _, target := range []string{"/login", "/static/app.js", "/no/such/page", "/api/me"} {
		rec := app.do(nil, "GET", target, nil)
		h := rec.Header()
		checks := map[string]string{
			"Content-Security-Policy":    wantCSP,
			"X-Content-Type-Options":     "nosniff",
			"X-Frame-Options":            "DENY",
			"Referrer-Policy":            "same-origin",
			"Cross-Origin-Opener-Policy": "same-origin",
		}
		for name, want := range checks {
			if got := h.Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", target, name, got, want)
			}
		}
		if !strings.Contains(h.Get("Permissions-Policy"), "camera=()") {
			t.Errorf("%s: Permissions-Policy = %q", target, h.Get("Permissions-Policy"))
		}
	}
}

func TestNotFoundPageHasNoInlineCode(t *testing.T) {
	app := newTestApp(t)
	s := app.mustLogin("alice")
	body := app.do(s, "GET", "/no/such/page", nil).Body.String()
	if !strings.Contains(body, "404") {
		t.Fatalf("not the 404 page")
	}
	if strings.Contains(body, "<style") {
		t.Errorf("404 page has an inline <style> (blocked by the CSP)")
	}
	// Every <script> tag must load a file; inline code is blocked by the CSP.
	for _, part := range strings.Split(body, "<script")[1:] {
		tag, _, _ := strings.Cut(part, ">")
		if !strings.Contains(tag, "src=") {
			t.Errorf("404 page has an inline <script%s>", tag)
		}
	}
}

// setPlan has root change a user's plan through the admin API.
func (a *testApp) setPlan(root session, user, plan string) {
	a.t.Helper()
	rec := a.do(root, "PATCH", fmt.Sprintf("/api/admin/users/%d", a.ids[user]), map[string]any{"plan": plan})
	if rec.Code != http.StatusOK && rec.Code != http.StatusNoContent {
		a.t.Fatalf("set %s to %s: %d %s", user, plan, rec.Code, rec.Body.String())
	}
}

func TestFreeUserCannotUsePlaylists(t *testing.T) {
	app := newTestApp(t)
	root, alice := app.mustLogin("root"), app.mustLogin("alice")
	created := app.do(alice, "POST", "/api/playlists", map[string]any{"name": "Mine"})
	if created.Code != http.StatusCreated && created.Code != http.StatusOK {
		t.Fatalf("pro alice creates a playlist: %d", created.Code)
	}
	var p struct{ ID int64 }
	json.Unmarshal(created.Body.Bytes(), &p)

	app.setPlan(root, "alice", "free")
	// Her existing login sees the change at once.
	for _, req := range []struct {
		method, target string
		body           any
	}{
		{"GET", "/api/playlists", nil},
		{"POST", "/api/playlists", map[string]any{"name": "Another"}},
		{"POST", fmt.Sprintf("/api/playlists/%d/songs", p.ID), map[string]any{"song_id": app.songID}},
		{"DELETE", fmt.Sprintf("/api/playlists/%d", p.ID), nil},
	} {
		rec := app.do(alice, req.method, req.target, req.body)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Playlists are a Pro feature") {
			t.Errorf("free alice %s %s: %d %s; want 403 Pro feature", req.method, req.target, rec.Code, rec.Body.String())
		}
	}

	app.setPlan(root, "alice", "pro")
	listed := app.do(alice, "GET", "/api/playlists", nil).Body.String()
	if !strings.Contains(listed, `"Mine"`) {
		t.Fatalf("after upgrading back, the playlist is gone: %s", listed)
	}
}

func TestAdminOnFreePlanKeepsPlaylists(t *testing.T) {
	app := newTestApp(t)
	root := app.mustLogin("root")
	app.setPlan(root, "root", "free")
	if rec := app.do(root, "GET", "/api/playlists", nil); rec.Code != http.StatusOK {
		t.Fatalf("admin on free: %d, want 200", rec.Code)
	}
}

func TestMeReportsPlanAndFeatures(t *testing.T) {
	app := newTestApp(t)
	root, bob := app.mustLogin("root"), app.mustLogin("bob")
	var me struct {
		Plan     string   `json:"plan"`
		Features []string `json:"features"`
	}
	json.Unmarshal(app.do(bob, "GET", "/api/me", nil).Body.Bytes(), &me)
	if me.Plan != "pro" || !slices.Contains(me.Features, "playlists") || !slices.Contains(me.Features, "no_ads") {
		t.Fatalf("pro bob /api/me: %+v", me)
	}
	app.setPlan(root, "bob", "free")
	me.Features = nil
	body := app.do(bob, "GET", "/api/me", nil).Body.String()
	json.Unmarshal([]byte(body), &me)
	if me.Plan != "free" || len(me.Features) != 0 || !strings.Contains(body, `"features":[]`) {
		t.Fatalf("free bob /api/me: %s", body)
	}
}

func TestAdminSetsPlan(t *testing.T) {
	app := newTestApp(t)
	root := app.mustLogin("root")
	app.setPlan(root, "alice", "ultra")
	if list := app.do(root, "GET", "/api/admin/users", nil).Body.String(); !strings.Contains(list, `"plan":"ultra"`) {
		t.Fatalf("user list doesn't show the plan: %s", list)
	}
	rec := app.do(root, "PATCH", fmt.Sprintf("/api/admin/users/%d", app.ids["alice"]), map[string]any{"plan": "gold"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("plan gold: %d, want 400", rec.Code)
	}
	created := app.do(root, "POST", "/api/admin/users", map[string]any{"username": "carol", "password": "longenough1", "plan": "pro"})
	if !strings.Contains(created.Body.String(), `"plan":"pro"`) {
		t.Fatalf("create with plan: %d %s", created.Code, created.Body.String())
	}
	created = app.do(root, "POST", "/api/admin/users", map[string]any{"username": "dave", "password": "longenough1"})
	if !strings.Contains(created.Body.String(), `"plan":"free"`) {
		t.Fatalf("create without plan: %d %s", created.Code, created.Body.String())
	}
}
