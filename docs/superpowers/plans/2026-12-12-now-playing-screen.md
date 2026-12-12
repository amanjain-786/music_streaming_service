# Now playing screen Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A full-screen "Now playing" view (spinning record with cover art, a ring visualizer, up next), opened only with a button or the F key.

**Architecture:** A new Go package `internal/cover` extracts the embedded picture of a song once with ffmpeg and caches it on disk, served by `GET /api/songs/{id}/cover`. The view is one `<section>` in `index.html` driven by `app.js`. It shares the existing media elements, the AnalyserNode and the "what plays next" logic, which is split into a pure `peekNext()`.

**Tech Stack:** Go 1.22+ net/http, SQLite, ffmpeg; vanilla JS, CSS animations, Canvas 2D, Web Audio.

**Spec:** `docs/superpowers/specs/2026-12-12-now-playing-screen-design.md`

## Global Constraints
- Work on `dev`. **Do not commit** (the user commits after reviewing); there are no commit steps.
- No Claude attribution anywhere.
- No new dependencies (Go or JS).
- The view opens only with the player-bar button or the `F` key. Playing a song never opens it.
- Visualizer: follows the existing switch (`waves.on`) and `prefers-reduced-motion`; no network use.
- Comments and docs in the repo's plain style (short sentences, explain the why).

## Review Focus
1. Two requests for the same cover at once: both get the picture, and no half-written file is ever served (write to a temp file, then rename).
2. A song with no picture, or a video: 404, and ffmpeg runs at most once for it (marker file).
3. Many cover requests at once (a user scrolling the queue): at most 2 ffmpeg processes run together (semaphore).
4. Shuffle on: the "Up next" title equals the song that actually plays when the current one ends or Next is pressed.
5. Opening the view while nothing plays, or while a video plays: no record spinning for nothing; the video is shown large and goes back to its place when closed.

---

### Task 1: Cover extraction package

**Files:**
- Create: `internal/cover/cover.go`
- Test: `internal/cover/cover_test.go`

**Interfaces:**
- Produces:
  - `var ErrNoCover = errors.New("no cover art")`
  - `type Extractor struct` with `func New(ffmpeg, dir string, maxJobs int) *Extractor`
  - `func (e *Extractor) Path(ctx context.Context, hash, source string) (string, error)` returns the path of `<dir>/<hash>.jpg`, extracting it on the first call. Returns `ErrNoCover` when the file has no attached picture, or is a video (`catalog.IsVideoFile`). A miss writes `<dir>/<hash>.none` so ffmpeg never runs again for it. `hash` must match `^[0-9a-f]{64}$`, otherwise it returns an error (no path tricks).
  - ffmpeg command: `-v error -i <source> -an -map 0:v:0 -c:v copy -f image2 <tmp>`, with `exec.CommandContext`. Then rename the tmp file to the final name. Most covers are JPEG; a PNG cover gets re-encoded with `-c:v mjpeg` (fallback when the copy fails).
  - A channel semaphore of size `maxJobs` bounds the ffmpeg processes running at once.

- [ ] **Step 1: Write the failing tests**
  - `TestPathExtractsEmbeddedPicture`: skip without ffmpeg. Generate `song.mp3` with an attached 64×64 red picture (`ffmpeg -f lavfi -i sine=d=2 -f lavfi -i color=red:s=64x64:d=1 -frames:v 1 -map 0 -map 1 -c:v mjpeg -disposition:v attached_pic`). `Path` returns `<dir>/<hash>.jpg`, the file starts with `FF D8`, and a second call returns the same path.
  - `TestPathWithoutPictureIsCachedMiss`: skip without ffmpeg. A tone with no picture returns `ErrNoCover` and creates `<hash>.none`. A second call with `ffmpeg` set to a path that doesn't exist still returns `ErrNoCover` (proves no second run).
  - `TestPathRejectsBadHashAndVideos`: `Path(ctx, "../x", ...)` returns an error that is not `ErrNoCover`; a `.mp4` source returns `ErrNoCover` without running ffmpeg.
  - `TestConcurrentCallsGetOneFile`: skip without ffmpeg. 8 goroutines call `Path` at once; all succeed, and the folder has exactly one `.jpg` and no temp files.
- [ ] **Step 2: Run** `go test ./internal/cover/` and expect FAIL (package doesn't exist).
- [ ] **Step 3: Implement** `internal/cover/cover.go` as described in Interfaces.
- [ ] **Step 4: Run** `go test ./internal/cover/ -race -count=1` and expect PASS.

### Task 2: Cover route

**Files:**
- Modify: `internal/store/songs.go` (add `SongSource`)
- Modify: `internal/server/server.go` (`Config.FFmpeg`, `Server.covers`)
- Create: `internal/server/handlers_cover.go`
- Modify: `internal/server/routes.go` (one route)
- Modify: `cmd/musicstream/main.go:130` (pass `FFmpeg: cfg.FFmpegPath`)
- Test: `internal/server/server_test.go`

**Interfaces:**
- Consumes: `cover.New`, `(*Extractor).Path`, `cover.ErrNoCover` (Task 1).
- Produces:
  - `func (s *Store) SongSource(ctx context.Context, songID int64) (path, hash string, err error)`: the same row choice as `SongFile`, plus `songs.content_hash`; returns `ErrNotFound` like `SongFile`.
  - `GET /api/songs/{id}/cover`: logged-in users only (like `/stream`, paused users included, since a picture isn't playback). 200 `image/jpeg` with `Cache-Control: private, max-age=31536000, immutable`; 404 when there is no cover; 404 for an unknown song.
  - Covers live in `filepath.Join(cfg.HLSDir, "covers")` (`Transcoder.Clean` only touches hash-named folders, so this one is safe). `maxJobs` = 2.

- [ ] **Step 1: Write the failing test** `TestCoverRoute`: logged out returns 401 or a redirect to the login page (whatever `/api/me` returns today); unknown song returns 404. Write fake JPEG bytes to `<hlsDir>/covers/<hash>.jpg`; then GET returns 200, `Content-Type: image/jpeg`, a `Cache-Control` containing `immutable`, and the same bytes. Write `<hash2>.none` for a second song; then GET returns 404.
- [ ] **Step 2: Run** `go test ./internal/server/ -run TestCoverRoute` and expect FAIL (404 from the mux).
- [ ] **Step 3: Implement** the store method, the config field, the handler (`http.ServeFile` of the returned path, after the headers are set) and the route.
- [ ] **Step 4: Run** `go test ./... -count=1` and `go vet ./...`; expect all PASS.

### Task 3: Next song worked out once (`peekNext`)

**Files:**
- Modify: `web/static/app.js` section 5b (`playNextTrack`, `playShuffled`, `playAdjacentTrack`)

**Interfaces:**
- Produces:
  - `peekNext() -> { id, title } | null`, with no side effects except choosing and keeping `state.shuffleNext` (an id) when shuffle is on and nothing is kept yet. Order: queue first, then shuffle pick, then list order (with wrap-around for repeat all). Repeat one is left out on purpose: Next always moves on, and the view shows "Repeat: this song" instead.
  - `forgetNext()`: clears `state.shuffleNext` and calls `renderUpNext()`. Called whenever the result could change: the queue changes, shuffle or repeat changes, the search, filter or sort changes, the playlist view changes, and a new song starts.
  - `playNextTrack()` keeps its current behaviour, but takes the song from `peekNext()`, so the shown and the played song always agree.
- [ ] **Step 1:** Refactor, keeping the existing behaviour (queue → shuffle round with `shuffleSeen` and `shuffleHistory` → list → wrap with repeat all → replay the only song).
- [ ] **Step 2: Verify in the browser** (headless Chrome against the scratchpad smoke copy, never the real `plays.db`): with shuffle on, read `peekNext().id`, press N, and check that `state.currentId` equals it (repeat 10 times). With shuffle off, the next song is the next row. With a queued song, the queued song comes next.

### Task 4: The Now playing view

**Files:**
- Modify: `web/templates/index.html` (the button in the player bar, the `<section id="nowPlaying">`, a row in the shortcuts dialog: `F`, "Now playing screen")
- Modify: `web/static/app.css` (new section "Now playing")
- Modify: `web/static/app.js` (new section "5d. NOW PLAYING")

**Interfaces:**
- Consumes: `peekNext()`, `forgetNext()` (Task 3); `GET /api/songs/{id}/cover` (Task 2); `waves.analyser`, `waves.bins`, `waves.context` (existing).
- Produces: `openNowPlaying()`, `closeNowPlaying()`, `renderNowPlaying()`, `renderUpNext()`; the `f` shortcut toggles the view; Esc closes it.
- Behaviour:
  - The view is `role="dialog" aria-modal="true" aria-label="Now playing"`. Opening moves focus to the close button; closing gives focus back to the opener. The global keydown handler keeps working while it is open (it is a section, not a `<dialog>`, so the existing `dialog[open]` check does not block it).
  - Record: a CSS `@keyframes spin` (one turn every 4 s, like 15 rpm, which looks calm); `.is-paused` sets `animation-play-state: paused`. No spinning with reduced motion. The label is an `<img>` (cover URL) with `onerror` falling back to the first-letter label; the image is reset for each new song.
  - Video: while a video plays, move `dom.video` into the view's stage and back on close or when the song changes (keep the element; don't clone it).
  - Up next: "Up next: <title>" as a button that plays it; "Nothing up next" when `peekNext()` is null.
  - Controls: buttons that call the existing `togglePlayback`, `playPreviousTrack`, `playNextTrack`, `setShuffle`, `cycleRepeat`; a seek bar kept in sync from the same `timeupdate` that runs `paintTime()`.
- [ ] **Step 1:** Markup and CSS (dark theme, matching the existing variables; on phones it fills the screen and the record is `min(70vw, 340px)`).
- [ ] **Step 2:** JS open / close / render, keeping it in sync on `play`, `pause`, `timeupdate` and song change.
- [ ] **Step 3: Verify in headless Chrome:** take screenshots of the open view with a song, while paused, with a video, and on a phone-sized window. The F key toggles the view, Esc closes it, and playing a song does not open it.

### Task 5: Ring visualizer

**Files:**
- Modify: `web/static/app.js` section 5c (waves)
- Modify: `web/templates/index.html` (a `<canvas id="ringVisualizer">` inside the record stage)

**Interfaces:**
- Consumes: `waves` state and `drawWaves` loop (existing).
- Produces: `drawRing(canvas, now)`; `bandBins(fromHz, toHz) -> [from, to]` using `waves.context.sampleRate` and `analyser.fftSize`, and `BANDS` rewritten in Hz through it (this fixes the 44.1 kHz assumption).
- Behaviour: 56 bars per side, bins spread on a log scale from 60 Hz to 12 kHz, mirrored left and right, bass at the bottom. Each bar is eased like the waves (`level += (target - level) * 0.25`). While the view is open and showing the record, the loop draws the ring and skips the player-bar waves. With the switch off or reduced motion, the canvas is hidden.
- [ ] **Step 1:** Implement.
- [ ] **Step 2: Verify:** a screenshot while the test tone plays shows bars; paused, the bars settle to zero and the loop stops (`waves.frame === 0` after about 2 s).

### Task 6: Learnings doc and final check

**Files:**
- Create: `learnings/NN-now-playing-screen.md` (next number in the folder): what, why, trade-offs (overlay vs. page, cached extraction and the semaphore, temp file then rename, peekNext as one source of truth, log frequency scale, sample-rate fix), interview Q&A.
- Modify: `FUTURE_IDEAS.md` (mark the circle visualizer and the sample-rate item done; remove them from "what's left").
- [ ] **Step 1:** Write both.
- [ ] **Step 2:** `go test ./... -race -count=1`, `go vet ./...`, `gofmt -l .` (expect no output), `node --check web/static/app.js`.
