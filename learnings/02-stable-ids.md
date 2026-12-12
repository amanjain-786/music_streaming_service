# Phase 2: Song IDs everywhere (and a 404 page)

**Goal:** the browser identifies a song only by its catalog ID (`42`), never by a file path. The server turns an ID into a file using its own database.

---

## 1. The problem with paths as identity

Before this phase, every request named a song by a path relative to a media folder:

```
GET  /stream?file=gaane_novideo/sent_to_phone/levitating.mp3
POST /played      file=gaane_novideo/sent_to_phone/levitating.mp3
POST /progress    file=...&position=12.5
```

That caused four problems.

**1. Every request was a path-traversal risk.** The client controls the string, so the server must prove it stays inside a media folder. `../../users.txt`, `C:\Windows\...`, `%2e%2e%2f`, NUL bytes, mixed `\` and `/`, and case tricks on Windows all have to be blocked. `safeMediaPath` + `resolveMediaFile` were about 100 lines of careful string handling, and **one** mistake there would let a logged-in user download any file on the machine. Path traversal is a classic vulnerability (OWASP, CWE-22).

**2. Paths aren't stable.** A path depends on things that change:
- **Renaming or moving a file:** every playlist entry, bookmark and resume point that used the path breaks.
- **Changing the media roots:** with two roots, paths were prefixed with a *label* made from the folder name, with a hash added if two roots shared a name. Adding a third root could change the labels of the existing ones.
- **The same song in two places** (your scan reports such duplicates) had two different "identities".

**3. Paths leak information.** The page showed your folder layout and file names to anyone logged in, and the network tab showed them in every request.

**4. Duplicated work.** Every request ran `safeMediaPath`, an `os.Stat`, *and* a `file_path → song_id` database query. That lookup existed in three copies.

## 2. The fix: identity comes from the catalog

The catalog (added before this series of phases) already gave every song a stable **surrogate key**, `songs.id`, which is unrelated to where the file lives:

```
songs            id=42  content_hash=3dee29...  title="levitating"
media_locations  song_id=42  file_path="D:\gaane\levitating.mp3"  is_available=1
```

Now the client only ever says "42":

```
GET  /api/songs/42/stream
POST /api/plays      {"song_id": 42}
PUT  /api/playback   {"song_id": 42, "position": 12.5}
```

and the server does a single lookup (`store.SongFile`):

```sql
SELECT file_path FROM media_locations
WHERE song_id = ? AND is_available = 1
ORDER BY id LIMIT 1
```

**What that buys:**
- **Path traversal is gone by design.** The path comes from *our* database, written by *our* scanner. There's no client string to sanitize. `internal/server/paths.go` was deleted entirely. "Don't validate untrusted input when you can avoid accepting it at all" is a good line for an interview.
- **Stable references.** Rename or move a file, run `scan`, and the content hash still matches the same `songs.id`. Playlists, plays and resume points keep working.
- **Nothing leaks.** The page has `data-song-id="42" data-kind="audio"`. The folder name is still shown under each title as a label, but no absolute paths or file names are sent, and the server never reads a path back from the client.
- **Less code.** About 100 lines of path handling and two duplicate lookups are gone, replaced by one 10-line query.

### Isn't a guessable number a security risk? (IDOR)

**IDOR** (Insecure Direct Object Reference) is when changing an ID in a URL gives you something that isn't yours: `/api/invoices/1001` → `/api/invoices/1002` shows someone else's invoice.

Sequential IDs are fine **as long as every request checks authorization**. In this app:
- **Songs** are a shared library. Every logged-in user may play every song, so guessing song 43 gives you nothing you couldn't click on anyway.
- **Playlists** are private. Every playlist query includes `AND ownername = ?`, using the username from the *session* and never from the request. If Bob asks for Alice's playlist 7, the query finds nothing and he gets **404, not 403**. A 403 would confirm that playlist 7 exists; a 404 means IDs can't be probed. The tests cover exactly this (`TestPlaylistsAPI`, `TestPlaylistsAreIsolatedPerUser`).

Random IDs (UUIDs) only hide the problem; they don't fix it. The authorization check is the real control.

---

## 3. REST-style API design

The routes now follow REST conventions: **the URL names a resource, the HTTP method says what to do with it.**

| Before | After | Why |
|---|---|---|
| `GET /stream?file=…` | `GET /api/songs/{id}/stream` | the stream belongs to a song |
| `POST /played` | `POST /api/plays` | creates a new play event |
| `POST /progress` | `PUT /api/playback` | *replaces* the user's single resume point |
| `GET /playlists` | `GET /api/playlists` | |
| `POST /playlists/create` | `POST /api/playlists` | POST to a collection = create, returns **201** |
| `POST /playlists/delete` | `DELETE /api/playlists/{id}` | |
| `POST /playlists/add` | `POST /api/playlists/{id}/songs` | add to the playlist's song collection |
| `POST /playlists/remove` | `DELETE /api/playlists/{id}/songs/{songId}` | |

**POST vs PUT, and idempotency.** An operation is *idempotent* if doing it twice has the same effect as doing it once.
- `PUT /api/playback {song 42, position 81}` is idempotent: the resume point is 81 no matter how many times it's sent. That matters because the browser saves progress every 5 seconds and again when the tab closes, so duplicates are normal.
- `POST /api/plays` is **not** idempotent: each call adds a play. So the client guards it with `countArmed` so it's sent once per listen.

**The `/api/` prefix** separates machine endpoints from pages. It's what lets the 404 handler (section 5) send JSON-style plain errors to scripts and a friendly page to humans.

**Path wildcards (Go 1.22).** `"DELETE /api/playlists/{id}/songs/{songId}"` registers the pattern, and `r.PathValue("id")` reads it. `pathID()` turns that into a positive integer, or answers **400** if it isn't one.

## 4. JSON bodies, and why the Content-Type check is a security feature

The handlers now accept JSON (`readJSON` in `respond.go`) instead of form encoding:

```go
if mediaType != "application/json" { 415 Unsupported Media Type }
decoder.DisallowUnknownFields()   // {"song": 42} is an error, not silently ignored
http.MaxBytesReader(w, r.Body, 4096)
```

**Why insist on `application/json`?** Defense in depth against **CSRF** (cross-site request forgery). An attacker's page can make your browser submit an HTML `<form>` to this server, with your cookie, but a form can only send `application/x-www-form-urlencoded`, `multipart/form-data` or `text/plain`. Sending `application/json` cross-site requires `fetch()`, and the browser first asks the server for permission (a **CORS preflight**), which this server never grants. So even if the `SameSite=Strict` cookie protection failed (old browsers, a subdomain), these endpoints still couldn't be forged. `TestPlaysAndPlaybackTakeJSONSongIDs` checks that a form post gets 415.

## 5. The 404 page

Unknown pages now get a themed page (`web/templates/404.html`): a skipping vinyl record as the "0", a flatlined equalizer, and a random excuse ("This page left the band to pursue a solo career").

The interesting part is **when** it's shown (`internal/server/notfound.go`):
- **No route matched and it's not `/api/`:** the 404 page.
- **The route exists but with a different method** (`GET /api/plays`): still a **405** from the mux. A naive catch-all `"/"` route would swallow these and turn them into 404s.
- **`/api/...`:** a plain-text 404, because a script wants a status code, not HTML.
- **Not logged in:** redirect to login. An anonymous visitor can't tell which pages exist.

How: `mux.Handler(r)` tells us which pattern would serve the request (`""` if none). For those requests, the mux's reply goes through a small `ResponseWriter` wrapper. If the status is 404, the wrapper swallows the default text, and we render our page instead. Wrapping `http.ResponseWriter` like this is a common Go technique; logging and metrics middleware use it to capture status codes.

**Security detail:** the page echoes the requested path ("Nobody has recorded `/foo` yet"). Echoing user input into HTML is a classic **reflected XSS** bug. `html/template` escapes it automatically based on context, and `TestNotFoundPage` requests `/<script>alert(1)</script>` to prove it.

## 6. Frontend changes (`app.js`)

- `state.currentFile` → `state.currentId`; `findByFile` → `findById` (`[data-song-id="42"]`).
- A `library` map (`id → {title, kind}`) is built once from the page rows. Code that only has an ID (queue, URL, playlist) uses it to look up the title and whether to use `<video>` or `<audio>`. Before, this was guessed from the file extension with a regex.
- One `sendJSON(method, url, body, {keepalive})` helper for every API call. `keepalive: true` lets the final progress save finish while the tab is closing.
- Each media element remembers which song it holds (`media.dataset.songId`), so a late "playing" event from a previous song can't count a play for the wrong one. Before, this was done by parsing `?file=` back out of the `src` URL.

**Two bugs fixed:**
1. **A `?song=` link lost to the resume point.** If you opened a link to a specific song but had a saved position, the page resumed the old song instead. Now a link to a *different* song wins. Unknown IDs in the URL are ignored instead of trying to play nothing.

   *A regression caught in manual testing:* the first version of this fix let **any** `?song=` beat the resume point. But playing a song always writes `?song=<id>` into the URL, so a plain **reload** looked like "a link to this song" and restarted it from 0. The rule is now: if the URL's song **equals** the saved resume song, it's a reload, so resume at the saved position. A bug fix changed how existing state was read, and no unit test caught it because the logic lives in browser startup code. That's a good argument for an end-to-end browser test (Playwright) later.
2. **Replaying the same song from the queue didn't count.** `playFromQueue` restarted the current song without re-arming `countArmed`, so the second listen was never recorded.

---

## 7. Trade-offs and what's next

- **Song IDs change if you delete the database.** They're stable across rescans, but not across a full reset, which renumbers them. That's acceptable for a personal app. A system with exported links would keep IDs forever, or use the content hash.
- **One file per song.** If a song exists in two places, the oldest catalog location is served. If that file disappears between scans, the stream returns 404 (and logs "run scan"); it doesn't try the other copy.
- **The library is still rendered as one big HTML page** (630 KB for 423 songs). A JSON API with pagination comes later.
- **Streaming still sends the whole original file.** Anyone logged in can save it from the network tab. Phase 3 replaces this with encrypted HLS segments, and the ID-based route makes that easier: `/api/songs/{id}/...` is a natural home for `master.m3u8`, segments and keys.

---

## Interview questions

**Q: Why use IDs instead of file paths in your API?**
A: Paths were an attack surface (path traversal), unstable (renames broke playlists), and leaked my folder layout. Switching to catalog IDs meant the client can't name a file at all; the server resolves IDs through its own database. I deleted about 100 lines of path sanitizing because the vulnerability class no longer applied.

**Q: Aren't sequential IDs insecure?**
A: Only if authorization is missing, which is IDOR. Songs are shared, so knowing an ID grants nothing. Playlists are filtered by the session's user in every query, and someone else's playlist returns 404, not 403, so you can't even tell it exists. Unguessable IDs would be obscurity, not access control.

**Q: Explain PUT vs POST in your API.**
A: PUT replaces a resource and is idempotent. Saving the resume position is a PUT because the client sends it repeatedly and duplicates must be harmless. Recording a play is a POST because each call creates an event; the client makes sure it sends it once.

**Q: How does requiring `Content-Type: application/json` help security?**
A: Cross-site HTML forms can't send JSON. A cross-site `fetch` with a JSON content type triggers a CORS preflight that my server doesn't approve. So it's a second CSRF defence alongside SameSite cookies.

**Q: How did you implement a custom 404 without breaking 405 responses?**
A: I asked the router whether any pattern matched. Only for requests with no match did I capture the router's response through a `ResponseWriter` wrapper and replace a 404 with the custom page. Wrong-method requests keep their 405, and API paths keep plain-text errors.
