# Login and Transport Hardening Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Per-username login backoff (5 free failures, then 10 s doubling up to 1 h), listen on 127.0.0.1 by default, and security headers on every response.

**Architecture:** `auth.LoginThrottle` is an in-memory, mutex-guarded map, checked in `handleLogin` between parsing the form and checking the password. A `securityHeaders` middleware wraps the outermost handler. The config default changes to `127.0.0.1:8080`.

**Tech Stack:** Go 1.22+ net/http, no new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-13-login-hardening-design.md`

## Global Constraints
- Work on `dev`; **no commits** (the user commits or asks); no Claude attribution.
- Backoff: failures 1–5 free; the wait after failure n (n ≥ 6) is `min(10s × 2^(n−6), 1h)`; a success resets; a record is forgotten 24 h after its last failure.
- Usernames are compared lowercased and trimmed; unknown usernames are treated exactly like real ones.
- While a username is waiting, the login answers 429 with `Retry-After` and the password is not checked.
- Exact CSP and header values as in the spec.

## Review Focus
1. A correct password sent while the username is waiting: 429, not logged in, and the failure count is unchanged.
2. Different letter case or spaces (`Alice`, ` alice `): the same record.
3. A username that doesn't exist: the same 429 behaviour after 5 failures (no way to tell which usernames exist).
4. The 404 page under the CSP: its style and script still work (moved to /static).
5. hls.js playback under the CSP: blob: media and worker allowed, no CSP errors in the console.

---

### Task 1: LoginThrottle

**Files:** Create `internal/auth/throttle.go`. Test: `internal/auth/throttle_test.go`.

**Interfaces (produces):**
- `func NewLoginThrottle() *LoginThrottle` (the time source is `now func() time.Time`, settable in tests as `t.now`)
- `func (t *LoginThrottle) Wait(username string) time.Duration`: 0 when the user may try now.
- `func (t *LoginThrottle) Failed(username string) time.Duration`: records a failure and returns the wait it starts (0 for failures 1–5).
- `func (t *LoginThrottle) Succeeded(username string)`: forgets the record.
- Constants: `throttleFreeFailures = 5`, `throttleFirstWait = 10*time.Second`, `throttleMaxWait = time.Hour`, `throttleForget = 24*time.Hour`.

- [ ] **Step 1: Write the failing tests** (fake clock)
  - `TestThrottleSchedule`: 5 failures give `Failed` = 0 and `Wait` = 0. The 6th to the 15th give `10s, 20s, 40s, 80s, 160s, 320s, 640s, 1280s, 2560s, 1h`, and the 16th gives `1h`. After failure 6, `Wait` is 10 s, then 4 s after 6 s have passed.
  - `TestThrottleSuccessResets`: 7 failures, then `Succeeded`, then `Wait` = 0 and the next failure returns 0.
  - `TestThrottleNormalizesUsername`: failures on `"Alice"`, `" alice "` and `"ALICE"` count together.
  - `TestThrottleForgetsAfterADay`: 8 failures, then the clock moves 24 h + 1 s, then `Wait` = 0 and the next failure returns 0.
- [ ] **Step 2:** `go test ./internal/auth/ -run Throttle` → FAIL (undefined).
- [ ] **Step 3:** Implement. The map is cleaned of old records at most once an hour, inside `Failed`.
- [ ] **Step 4:** `go test ./internal/auth/ -count=1` → PASS.

### Task 2: Use the throttle in handleLogin

**Files:** Modify `internal/server/server.go` (field `loginThrottle *auth.LoginThrottle`), `internal/server/handlers_auth.go`. Test: `internal/server/server_test.go`.

**Interfaces:** consumes Task 1.
- Flow: the IP limiter, then parse the form, then `if wait := s.loginThrottle.Wait(username); wait > 0` → 429 with `Retry-After` (whole seconds, rounded up) and the login page with the message `Too many failed sign-ins for this account. Try again in <N seconds|N minutes>.`. Then `Login`: on `ErrBadCredentials` call `Failed`, and if it returned a wait > 0, answer like the 429 above (status 429); on success call `Succeeded`.
- [ ] **Step 1: Write the failing tests**
  - `TestLoginBackoffPerUsername`: 5 wrong passwords for alice give 401. The 6th wrong one gives 429 with `Retry-After: 10`. Then the **correct** password gives 429, and no auth cookie is set. Bob's login still works.
  - `TestLoginBackoffUnknownUserLooksTheSame`: the same sequence for `nosuchuser` gives the same codes (401 ×5, then 429).
  - Change `TestLoginIsRateLimited` to use a different username for each attempt, so it still tests the per-address limit.
- [ ] **Step 2:** Run → FAIL (the 6th try is 401).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./... -count=1` → PASS.

### Task 3: Security headers and the 404 page

**Files:** Create `internal/server/headers.go`, `web/static/404.css`, `web/static/404.js`. Modify `internal/server/routes.go` (the outermost wrapper), `web/templates/404.html`. Test: `internal/server/server_test.go`.

**Interfaces:** produces `func securityHeaders(next http.Handler) http.Handler`, setting the exact header values from the spec on every response before calling next.
- [ ] **Step 1: Write the failing test** `TestSecurityHeaders`: for `/login`, `/static/app.js`, an unknown path and `/api/me` (logged out), every response has the exact CSP string, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin`, `Cross-Origin-Opener-Policy: same-origin`, and a `Permissions-Policy` containing `camera=()`. Also `TestNotFoundPageHasNoInlineCode`: the 404 body has no `<script>` without `src=` and no `<style`.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement. Move the 404's inline CSS and JS into `/static` files linked with `{{asset}}`.
- [ ] **Step 4:** `go test ./... -count=1` → PASS.

### Task 4: Listen on this computer by default

**Files:** Modify `internal/config/config.go` (default `127.0.0.1:8080`), `config.example.json`, the user's `config.json` (not in git), and README mentions of `:8080` if any. Test: a config test if a config test file exists; otherwise a new `internal/config/config_test.go` with `TestDefaultListensOnLoopback`.
- [ ] **Step 1:** Write the test (a config with no `listen_address` gives `127.0.0.1:8080`) → FAIL.
- [ ] **Step 2:** Implement, then update the example and the user's config. → PASS.

### Task 5: Browser check, learnings, final review
- [ ] Headless Chrome against the scratchpad test server: the login page and the library load, a song plays through hls.js, the Now playing screen opens, the 404 page renders styled, and there are **no CSP violations** (`Runtime`/`Log` console entries containing "Content Security Policy").
- [ ] `learnings/10-login-hardening.md` (what, why, trade-offs, the known lockout limitation, interview Q&A); remove the done items from `FUTURE_IDEAS.md` if any are listed.
- [ ] `go vet ./...`, `go test ./... -count=1`, `node --check` on the JS files, then a self-review of the diff.
