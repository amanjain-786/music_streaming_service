package server

import (
	"context"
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

// newTestServer builds a real Server on a temporary database and media folder
// holding one song, with the account alice / pw.
func newTestServer(t *testing.T) http.Handler {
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
	if err := os.WriteFile(users, []byte("alice pw\n"), 0o600); err != nil {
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

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv, err := New(st, Config{MediaRoots: []string{root}, CredentialsFile: users}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return srv.Handler()
}

// login posts the login form and returns the session cookie.
func login(t *testing.T, h http.Handler, user, pass string) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	form := url.Values{"username": {user}, "password": {pass}, "next": {"/?song=song.mp3"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName {
			return rec, c
		}
	}
	return rec, nil
}

func TestLoginFlow(t *testing.T) {
	h := newTestServer(t)

	if rec, cookie := login(t, h, "alice", "nope"); rec.Code != http.StatusUnauthorized || cookie != nil {
		t.Fatalf("wrong password: %d, cookie %v; want 401 and no cookie", rec.Code, cookie)
	}

	rec, cookie := login(t, h, "alice", "pw")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/?song=song.mp3" || cookie == nil {
		t.Fatalf("login: %d to %q, cookie %v; want 303 to next with a cookie", rec.Code, rec.Header().Get("Location"), cookie)
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("session cookie is missing HttpOnly or SameSite=Strict: %+v", cookie)
	}

	get := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", target, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if page := get("/"); page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `data-file="song.mp3"`) {
		t.Fatalf("index: %d; want 200 listing song.mp3", page.Code)
	}
	if stream := get("/stream?file=song.mp3"); stream.Code != http.StatusOK || stream.Body.String() != "fake mp3 bytes" ||
		stream.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("stream: %d %q %q", stream.Code, stream.Header().Get("Content-Type"), stream.Body.String())
	}
	if escape := get("/stream?file=../users.txt"); escape.Code != http.StatusNotFound {
		t.Fatalf("path traversal: %d; want 404", escape.Code)
	}
}

func TestLoginIsRateLimited(t *testing.T) {
	h := newTestServer(t)
	var last *httptest.ResponseRecorder
	for i := 0; i <= loginRateLimit; i++ {
		last, _ = login(t, h, "alice", "wrong")
	}
	if last.Code != http.StatusTooManyRequests || last.Header().Get("Retry-After") == "" {
		t.Fatalf("attempt %d: %d; want 429 with Retry-After", loginRateLimit+1, last.Code)
	}
}

func TestPublicAndMethodRouting(t *testing.T) {
	h := newTestServer(t)
	cases := []struct {
		method, target string
		want           int
	}{
		{"GET", "/static/app.js", http.StatusOK}, // public, no login needed
		{"GET", "/favicon.svg", http.StatusOK},   // public
		{"GET", "/login", http.StatusOK},         // public
		{"GET", "/", http.StatusSeeOther},        // needs login
		{"POST", "/played", http.StatusUnauthorized},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.target, nil))
		if rec.Code != c.want {
			t.Errorf("%s %s = %d; want %d", c.method, c.target, rec.Code, c.want)
		}
	}

	_, cookie := login(t, h, "alice", "pw")
	req := httptest.NewRequest("GET", "/played", nil) // wrong method
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /played = %d; want 405", rec.Code)
	}
}
