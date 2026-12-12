package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSafeNextPath(t *testing.T) {
	cases := map[string]string{
		"":                       "/",
		"/":                      "/",
		"/?song=a.mp3":           "/?song=a.mp3",
		"//evil.example":         "/",
		"https://evil.example/":  "/",
		"/\\evil.example":        "/",
		"relative/path":          "/",
		"/playlists?x=1#section": "/playlists?x=1#section",
	}
	for in, want := range cases {
		if got := SafeNextPath(in); got != want {
			t.Errorf("SafeNextPath(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestRateLimiterBlocksThenRefills(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	limiter := NewRateLimiter(3, time.Minute)
	limiter.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		if ok, _ := limiter.Allow("10.0.0.1:5000"); !ok {
			t.Fatalf("attempt %d refused; want allowed", i+1)
		}
	}
	ok, wait := limiter.Allow("10.0.0.1:6000") // same IP, different port
	if ok || wait <= 0 {
		t.Fatalf("4th attempt: ok=%v wait=%v; want refused with a wait", ok, wait)
	}
	if ok, _ := limiter.Allow("10.0.0.2:5000"); !ok {
		t.Fatal("a different IP was refused")
	}

	now = now.Add(wait) // after waiting, one more attempt is allowed
	if ok, _ := limiter.Allow("10.0.0.1:5000"); !ok {
		t.Fatal("attempt after waiting was refused")
	}
}

func TestSessionsExpire(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	sessions := NewSessions(time.Hour)
	sessions.now = func() time.Time { return now }

	token, _, err := sessions.Create("alice")
	if err != nil {
		t.Fatal(err)
	}
	if user, ok := sessions.Lookup(token); !ok || user != "alice" {
		t.Fatalf("Lookup = %q, %v; want alice, true", user, ok)
	}
	now = now.Add(time.Hour + time.Second)
	if _, ok := sessions.Lookup(token); ok {
		t.Fatal("expired session was accepted")
	}
}

func TestMiddleware(t *testing.T) {
	sessions := NewSessions(time.Hour)
	token, _, err := sessions.Create("alice")
	if err != nil {
		t.Fatal(err)
	}
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, _ := User(r.Context())
		w.Write([]byte("hello " + user))
	})
	handler := Middleware(sessions, func(path string) bool { return path == "/login" }, app)

	serve := func(method, target, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := serve("GET", "/?song=x", ""); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/login?next=%2F%3Fsong%3Dx" {
		t.Fatalf("logged-out page visit: %d %q; want 303 to login with next", rec.Code, rec.Header().Get("Location"))
	}
	if rec := serve("POST", "/played", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out POST: %d; want 401", rec.Code)
	}
	if rec := serve("GET", "/", "forged-token"); rec.Code != http.StatusSeeOther {
		t.Fatalf("unknown token: %d; want 303", rec.Code)
	}
	if rec := serve("GET", "/login", ""); rec.Code != http.StatusOK {
		t.Fatalf("public path: %d; want 200", rec.Code)
	}
	if rec := serve("GET", "/", token); rec.Code != http.StatusOK || rec.Body.String() != "hello alice" {
		t.Fatalf("logged in: %d %q; want 200 hello alice", rec.Code, rec.Body.String())
	}
}

func TestCheckCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.txt")
	content := strings.Join([]string{
		"# comment",
		"",
		"alice   correct horse",
		"bob\tsecret ",
	}, "\r\n")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		user, pass string
		want       bool
	}{
		{"alice", "correct horse", true}, // passwords may contain spaces
		{"bob", "secret ", true},         // ...including a trailing one
		{"bob", "secret", false},
		{"alice", "wrong", false},
		{"carol", "correct horse", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, err := CheckCredentials(path, c.user, c.pass)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("CheckCredentials(%q, %q) = %v; want %v", c.user, c.pass, got, c.want)
		}
	}

	if err := os.WriteFile(path, []byte("# nobody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckCredentials(path, "alice", "x"); err == nil {
		t.Fatal("a file with no accounts was accepted")
	}
}
