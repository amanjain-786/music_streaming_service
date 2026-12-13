package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"musicstream/internal/store"
)

func init() { UseFastHashingForTests() }

// newTestService returns a Service on a fresh database with a controllable
// clock, and one user: alice / password1.
func newTestService(t *testing.T) (*Service, *time.Time, store.User) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	svc, err := NewService(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	svc.now = func() time.Time { return now }
	alice, err := svc.CreateUser(ctx, "alice", "password1", "user", "")
	if err != nil {
		t.Fatal(err)
	}
	return svc, &now, alice
}

// ---------------------------------------------------------------- JWT

func TestJWTRoundTripAndTampering(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1_800_000_000, 0)
	token, err := SignJWT(secret, Claims{Subject: "7", Name: "alice", Version: 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Minute).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := VerifyJWT(secret, token, now)
	if err != nil || claims.Subject != "7" || claims.Name != "alice" {
		t.Fatalf("verify = %+v, %v", claims, err)
	}

	parts := strings.Split(token, ".")
	forgedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"1","name":"admin","ver":1,"exp":9999999999}`))
	noneHeader := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	cases := map[string]string{
		"changed payload":        parts[0] + "." + forgedPayload + "." + parts[2],
		"alg none, no signature": noneHeader + "." + parts[1] + ".",
		"wrong secret":           mustSign(t, []byte("another-secret-another-secret-xx"), claims),
		"garbage":                "not.a.jwt",
		"two parts":              parts[0] + "." + parts[1],
	}
	for name, bad := range cases {
		if _, err := VerifyJWT(secret, bad, now); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: err = %v; want ErrInvalidToken", name, err)
		}
	}
	if _, err := VerifyJWT(secret, token, now.Add(time.Minute)); !errors.Is(err, ErrExpiredToken) {
		t.Errorf("expired token: err = %v; want ErrExpiredToken", err)
	}
}

func mustSign(t *testing.T, secret []byte, c Claims) string {
	t.Helper()
	token, err := SignJWT(secret, c)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// ---------------------------------------------------------------- passwords

func TestPasswordsAreHashedAndValidated(t *testing.T) {
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hash, "correct horse") || !strings.HasPrefix(hash, "$2") {
		t.Fatalf("hash %q doesn't look like bcrypt", hash)
	}
	if CheckPassword(hash, "correct horse") != nil || CheckPassword(hash, "wrong horse") == nil {
		t.Fatal("CheckPassword gave the wrong answer")
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("a 5-character password was accepted")
	}
	for _, bad := range []string{"ab", "has space", "semi;colon", strings.Repeat("x", 33)} {
		if ValidateUsername(bad) == nil {
			t.Errorf("username %q was accepted", bad)
		}
	}
	if ValidateUsername("aman.jain-92_") != nil {
		t.Error("a valid username was rejected")
	}
}

// ---------------------------------------------------------------- sessions

func TestLoginAndAuthenticate(t *testing.T) {
	ctx := context.Background()
	svc, _, alice := newTestService(t)

	if _, _, err := svc.Login(ctx, "alice", "wrong"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, _, err := svc.Login(ctx, "nobody", "password1"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("unknown user: %v (must be the same error as a wrong password)", err)
	}
	id, tokens, err := svc.Login(ctx, "ALICE", "password1") // usernames are case-insensitive
	if err != nil || id.ID != alice.ID || tokens.Access == "" || tokens.Refresh == "" {
		t.Fatalf("login = %+v, %+v, %v", id, tokens, err)
	}
	got, err := svc.Authenticate(ctx, tokens.Access)
	if err != nil || got.Username != "alice" || !got.IsActive() || got.IsAdmin() {
		t.Fatalf("authenticate = %+v, %v", got, err)
	}
}

func TestRefreshRotatesAndDetectsReuse(t *testing.T) {
	ctx := context.Background()
	svc, now, _ := newTestService(t)
	_, first, err := svc.Login(ctx, "alice", "password1")
	if err != nil {
		t.Fatal(err)
	}

	*now = now.Add(20 * time.Minute) // the access token has expired...
	if _, err := svc.Authenticate(ctx, first.Access); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("old access token: %v; want expired", err)
	}
	_, second, err := svc.Refresh(ctx, first.Refresh) // ...but the refresh token buys a new one
	if err != nil || second.Refresh == "" || second.Refresh == first.Refresh {
		t.Fatalf("refresh = %+v, %v; want a new, different refresh token", second, err)
	}
	if _, err := svc.Authenticate(ctx, second.Access); err != nil {
		t.Fatalf("new access token rejected: %v", err)
	}

	// Another tab sends the old token a few seconds later: a race, not theft.
	*now = now.Add(5 * time.Second)
	_, parallel, err := svc.Refresh(ctx, first.Refresh)
	if err != nil || parallel.Access == "" || parallel.Refresh != "" {
		t.Fatalf("refresh within grace = %+v, %v; want an access token only", parallel, err)
	}

	// The old token comes back much later: someone copied it. Revoke the login.
	*now = now.Add(time.Hour)
	if _, _, err := svc.Refresh(ctx, first.Refresh); !errors.Is(err, ErrTokenReuse) {
		t.Fatalf("reused token: %v; want ErrTokenReuse", err)
	}
	if _, _, err := svc.Refresh(ctx, second.Refresh); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("after reuse, the newest token of that login: %v; want it revoked", err)
	}
}

func TestRefreshTokenExpires(t *testing.T) {
	ctx := context.Background()
	svc, now, _ := newTestService(t)
	_, tokens, err := svc.Login(ctx, "alice", "password1")
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(RefreshTTL + time.Second)
	if _, _, err := svc.Refresh(ctx, tokens.Refresh); !errors.Is(err, ErrExpiredToken) {
		t.Fatalf("31-day-old refresh token: %v; want expired", err)
	}
}

func TestRevocationIsImmediate(t *testing.T) {
	ctx := context.Background()
	svc, _, alice := newTestService(t)

	// Pausing keeps the session but the next request sees the new status.
	_, tokens, _ := svc.Login(ctx, "alice", "password1")
	if err := svc.SetStatus(ctx, alice.ID, "paused"); err != nil {
		t.Fatal(err)
	}
	if id, err := svc.Authenticate(ctx, tokens.Access); err != nil || id.IsActive() {
		t.Fatalf("after pause: %+v, %v; want signed in but not active", id, err)
	}

	// Changing the password kills every existing token at once.
	newTokens, err := svc.ChangePassword(ctx, alice.ID, "password1", "password2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, tokens.Access); !errors.Is(err, ErrRevoked) {
		t.Fatalf("access token from before the password change: %v; want revoked", err)
	}
	if _, _, err := svc.Refresh(ctx, tokens.Refresh); err == nil {
		t.Fatal("refresh token from before the password change still works")
	}
	if _, err := svc.Authenticate(ctx, newTokens.Access); err != nil {
		t.Fatalf("this device's new token after changing password: %v", err)
	}

	// Removing the user: their still-unexpired JWT stops working right away.
	if err := svc.DeleteUser(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, newTokens.Access); !errors.Is(err, ErrRevoked) {
		t.Fatalf("token of a removed user: %v; want revoked", err)
	}
	if _, _, err := svc.Refresh(ctx, newTokens.Refresh); err == nil {
		t.Fatal("refresh token of a removed user still works")
	}
}

func TestLogoutEndsOnlyThisLogin(t *testing.T) {
	ctx := context.Background()
	svc, _, alice := newTestService(t)
	_, laptop, _ := svc.Login(ctx, "alice", "password1")
	_, phone, _ := svc.Login(ctx, "alice", "password1")

	if err := svc.Logout(ctx, laptop.Refresh); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Refresh(ctx, laptop.Refresh); err == nil {
		t.Fatal("logged-out refresh token still works")
	}
	if _, _, err := svc.Refresh(ctx, phone.Refresh); err != nil {
		t.Fatalf("the other device was logged out too: %v", err)
	}

	if err := svc.LogoutEverywhere(ctx, alice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, phone.Access); !errors.Is(err, ErrRevoked) {
		t.Fatalf("after logout-everywhere: %v; want revoked", err)
	}
}

func TestTokensSurviveRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "restart.db")
	open := func() (*store.Store, *Service) {
		st, err := store.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		svc, err := NewService(ctx, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		return st, svc
	}
	st, svc := open()
	if _, err := svc.CreateUser(ctx, "alice", "password1", "admin", ""); err != nil {
		t.Fatal(err)
	}
	_, tokens, err := svc.Login(ctx, "alice", "password1")
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, svc = open() // "restart": the signing key and users come back from the database
	defer st.Close()
	if id, err := svc.Authenticate(ctx, tokens.Access); err != nil || !id.IsAdmin() {
		t.Fatalf("after restart: %+v, %v", id, err)
	}
}

// ---------------------------------------------------------------- HTTP

func TestMiddleware(t *testing.T) {
	ctx := context.Background()
	svc, _, alice := newTestService(t)
	_, tokens, err := svc.Login(ctx, "alice", "password1")
	if err != nil {
		t.Fatal(err)
	}
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := FromContext(r.Context())
		w.Write([]byte("hello " + id.Username))
	})
	handler := Middleware(svc, func(path string) bool { return path == "/login" }, app)

	serve := func(method, target, access string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if access != "" {
			req.AddCookie(&http.Cookie{Name: AccessCookie, Value: access})
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := serve("GET", "/?song=4", ""); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/login?next=%2F%3Fsong%3D4" {
		t.Fatalf("logged-out page visit: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := serve("GET", "/api/me", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("logged-out API GET: %d; want 401, not a redirect", rec.Code)
	}
	if rec := serve("GET", "/", "forged.token.here"); rec.Code != http.StatusSeeOther {
		t.Fatalf("forged token: %d; want 303", rec.Code)
	}
	if rec := serve("GET", "/login", ""); rec.Code != http.StatusOK {
		t.Fatalf("public path: %d", rec.Code)
	}
	rec := serve("GET", "/", tokens.Access)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello alice" || rec.Header().Get(StatusHeader) != "active" {
		t.Fatalf("logged in: %d %q status=%q", rec.Code, rec.Body.String(), rec.Header().Get(StatusHeader))
	}
	svc.SetStatus(ctx, alice.ID, "paused")
	if rec := serve("GET", "/", tokens.Access); rec.Header().Get(StatusHeader) != "paused" {
		t.Fatalf("status header after pause = %q; want paused", rec.Header().Get(StatusHeader))
	}
}

func TestSafeNextPath(t *testing.T) {
	cases := map[string]string{
		"":                       "/",
		"/":                      "/",
		"/?song=4":               "/?song=4",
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
	now = now.Add(wait)
	if ok, _ := limiter.Allow("10.0.0.1:5000"); !ok {
		t.Fatal("attempt after waiting was refused")
	}
}

func TestReadCredentialsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "users.txt")
	content := "# comment\r\n\r\nalice   correct horse\r\nbob\tsecret \r\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := ReadCredentialsFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []Credential{{"alice", "correct horse"}, {"bob", "secret "}}
	if len(creds) != 2 || creds[0] != want[0] || creds[1] != want[1] {
		t.Fatalf("got %+v; want %+v", creds, want)
	}
}

func TestMediaTokens(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	m := NewMediaSigner([]byte("media-secret-media-secret-media-s"))
	m.now = func() time.Time { return now }

	token := m.Sign(PurposeHLS, 42, 7, time.Hour)
	if user, err := m.Verify(PurposeHLS, token, 42); err != nil || user != 7 {
		t.Fatalf("valid token: user %d, %v", user, err)
	}
	parts := strings.Split(token, ".")
	for name, check := range map[string]func() error{
		"another song": func() error { _, err := m.Verify(PurposeHLS, token, 43); return err },
		"another kind": func() error { _, err := m.Verify(PurposeFile, token, 42); return err },
		"another user": func() error { _, err := m.Verify(PurposeHLS, "8."+parts[1]+"."+parts[2], 42); return err },
		"later expiry": func() error { _, err := m.Verify(PurposeHLS, parts[0]+".9999999999."+parts[2], 42); return err },
		"empty":        func() error { _, err := m.Verify(PurposeHLS, "", 42); return err },
		"other secret": func() error {
			_, err := NewMediaSigner([]byte("another-secret-another-secret-xx")).Verify(PurposeHLS, token, 42)
			return err
		},
	} {
		if err := check(); !errors.Is(err, ErrMediaTokenInvalid) {
			t.Errorf("%s: %v; want ErrMediaTokenInvalid", name, err)
		}
	}
	now = now.Add(time.Hour)
	if _, err := m.Verify(PurposeHLS, token, 42); !errors.Is(err, ErrMediaTokenExpired) {
		t.Fatalf("after an hour: %v; want expired", err)
	}
}

// ---------------------------------------------------------------- plans

func TestPlanFeatures(t *testing.T) {
	cases := []struct {
		id       Identity
		features []string
	}{
		{Identity{Role: "user", Status: "active", Plan: "free"}, nil},
		{Identity{Role: "user", Status: "active", Plan: "pro"}, []string{FeatureNoAds, FeaturePlaylists}},
		{Identity{Role: "user", Status: "active", Plan: "ultra"}, []string{FeatureNoAds, FeaturePlaylists}},
		{Identity{Role: "admin", Status: "active", Plan: "free"}, []string{FeatureNoAds, FeaturePlaylists}},
		// Pausing is checked by requireActive, not by the plan.
		{Identity{Role: "admin", Status: "paused", Plan: "free"}, []string{FeatureNoAds, FeaturePlaylists}},
		{Identity{Role: "user", Status: "paused", Plan: "free"}, nil},
	}
	for _, c := range cases {
		got := c.id.Features()
		if strings.Join(got, ",") != strings.Join(c.features, ",") {
			t.Errorf("%+v: features %v, want %v", c.id, got, c.features)
		}
		for _, f := range []string{FeaturePlaylists, FeatureNoAds} {
			if want := slices.Contains(c.features, f); c.id.Can(f) != want {
				t.Errorf("%+v: Can(%s) = %v, want %v", c.id, f, !want, want)
			}
		}
	}
	if !ValidPlan("free") || !ValidPlan("pro") || !ValidPlan("ultra") || ValidPlan("gold") || ValidPlan("") {
		t.Error("ValidPlan is wrong")
	}
}

func TestSetPlanAppliesToLiveIdentity(t *testing.T) {
	svc, _, alice := newTestService(t)
	ctx := context.Background()
	if alice.Plan != "free" {
		t.Fatalf("new account plan %q, want free (an empty plan means free)", alice.Plan)
	}
	_, tokens, err := svc.Login(ctx, "alice", "password1")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetPlan(ctx, alice.ID, "pro"); err != nil {
		t.Fatal(err)
	}
	id, err := svc.Authenticate(ctx, tokens.Access)
	if err != nil || id.Plan != "pro" {
		t.Fatalf("after SetPlan: plan %q, err %v; want pro without logging in again", id.Plan, err)
	}
	if err := svc.SetPlan(ctx, alice.ID, "gold"); err == nil || !strings.Contains(err.Error(), "plan must be free, pro or ultra") {
		t.Fatalf("SetPlan(gold) error = %v", err)
	}
	if _, err := svc.CreateUser(ctx, "carol", "password1", "user", "gold"); err == nil {
		t.Fatal("CreateUser accepted plan gold")
	}
}
