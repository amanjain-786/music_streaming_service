# Phase 4: The queue lives on the server (and can become a playlist)

**Goal:** your "up next" list survives a reload, a closed tab and a restart, and follows you to your phone. You can also turn what's playing plus the queue into a named playlist in one click.

| Before | After |
|---|---|
| The queue was a JavaScript array; reload = gone | Saved in SQLite per user, loaded when the page opens |
| Phone and laptop had separate queues | One queue per account; a tab picks up changes when you switch back to it |
| Making a playlist from a queue meant adding songs one by one | **Save** → name it → done, in one request |

---

## 1. Where the state lives: client vs server

Every app decides where each piece of state belongs:

| State | Lives | Why |
|---|---|---|
| Volume, video width, list/grid view | browser (`localStorage`) | belongs to *this device* |
| Which song is playing, where | server (`user_playback_state`) since Phase 2 | you want to resume it anywhere |
| **Queue** | **server (`user_queue`)** from now on | you build it on one device and expect to find it on another |
| Playlists | server | same |

The rule of thumb: if the user would be surprised to lose it on another device, it belongs on the server.

---

## 2. The table

```sql
CREATE TABLE user_queue (
	user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	position INTEGER NOT NULL,          -- 0 = plays next
	song_id  INTEGER NOT NULL REFERENCES songs(id),
	PRIMARY KEY (user_id, position)
);
```

- **The `(user_id, position)` primary key** says one user can't have two songs in the same slot. The order is just `ORDER BY position`. The same song *could* appear twice (different positions), which is how a queue behaves; the page currently stops you adding a song that's already queued.
- **Keyed by `user_id`, not username.** The older tables (playlists, plays) use the username for historical reasons; Phase 3a had to delete those by hand when removing a user. Here `ON DELETE CASCADE` does it: delete the user row and their queue rows go with it, guaranteed by the database. A test checks this.
- **Migration 6**, appended like every schema change since Phase 1.

---

## 3. The API: replace the whole list

```
GET /api/queue    -> [{"id": 4, "title": "…", "kind": "audio"}, …]
PUT /api/queue    {"song_ids": [4, 9, 2]}   -> 204 No Content
```

**Why one PUT with the whole list, rather than `POST /queue/items` + `DELETE /queue/items/3` + `PATCH` to reorder?**

| | Whole-list PUT | Fine-grained operations |
|---|---|---|
| Endpoints | 1 | 3–4 (add, remove, move, clear) |
| Idempotent? | **Yes.** Sending it twice gives the same result | `POST add` twice adds twice |
| A lost or retried request | harmless: the next save carries the full truth | the queue drifts out of sync |
| Requests arriving out of order | the last one wins, and it's complete | "remove #3" may hit the wrong song after a reorder |
| Bytes | the whole list (~5 bytes per song; 1000 songs ≈ 5 KB) | tiny |

A queue is small, and "the page shows X, so the server should have X" is the simplest model to get right. **Idempotency** (the same request any number of times gives the same result) is why `PUT` fits: it means *"replace with this"*. We used it for the resume point in Phase 2 for the same reason.

**Atomic on the server.** `ReplaceQueue` deletes the old rows and inserts the new ones **in one transaction**, so another request never sees half of each. If any song ID is unknown, the whole transaction rolls back and the old queue stays (`ErrUnknownSong` → 400). Unknown IDs are detected with `INSERT … SELECT … FROM songs WHERE id = ?`: it inserts nothing when the song doesn't exist, and we check the affected-row count instead of relying on a foreign-key error.

**Limits:** at most 1000 songs, and a 64 KB request body. The usual JSON limit is 4 KB, which is too small for a list, so `readJSONLimit` lets these two endpoints raise it. Every ID is checked to be positive.

**Songs that disappear:** if a queued song's file is deleted and `scan` marks it unavailable, `GET /api/queue` simply leaves it out. Same as playlists.

**Paused users** can still read and save their queue (`requireUser`, not `requireActive`). It's their own list and doesn't play anything; playing is what's blocked.

---

## 4. Saving from the page: debouncing

Adding five songs quickly shouldn't mean five requests. **Debouncing** means waiting until things settle, then acting once:

```js
const QUEUE_SAVE_DELAY_MS = 800;

function queueChanged() {
  state.queueVersion++;
  renderQueue();                                   // the screen updates instantly
  clearTimeout(state.queueSaveTimer);              // cancel the save planned a moment ago
  state.queueSaveTimer = setTimeout(saveQueueNow, QUEUE_SAVE_DELAY_MS);
}
```
```
add  add  add  remove            (quiet 800 ms)
 │    │    │     │                     │
 └────┴────┴─────┴── timer restarted ──┴──► ONE PUT with the final list
```
Every place that changes the queue calls `queueChanged()`: adding a song, playing from the queue, removing, clearing, playing a playlist, a song ending and the next one starting.

**Debounce vs throttle** (a classic interview question):
- **Debounce:** run once after activity *stops* (search-as-you-type, our saves).
- **Throttle:** run at most once per interval *during* activity (scroll handlers, our "save position every 5 s while playing").

### Not losing the last change
If you change the queue and close the tab within 800 ms, the timer never fires. So when the page is hidden or closed (`visibilitychange` → hidden, `pagehide`), a pending save is sent **immediately** with `fetch(..., { keepalive: true })`. `keepalive` lets the request finish even after the page is gone. It's the same trick the resume point uses.

---

## 5. Loading, and two devices at once

The page loads the queue:
1. **when it opens**, and
2. **whenever the tab becomes visible again.** You might have changed the queue on your phone while the laptop tab was in the background.

### The race this creates
```
t=0   page starts GET /api/queue ……………………… (slow network)
t=1   you add a song → queue = [A]   (save planned)
t=2   GET returns the server's old queue [] → overwrite?  ✗ your song vanishes
```
To prevent it, every local change bumps `state.queueVersion`. `loadQueue()` remembers the version when it starts and **discards the response if the version changed** while it was waiting. It also doesn't load at all while a save is pending or in flight, because local data is newer then.

```js
async function loadQueue() {
  if (state.queueSaveTimer || state.queueSaving) return; // ours is newer
  const version = state.queueVersion;
  const songs = await api("GET", "/api/queue");
  if (version !== state.queueVersion) return;            // changed here meanwhile
  state.queue = songs.filter(...).map(...);
  renderQueue();
}
```
This is a tiny version of **optimistic concurrency**: act on the data you have, then check whether it changed underneath you.

### Conflict policy: last write wins
If you edit the queue on the laptop *and* the phone at the same moment, whichever saves last wins. That's fine for a personal queue. Systems that must merge simultaneous edits (Google Docs, Figma) use much heavier techniques: operational transforms or CRDTs, and live connections (WebSockets) to push changes instantly. Knowing *when that's overkill* is part of the design. Here we chose "sync when you come back to the tab", which costs one small GET.

---

## 6. Save queue as playlist

The **Save** button in the queue panel opens a small form with a name pre-filled (`Queue 12 Dec`). It saves **the song playing now, then everything up next**, because that's what "my queue" means when you look at the panel.

The server side extends an existing endpoint instead of adding a new one:
```
POST /api/playlists   {"name": "Sunday queue", "song_ids": [9, 4, 2]}   -> 201 + the playlist with its songs
POST /api/playlists   {"name": "Empty"}                                 -> still works: an empty playlist
```
- **One request, one transaction:** create the playlist and insert its songs together. If any song is unknown, **no playlist is created**. The alternative, creating and then adding songs one by one from the browser, could leave a half-filled playlist if request 7 of 20 failed.
- **Duplicates:** a playlist holds each song once, so the first occurrence keeps its place.
- **Paused users** get 403, like every other playlist change.

The response contains the new playlist with titles, so the page can add it to the menu without reloading the list, and show "Saved "Sunday queue" with 12 song(s)."

---

## 7. Tests
- **Store:**
  - the queue is replaced, not appended, and its order is kept;
  - an unknown song leaves the old queue untouched (the rollback);
  - a removed user's queue rows are deleted by the cascade;
  - creating a playlist with songs keeps the order and drops repeats, and makes nothing at all if any song is unknown.
- **HTTP:**
  - the queue is shared between two logins of the same user and separate between users;
  - songs whose file disappeared are left out;
  - 401 when logged out;
  - 400 for an unknown song, a negative ID, 1001 songs or a misspelled field, and none of those change the saved queue;
  - "save as playlist" end to end, including the old name-only form.

---

## Interview questions

**Q: Why did you save the queue with one PUT of the whole list?**
A: The queue is small, and replacing it wholesale makes the operation idempotent: retries, duplicates and lost requests are harmless, because the latest request always carries the complete state. Fine-grained add/remove/move endpoints need ordering guarantees and drift when a request is lost. On the server it's a delete-and-insert in one transaction, so readers never see a partial queue.

**Q: How do you avoid a request per click?**
A: Debouncing: each change restarts an 800 ms timer and only the last one sends. When the page is hidden or closed, the pending save is sent immediately with `fetch` `keepalive`, so it completes even as the page unloads.

**Q: Debounce vs throttle?**
A: Debounce fires once after activity stops; throttle fires at most once per interval during activity. I debounce queue saves and throttle playback-position saves (every 5 s while playing).

**Q: How do two devices stay in sync?**
A: The queue is reloaded when a tab becomes visible. A version counter discards a load that raced with a local edit, and loads are skipped while a save is pending. Conflicts resolve as last write wins, which suits a personal queue; real-time collaborative editing would need push updates and CRDTs or operational transforms.

**Q: Why `ON DELETE CASCADE`?**
A: The database guarantees the user's queue is deleted with the user, rather than relying on application code to remember. Older tables keyed by username had to be cleaned up manually.

**Q: How does "save queue as playlist" avoid half-created playlists?**
A: The client sends the name and all song IDs in one request. The server creates the playlist and inserts the songs in one transaction, and rolls the whole thing back if any song ID is unknown.
