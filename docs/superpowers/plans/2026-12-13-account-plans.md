# Account Plans Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Free/pro/ultra plans, with one feature table enforced by the server; free accounts lose playlists and hear a server-enforced ad after every 3 songs.

**Architecture:** `users.plan` plus an `auth` feature table (`Identity.Can`). Playlist routes check `Can("playlists")`. A new `internal/ads` package loads ad files and keeps an in-memory per-user `Gate`. The HLS key and `/file` handlers ask the gate before serving a new song; `/api/ads/*` hands out and confirms ads. The page reads `plan` and `features` from `/api/me`.

**Tech Stack:** Go 1.22+ net/http, SQLite, vanilla JS. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-13-account-plans-design.md`

## Global Constraints
- Work on `dev`. **No commits** (the user asks). No Claude attribution.
- Plans are exactly `free`, `pro`, `ultra`. New accounts get `free`; **the migration sets existing accounts to `pro`**.
- Features: `playlists` → pro, ultra; `no_ads` → pro, ultra. An active admin can use every feature whatever their plan.
- Ad rule: after **3** distinct songs started since the last ad, a new song is refused with **403** `{"error":"ad_due"}`. `done` is accepted only if `elapsed >= duration − 2s` since `next`.
- Playlist refusal: **403** `{"error":"Playlists are a Pro feature"}`. Playlists are never deleted by a downgrade.
- No ad files (or a missing folder) → ads off, logged once, nobody gated.
- Existing tests keep passing. Test passwords: `root: rootpass1`, `alice: alicepass`, `bob: bobpass12`.
- CRLF working copy: check formatting with `tr -d '\r' < f | gofmt -l`.

## Review Focus
1. **Re-fetching the same song** (a quality change, a seek, an hour-old token refreshed through `handleMediaError`) must not count as a new song or hit the gate. Test in Task 3: `Started(u, 5)` twice counts once, and after 3 songs `Started(u, 3)` (already counted) is still allowed.
2. **A plan change applies instantly:** downgrade alice to free, and her very next `/api/playlists` call is 403 without a new login. Test in Task 2.
3. **An admin on the free plan** is never gated and keeps playlists. Tests in Tasks 2 and 4.
4. **`done` called twice, or without `next`:** the second call, and a call without `next`, are refused (409); the count is not reset twice. Test in Task 3.
5. **A free user while ads are off** (empty folder) plays songs indefinitely. Test in Task 4.

---

### Task 1: Plan column and feature table

**Files:** Modify `internal/store/migrate.go` (append a migration), `internal/store/users.go` (`Plan` field, `userColumns`, `CreateUser`, new `SetUserPlan`), `internal/auth/service.go` (`liveUser.plan`, `Identity.Plan`, `identityOf`, `CreateUser`, new `SetPlan`). Create `internal/auth/features.go`. Tests: `internal/store/store_test.go`, `internal/auth/auth_test.go`.

**Interfaces (produces):**
- Migration `migrateUserPlans`: `ALTER TABLE users ADD COLUMN plan TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free','pro','ultra'))`, then `UPDATE users SET plan = 'pro'`.
- `store.User.Plan string`; `func (s *Store) CreateUser(ctx, username, passwordHash, role, plan string) (User, error)`; `func (s *Store) SetUserPlan(ctx, id int64, plan string) error`.
- `auth`: `const FeaturePlaylists = "playlists"`, `FeatureNoAds = "no_ads"`; `func ValidPlan(plan string) bool`; `func (i Identity) Can(feature string) bool`; `func (i Identity) Features() []string` (sorted); `Identity.Plan string`.
- `func (s *Service) CreateUser(ctx, username, password, role, plan string) (store.User, error)` (an empty plan means `free`); `func (s *Service) SetPlan(ctx, id int64, plan string) error` (goes through `s.update`, so the live table is refreshed).
- Update every caller of `CreateUser` (the admin handler, the CLI, `import-users`, test helpers) to pass a plan.

- [ ] **Step 1: Write the failing tests**
  - `TestMigrationMakesExistingUsersPro` (store): create a user on a database at the previous version, migrate, and the user's plan is `pro`; a user created afterwards with plan `""` is rejected or defaults to `free` through `auth.Service` (see the next test).
  - `TestPlanFeatures` (auth): free can do neither; pro and ultra can do both; an active admin on free can do both; a paused admin on free can do neither. `Features()` for pro is `["no_ads","playlists"]`.
  - `TestSetPlanAppliesToLiveIdentity` (auth): create alice as free, `SetPlan(pro)`, and `Authenticate` with her existing access token returns `Plan == "pro"`. `SetPlan("gold")` errors with "plan must be free, pro or ultra".
- [ ] **Step 2:** `go test ./internal/store/ ./internal/auth/` → FAIL (build errors).
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./... -count=1` → PASS.

### Task 2: Plans in the API, admin page, CLI, and playlists gated

**Files:** Modify `internal/server/handlers_account.go` (`/api/me` adds `plan`, `features`), `handlers_admin.go` (`adminUser.Plan`; create accepts `plan`; PATCH accepts `plan`), `handlers_playlists.go`, `web/templates/admin.html` + `web/static/admin.js` (whichever renders the users table: a plan `<select>` like the role one), `cmd/musicstream/main.go` (`--plan`, default `free`), README (the `--plan` flag). Test: `internal/server/server_test.go`, `cmd/musicstream/main_test.go`.

**Interfaces:** consumes Task 1. Produces `func requireFeature(w http.ResponseWriter, r *http.Request, feature, message string) (auth.Identity, bool)` in `respond.go`: `requireActive`, then 403 JSON `{"error": message}` when `!Can(feature)`.

- [ ] **Step 1: Write the failing tests**
  - `TestFreeUserCannotUsePlaylists`: root sets alice's plan to free via PATCH; then alice's GET/POST `/api/playlists`, POST `/api/playlists/{id}/songs` and DELETE `/api/playlists/{id}` (a playlist she made while pro) all give 403 with body containing `Playlists are a Pro feature`, **without logging in again**. Root sets her back to pro: the playlist is still there.
  - `TestAdminOnFreePlanKeepsPlaylists`: root's plan set to free; root's GET `/api/playlists` is 200.
  - `TestMeReportsPlanAndFeatures`: a pro user's `/api/me` has `"plan":"pro"` and `features` containing `playlists` and `no_ads`; a free user's has an empty list.
  - `TestAdminSetsPlan`: PATCH `{"plan":"ultra"}` → 200 and the list shows `ultra`; `{"plan":"gold"}` → 400.
  - CLI: `add-user --plan pro carol` creates carol as pro; no flag gives free; `--plan gold` errors.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement. The page side is Task 5.
- [ ] **Step 4:** `go test ./... -count=1` → PASS.

### Task 3: The ads package (library and gate)

**Files:** Create `internal/ads/ads.go`, `internal/ads/gate.go`, `internal/ads/ads_test.go`.

**Interfaces (produces):**
- `type Ad struct { ID int64; Title string; Path string; Duration time.Duration }` (ID is 1-based in sorted file-name order; Title is the file name without its extension).
- `type ProbeFunc func(ctx context.Context, path string) (time.Duration, error)`
- `func Load(ctx context.Context, dir string, probe ProbeFunc) ([]Ad, error)`: audio files only (`catalog.IsMediaFile` and not `catalog.IsVideoFile`); a missing folder gives an empty list and no error; a file the probe fails on is skipped (the error is joined into a returned warning, not fatal: return the ads and `errors.Join` of the skipped ones).
- `const SongsPerAd = 3`, `const doneSlack = 2 * time.Second`
- `func NewGate(songsPerAd int) *Gate` with `now func() time.Time` settable in tests.
- `func (g *Gate) Started(userID, songID int64) bool`: false only when the song is new **and** `songsPerAd` distinct songs have started since the last ad; otherwise records it and returns true.
- `func (g *Gate) Due(userID int64) bool`
- `func (g *Gate) Issue(userID int64, ad Ad)`: records the pending ad and the time.
- `func (g *Gate) Done(userID int64) error`: `ErrNoAdPending` without a pending ad, `ErrTooSoon` before `duration − doneSlack`; on success clears the pending ad and the song set.
- `func Pick(ads []Ad, last int64) Ad`: a random ad, not `last` when there is more than one.

- [ ] **Step 1: Write the failing tests** (fake clock, fake probe)
  - `TestLoadListsAudioFiles`: a temp dir with `b.mp3`, `a.m4a`, `clip.mp4`, `notes.txt` → ads `a` (ID 1) and `b` (ID 2) with the fake durations; a missing dir → empty, nil.
  - `TestGateAfterThreeSongs`: songs 1, 2, 3 started → true; 3 again → true; `Due` true; song 4 → false; `Issue` an ad of 15 s; `Done` after 10 s → `ErrTooSoon`; after 13.5 s → nil; song 4 → true; `Due` false.
  - `TestGateDoneNeedsIssue`: `Done` with nothing issued → `ErrNoAdPending`; after a successful `Done`, a second `Done` → `ErrNoAdPending`.
  - `TestGateUsersAreSeparate`: user 1 at the limit doesn't affect user 2.
- [ ] **Step 2:** `go test ./internal/ads/` → FAIL.
- [ ] **Step 3:** Implement (a mutex and `map[int64]*userAds{songs map[int64]bool; pending *Ad; issued time.Time}`).
- [ ] **Step 4:** PASS.

### Task 4: Ads in the server

**Files:** Modify `internal/config/config.go` (`AdsDir string json:"ads_dir"`, default `ads` next to config), `config.example.json`, `.gitignore` (`ads/`), `internal/server/server.go` (`Config.Ads []ads.Ad`, field `adGate *ads.Gate`), `cmd/musicstream/main.go` (load with `hls.Transcoder{FFprobe: …}.Probe` turned into a duration; log "ads off" when empty), `internal/server/handlers_hls.go` (key), `internal/server/handlers_media.go` (file). Create `internal/server/handlers_ads.go`; add routes. Add `auth.PurposeAd = "ad"` in `mediatoken.go`. Test: `server_test.go`.

**Interfaces:** consumes Tasks 1 and 3.
- `func (s *Server) allowSong(w http.ResponseWriter, me auth.Identity, songID int64) bool`: true when ads are off or `me.Can(FeatureNoAds)`; else `s.adGate.Started`; on false writes 403 JSON `{"error":"ad_due"}`. Called in `handleHLSKey` and `handleFile` after the token check.
- `GET /api/ads/status` → `{"due": bool}` (always false when ads are off or the user has `no_ads`).
- `POST /api/ads/next` → 409 `{"error":"no ad due"}` unless due; else `Pick`, `Issue`, and `{"id","title","duration" (seconds, float),"url":"/api/ads/{id}/file?t=…"}`.
- `GET /api/ads/{id}/file?t=` → the file via `http.ServeContent`, token `PurposeAd` for this user; `Cache-Control: no-store`.
- `POST /api/ads/done` → 204, or 409 `{"error": …}` for `ErrNoAdPending` / `ErrTooSoon`.
- Tests set `Config.Ads` to one test ad (a tiny file written to the temp dir, Duration 3 s) and replace `adGate.now` with a fake clock through an unexported test hook.

- [ ] **Step 1: Write the failing tests**
  - `TestFreeUserHearsAnAdEveryThreeSongs`: alice set to free; she fetches keys (or files) for songs A, B, C → 200; song D → 403 `ad_due`; `/api/ads/status` → due; `next` → URL; that URL serves the ad bytes; `done` immediately → 409; advance the clock 3 s; `done` → 204; D → 200.
  - `TestProUserNeverSeesAds`: bob (pro) fetches 5 songs → all 200; status → not due; `next` → 409.
  - `TestAdminOnFreeNotGated`: root set to free fetches 5 → all 200.
  - `TestAdsOffWithoutFiles`: `Config.Ads` empty; free alice fetches 5 → all 200; status → not due.
  - `TestAdFileNeedsOwnToken`: bob can't use alice's ad URL (403).
  - (Use whichever media path the test app already has for songs: if the fixtures have no transcoded songs, test through `/api/songs/{id}/file` with a `PurposeFile` token from `/stream`.)
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `go test ./... -count=1` → PASS.

### Task 5: The page

**Files:** Modify `web/static/app.js`, `web/static/app.css`, `web/templates/index.html` (if a lock label needs markup).

**Interfaces:** consumes `/api/me` (`plan`, `features`) and `/api/ads/*` from Tasks 2 and 4.
- On load, store `state.features` from `/api/me`. If `playlists` is missing, add `body.no-playlists`: every playlist control (sidebar list and form, "add to playlist" buttons, "Save as playlist", the picker) shows a lock and "Pro feature" and clicking it shows a toast "Playlists are a Pro feature" instead of calling the API.
- Before starting a song (`playTrack`), when `no_ads` is missing: `GET /api/ads/status`; if due, `playAd()` first, then the song.
- `handleMediaError` backstop: before its retry, if `/api/ads/status` says due, `playAd()` then retry the song.
- `playAd()`: `POST /api/ads/next`, play the URL in the audio element (no HLS), mark `body.ad-playing`: seek bar disabled, next/previous/shuffle/queue clicks ignored with a toast "Ad playing", the title shows `Ad · m:ss` counting down. On `ended`: `POST /api/ads/done`; on 409 "too soon" (e.g. the tab was asleep), wait the difference and retry once. Then resume the queue. Pause and play still work.
- The Now playing screen shows "Ad" with no cover during an ad.

- [ ] **Step 1:** Browser checks in the scratchpad `check.mjs` (a free user `fan` with password `fanpass99`, and one ad file in the smoke config's `ads` folder):
  - the playlist sidebar shows the lock, and clicking "Save as playlist" shows the toast and makes no `/api/playlists` request;
  - after 3 songs (skip with Next), the 4th starts with an ad: the title shows `Ad ·`, Next does nothing, then the song plays after the ad ends;
  - the existing 33 checks still pass for the pro `boss` user, with no CSP violations.
- [ ] **Step 2:** Run → FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** `node --check web/static/app.js`; the browser checks pass.

### Task 6: Learnings and review
- [ ] `learnings/11-account-plans.md`: what, why (feature table vs role checks, server enforcement), the three ad approaches, what a determined user can still do (script `next`/`done` with real waits: they still wait the ad's length), the in-memory counter trade-off, interview Q&A.
- [ ] `FUTURE_IDEAS.md`: add the leftovers (payments/self-upgrade, ultra features such as lossless or offline, ads spliced into HLS server-side).
- [ ] `go vet ./...`, `go test ./... -count=1`, the gofmt check, then a self-review of the whole diff. Stop for the user's review; don't commit.
