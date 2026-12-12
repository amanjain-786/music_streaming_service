# Phase 1: Restructuring the project

**Goal:** make the code easier to change, test and explain, without changing what the app does for the user.

Before this phase, the whole backend was one 990-line `main.go` plus `playlist.go`, and the whole frontend was one 2400-line `index.html`. Everything shared package-level variables (`db`, `mediaRoots`, `sessions`, ...). It worked, but every later feature (song IDs, HLS, a saved queue) would have made that file bigger and harder to reason about.

---

## 1. The new layout

```
cmd/musicstream/main.go     the program: reads flags, opens things, picks a command
internal/config/            config.json -> Config struct
internal/catalog/           scanning folders -> songs + media_locations
internal/store/             SQLite: open, migrate, every SQL query
internal/auth/              credentials, sessions, rate limiter, middleware
internal/server/            HTTP: routes, handlers, rendering
web/                        templates + static files, embedded into the binary
```

**Why `cmd/` and `internal/`?** These are Go conventions:
- `cmd/<name>/` holds one `main` package per executable. If a second tool is ever added (say `cmd/transcoder`), it gets its own folder and shares everything else.
- Go's compiler refuses to let code outside this module import anything under `internal/`. It marks these packages as private implementation, not a public library.

**How the packages are split up.** Each package has one job, and dependencies point in one direction:

```
cmd/musicstream ──> server ──> auth
                      │  └───> store ──> catalog
                      └──────> web (embedded files)
```

`store` knows nothing about HTTP, and `auth` knows nothing about SQL. That is why each can be tested on its own. The `store` tests never start a web server, and the `auth` tests never open a database.

*Interview phrasing:* "I separated the transport layer (HTTP handlers) from the persistence layer (a store package that owns all SQL). Handlers parse input, call the store and format output, so the business rules can be tested without HTTP."

---

## 2. A `Server` struct instead of global variables

Before:
```go
var db *sql.DB
var mediaRoots []string
func playedHandler(w http.ResponseWriter, r *http.Request) { db.Query(...) }
```
After:
```go
type Server struct { store *store.Store; sessions *auth.Sessions; mediaRoots []string; ... }
func (s *Server) handlePlayed(w http.ResponseWriter, r *http.Request) { s.store.RecordPlay(...) }
```

**Why:**
- **Testability.** With globals, two tests that each set `db` would overwrite each other's value. Now `newTestServer(t)` in `server_test.go` builds a completely separate server per test, with its own temporary database, media folder and users file.
- **Explicit dependencies.** Reading `New(...)` tells you everything the server needs. With globals, you had to read every function to find out.
- This pattern is called **dependency injection**: the caller creates the dependencies and passes them in, and the server doesn't reach out and grab them. No framework is needed; it's just a struct.

---

## 3. Embedding the frontend (`//go:embed`)

```go
//go:embed templates static
var FS embed.FS
```

Before, the server called `template.ParseFiles("index.html")` **on every page request**, using a path relative to the folder you launched it from. Starting it from another folder broke the page, and every request re-read and re-parsed a 2400-line file.

Now:
- The files are compiled **into the executable**. One `.exe` is the whole app, and you can copy it anywhere.
- Templates are parsed **once** at startup in `server.New`. A template error now shows up at startup, not on the first visitor's request.
- `render()` executes the template into a buffer first and only then writes it out. If something fails halfway, the user gets a clean 500 instead of half a page.

**Trade-off:** after editing HTML, CSS or JS you have to rebuild (`go run` does this automatically). For a project this size that doesn't matter.

The inline `<style>` and `<script>` moved to `web/static/app.css` and `app.js`. They are now served by `GET /static/...`. They're public, since there's nothing secret in them, and the browser can cache them separately from the HTML. Phase 3 needs this to load `hls.js`.

---

## 4. Method-aware routing (Go 1.22+)

```go
mux.HandleFunc("POST /played", s.handlePlayed)
mux.HandleFunc("GET /{$}", s.handleIndex)
```

The method is now part of the route. The standard library answers a wrong method with **405 Method Not Allowed** (and an `Allow` header) by itself. That removed about ten copies of `if r.Method != http.MethodPost { ... }`. `{$}` means "exactly `/`". Without it, `/` would match every path.

Phase 2 uses the other half of this feature, path wildcards like `/api/songs/{id}`.

---

## 5. Server timeouts and graceful shutdown

`http.ListenAndServe(addr, handler)` uses a server with **no timeouts**. A client can open a connection and send its request headers one byte every few seconds, and the server waits forever. A few hundred such clients use up the server's connections. This is the **Slowloris** attack.

```go
srv := &http.Server{
    ReadHeaderTimeout: 10 * time.Second, // headers must arrive within 10s
    ReadTimeout:       30 * time.Second,
    IdleTimeout:       2 * time.Minute,  // close unused keep-alive connections
    // no WriteTimeout: sending a long video can legitimately take a long time
}
```

**Graceful shutdown:** `main` creates a context that is cancelled on Ctrl+C (`signal.NotifyContext`). When that happens, `srv.Shutdown` stops accepting new connections and waits up to 5 seconds for current requests to finish. The deferred `st.Close()` then closes the database cleanly. Before, Ctrl+C killed the process mid-write.

---

## 6. Versioned schema migrations

Before, `openDB` ran `CREATE TABLE IF NOT EXISTS ...` on every start. That creates **missing tables**, but it can never **change** an existing one, such as adding a column. Every upcoming phase needs that: a sessions table, song keys, a queue table.

Now:
- SQLite stores one integer in the file header: `PRAGMA user_version`.
- `internal/store/migrate.go` holds an ordered list of migration functions.
- On startup: read the version, run each migration that hasn't run yet **in its own transaction**, and bump the version in that same transaction. A step either fully happens or doesn't happen at all.
- A database at a *higher* version than the program knows is **refused**. An old binary must not misread a newer schema.

**A real-world lesson from this phase.** Your existing `plays.db` was already at `user_version = 2`. An earlier experimental playlist build had set it and also left empty `playlist_items` and `playlist_id` structures behind. A naive "start at 0" system would have refused to open your database or skipped tables. The fix is a **baseline migration**: any database at version 0–2 is treated as "from before versioning" and brought to version 3 by a step that only creates *missing* tables. From now on, new changes are appended after version 3. This is how real teams adopt migrations on a database that already exists. Migration tools usually call it "baselining".

The empty leftovers (`playlist_items`, `user_playback_state.playlist_id`) are still in your database. Nothing uses them; we can drop them in a later migration.

---

## 7. Smaller things

| Change | Why |
|---|---|
| `log/slog` instead of `fmt.Printf` | Structured logs (`level=ERROR msg=... err=...`) are easy to filter and parse. |
| `serverError()` sends a generic message, logs the real one | Before, responses could include SQL errors (`"Error reading media catalog: <details>"`). Internal details help attackers and confuse users. |
| One media-type table (`catalog/media.go`) | The extension list existed three times. Now the scanner, the stream handler and the MIME type all read one map. `.3gp` now gets a proper `video/3gpp` type. |
| `requireUser()` helper | Replaces five copies of "get the username from the context". |
| Playlist add runs in one transaction | The ownership check and the insert now happen atomically. Delete relies on `ON DELETE CASCADE` instead of deleting the child rows by hand. |
| Expired sessions are cleaned up on login | Before, sessions that were never used again stayed in memory forever. |
| `go mod tidy` | `modernc.org/sqlite` is a direct dependency and is now marked as one. |

### A bug the new tests found
`UserPlayCounts` scanned `last_played_at` as a string and parsed it with the layout `"2006-01-02 15:04:05"`. The SQLite driver actually returns `DATETIME` columns as `time.Time`, so the string looked like `2026-12-12T08:15:00Z`, the parse failed **silently**, and `LastPlayed` was always zero. As a result, "Most played" never broke ties by most-recent play, even though the code said it did. The fix is to scan into `sql.NullTime`. A test written while moving the code caught it, which is a good example of why tests pay off during a refactor.

---

## 8. Tests added

| Package | What's tested |
|---|---|
| `auth` | `SafeNextPath` (open-redirect cases), the rate limiter blocks and then refills, sessions expire, middleware (redirect, 401, public path, logged-in user in context), credentials file parsing |
| `store` | migrations set the version and are idempotent, a legacy v2 database upgrades, a newer schema is refused, reset keeps the catalog, play counts per user and global, **playlist isolation between users**, order, no duplicates, cascade delete |
| `server` | full login flow and cookie flags, index lists songs, streaming, **path traversal returns 404**, login rate limit returns 429 with `Retry-After`, public vs protected routes, 405 on a wrong method |
| `cmd/musicstream` | the `scan` command uses the config's paths; unknown commands and a reset without `--yes` are refused |

Run them with `go test ./...`.

---

## Interview questions

**Q: Why did you restructure the project?**
A: The app had grown into one large file with global state. Before adding security-sensitive features like signed streaming URLs, I wanted clear boundaries: HTTP handling, database access and authentication in separate packages with one-way dependencies. That made each part testable on its own. The refactor deliberately changed no behaviour, and tests plus a smoke test against the real library confirmed it.

**Q: How do you handle database schema changes?**
A: With versioned migrations tracked in SQLite's `user_version` header. Each migration runs once, inside a transaction together with the version bump, so a crash can't leave a half-migrated schema. The app refuses a database from a newer version. Because my existing database already had a version number from an earlier experiment, I added a baseline migration that adopts any older database without touching its data.

**Q: What is graceful shutdown and why does it matter?**
A: On SIGINT or SIGTERM the server stops accepting new connections but lets requests in flight finish, with a deadline, before closing the database. Without it, a deploy or a Ctrl+C can cut off a response halfway or interrupt a write.

**Q: Why no `WriteTimeout` on the server?**
A: `WriteTimeout` limits the time to write the *entire* response. Streaming a long video can legitimately take longer than any fixed value, so it would cut off playback. I bounded the attack surface with `ReadHeaderTimeout` and `IdleTimeout` instead. Per-handler deadlines (`http.ResponseController`) are the precise tool when an endpoint needs one.

**Q: Why embed static files instead of serving them from disk?**
A: A single self-contained binary is simpler to deploy and can't break because of the working directory. Templates parse once at startup, so errors surface at boot instead of on a user's request. The cost is a rebuild after frontend edits.
