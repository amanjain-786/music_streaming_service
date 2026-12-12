# Phase 6: Player UX

**Goal:** make the player pleasant to use every day: messages that don't block, shuffle and repeat, keyboard control, honest play counts, recents at the top, and a playlist that maintains itself.

| Before | After |
|---|---|
| `alert()` and `confirm()` boxes freeze the page | **Toasts**: short messages at the top that go away by themselves, with **Undo** where it helps |
| A broken song stops the music | It's **skipped** with a message; after 3 failures in a row playback stops |
| Next/previous only walk the list | **Shuffle** and **repeat** (off → all → one) |
| Mouse only | **Keyboard shortcuts**; press `?` for the list |
| A play counted the moment a song started | It counts after **15 s of real listening** (or the whole song if it's shorter) |
| "Most played" strip at the top | **Recently played** (last 10) at the top; **Most played** is an automatic playlist in the menu |
| Library in one fixed order | **Sort** by newest first, Name A–Z or Name Z–A |
| Each song showed its folder | Only the date added and play count; folders never reach the page |
| A plain player bar | **Waves** that move with the music (audio visualizer) |

Everything in this phase is in the browser (`web/static/app.js`), except one server change: the page now carries "recently played" and a last-played time for each song.

---

## 1. Toasts instead of alert()

`alert()` and `confirm()` are **modal and blocking**. JavaScript stops until you click, the page can't be used, and the boxes look like the browser's rather than the app's. A **toast** is a small message that:
- appears at the top, doesn't block anything, and disappears after about 4 s (6 s if it has a button);
- can carry **one action**, such as "Undo";
- lives in an **`aria-live` region**, so screen readers announce it without moving focus;
- has at most 3 on screen; older ones drop off.

```js
showToast(`Deleted "${name}".`, { action: { label: "Undo", run: () => restorePlaylist(playlist) } });
showToast("Could not add the song to that playlist.", { error: true });
```

### Undo instead of "Are you sure?"
Deleting a playlist used to ask `confirm()`. Now it **deletes at once and offers Undo**. People confirm dialogs on autopilot, so a confirmation protects less than it seems; an undo after the fact catches real mistakes and costs nothing when there are none. Gmail's "Undo send" is the famous example.

How Undo works here: the toast keeps a copy of the playlist (name and song IDs), and Undo calls the existing `POST /api/playlists {name, song_ids}`. The restored playlist gets a **new id** and moves to the end of the list. The alternative, a "soft delete" (a `deleted_at` column, with the row really removed later), keeps the id but needs a migration and a cleanup job. That's worth it when other things point at the id, like shared links, which we don't have.

### Skipping broken songs
When a song can't load (its file is gone, transcoding is missing, or a server error), the path is:
```
media "error" / hls.js fatal error
  → handleMediaError: ask /api/me (is the session fine?)
       no  → sign-in handling (Phase 3a), don't skip
       yes, first failure → reload the song once with fresh links (Phase 3b)
       yes, failed again  → skipBrokenSong: toast + play the next song
```
- **A circuit breaker:** after 3 failures **in a row** it stops instead of racing through the whole library. Three broken songs in a row means the problem is probably the connection, not the songs. The counter resets the moment anything plays.
- With **repeat one**, it doesn't skip and replay, which would loop forever on a broken song.
- Tested by hiding one song's HLS folder (in the scratch copy): hls.js gave up after about 6.6 s, the toast said *Couldn't play "…". Skipping to the next song.*, and the next song played.

---

## 2. What plays next: shuffle and repeat

One function decides, in this order:
```
1. repeat ONE, when a song ends     → the same song again
2. the queue has songs              → the first one (the queue always wins)
3. shuffle on                       → a random visible song not yet played this round
4. otherwise                        → the next visible song in the list
   at the end: repeat ALL → wrap around; repeat off → stop ("End of the list.")
```
"Visible" matters: **search, filter and sort all apply**. Search "arijit", turn on shuffle, and you get a shuffled Arijit session.

### Shuffle done properly
A naive shuffle, "pick any random song each time", repeats songs soon. With 100 songs you'd likely hear a repeat within about 12 picks (the **birthday paradox**). So shuffle keeps a **round**: a `Set` of songs already played. It only picks from songs not in it, and when every song has played, the round is over (repeat all starts a new round). This is equivalent to playing a random permutation, like a shuffled deck, but it adapts if you change the search mid-round.

**Previous with shuffle** goes back through a **history stack** of what shuffle played. "The song above in the list" would make no sense after a random jump.

### Repeat
- **Repeat one** only applies when a song **ends**. Pressing Next still moves on; that's what every major player does, because Next is an explicit request.
- Replaying (`replayCurrent`) seeks to 0 and plays, and re-arms the play counter, so each repeat counts as a play.
- Shuffle and repeat are **device settings** (localStorage), like the volume, not account data.

---

## 3. Keyboard shortcuts

| Key | Action |
|---|---|
| Space / K | play / pause |
| ← / → | back / forward 5 s (Shift: 30 s) |
| ↑ / ↓ | volume |
| N / P | next / previous |
| M | mute |
| S / R | shuffle / repeat |
| / | jump to search |
| Q | open the queue (phones) |
| ? | the list of shortcuts |

The tricky part is knowing when **not** to react:
- **While typing** in an input, select or textarea, letters are letters. Typing "n" in search must not skip the song (there's a test for this). Sliders are the exception: letters still work there, but arrow keys move the slider.
- **Ctrl, Cmd or Alt held:** those combinations belong to the browser (Ctrl+F, Cmd+R).
- **Space on a focused button** presses that button. That's how keyboard users activate controls, so we don't steal it; K always works.
- **A dialog is open:** the dialog owns the keyboard.
- When we do handle a key, `preventDefault()` stops the browser default: Space would scroll the page, and / opens Firefox's quick find.

A single **lookup table** (`const shortcuts = { k: togglePlayback, … }`) maps keys to the same functions the buttons call. One function per action means the button, the shortcut, and the headphone and lock-screen controls (Media Session) can't behave differently.

---

## 4. When does a play count?

Before: the first `playing` event counted a play. Starting a song by accident, or skipping it after 2 seconds, made it "most played". Now:

> A play counts after **15 seconds of actual listening**, or the whole song if it's shorter than 15 s.

"Actual listening" is measured, not read from `currentTime`:
```js
// on every timeupdate (about 4 times a second)
const step = media.currentTime - state.lastTime;
state.lastTime = media.currentTime;
if (media.paused || media.seeking || step <= 0 || step > 1.5) return; // a seek, not listening
state.listened += step;
if (state.listened >= Math.min(15, duration - 0.5)) recordPlay(media);
```
- **Why not `currentTime >= 15`?** Seeking to 2:00 would count without listening. The test checks exactly this: seek ahead 60 s, and nothing is counted.
- **Why the 1.5 s limit?** Normal playback moves about 0.25 s between events. A bigger jump is a seek, or the tab waking up from sleep.
- **Short songs:** `timeupdate` stops slightly before the very end, hence `duration - 0.5`, and the `ended` handler makes one last check.
- It still counts **once per load**. Repeat-one replays and queue replays re-arm it.

Industry note: Spotify counts a stream at 30 s, YouTube uses a similar "real view" threshold, and both validate on the server. Ours is decided in the browser, so a user could fake plays from the console. For a personal library that's fine; a public service would also check on the server, for example that 15 s had passed since that user's stream started.

---

## 5. Recently played and Most played

### Recently played (top of the page)
- The server sorts the user's played songs by `last_played_at` (already stored in `user_song_plays`) and sends **the 10 most recent**. No new table or migration was needed.
- Each tile shows **"Just now", "5 min ago", "3 h ago", "Yesterday", "4 days ago" or "12 Dec"**. The server sends the time as Unix milliseconds (`data-played-at`), and the browser formats it in the user's time zone and refreshes the labels every minute. Formatting on the server would use the server's time zone and go stale.
- When a play is counted, the tile moves to the front at once, and the 11th drops off.

### Most played (an automatic playlist)
- It's the first entry in the playlist menu, marked **auto**: your top 25 songs by play count, with ties going to the most recently played.
- It **isn't stored anywhere**. It's computed in the browser from the play counts already on the page. That means no table, no endpoint and no way for it to go out of sync, and it updates the moment a play is counted.
- It can be played (all, or from any song on), but not edited, renamed or deleted, because it's derived data. Spotify's "On Repeat" and "Your Top Songs" work the same way.

**Derived vs stored data** (a good interview topic): store the facts (play counts, last played) and compute views from them (recents, most played). Storing the views too would mean updating them on every play and keeping two copies consistent.

---

## 6. Sorting by name

A **sort** dropdown: *Newest first* (the server's order), *Name A–Z*, *Name Z–A*.
- Sorting **moves the existing rows** in the page (`appendChild` of an existing node moves it); nothing is fetched again. Each row remembers its original position (`data-order`), so "Newest first" can restore it.
- Names are compared with **`Intl.Collator`** (`numeric: true, sensitivity: "base"`):
  - case doesn't matter (`apple` sits next to `Apple`);
  - **numbers compare as numbers**: "Track 2" comes before "Track 10". A plain string sort puts "10" first, because it compares character by character.
  - It follows the user's language rules for accents.
- Ties fall back to the original order, so the sort is **stable** and predictable.
- The choice is remembered per device, and it also decides what Next and Previous play.

---

## 7. The audio visualizer (waves)

Three faint waves **behind the player bar** swell and ripple with the song: a wide, slow wave for the **bass**, a medium one for the **mids** (voice, melody) and a fast, thin one for the **treble** (hi-hats, cymbals).

**Design: subtle on purpose.** The first version was a separate, bright strip under the controls. It made the player taller and pulled attention away from the music. Now the canvas is absolutely positioned to fill the player (`inset: 0`, `pointer-events: none` so clicks reach the buttons, controls stacked above it with `z-index`). The waves use low opacity (10–22%) with a faint glow below the bass and mid waves, and move slowly. A background effect should be noticed only when you look for it.

### How the browser "hears" the song: the Web Audio API
```
<audio> ──► MediaElementSource ──► AnalyserNode ──► speakers (destination)
                                        │
                              getByteFrequencyData()  ~60 times a second
                                        ▼
                         loudness of 256 frequency "bins" (0–255)
```
- The **AnalyserNode** runs an **FFT** (Fast Fourier Transform). It turns the last few milliseconds of sound (a *waveform*, pressure over time) into a *spectrum*: how loud each frequency is. With `fftSize = 512` at 44.1 kHz, each of the 256 bins is about 86 Hz wide.
- We average bins into three bands: bass ≈ 90–350 Hz, mids ≈ 350 Hz–2.6 kHz, treble ≈ 2.6–10 kHz. Each band drives one wave's height.
- **Smoothing** (`smoothingTimeConstant = 0.8`, plus our own easing) makes the waves *swell* rather than jitter. When paused the levels ease down to 0 and the waves settle into a flat line.
- Each wave is a sine curve multiplied by `sin(π·x/width)`, which pins both ends to the middle line so the waves look like a vibrating string. The phase advances faster when the music is louder.
- Drawing uses a `<canvas>` sized by `devicePixelRatio`, so lines are sharp on high-DPI screens, and `requestAnimationFrame`, which is synced to the screen's refresh and paused by browsers in background tabs.

### The traps (good interview material)
1. **Connecting is a one-way door.** `createMediaElementSource(audio)` can be called only **once** per element, and from then on the element's sound goes **only** through the AudioContext. Browsers create an AudioContext *suspended* until the user interacts (autoplay policy). Connect while it's suspended and the song plays **silently**. So we create the context on the first `play` (triggered by a click), `await context.resume()`, and connect **only if it's actually running**. If anything fails, the music plays on without waves.
2. **Same-origin audio only.** Web Audio refuses to let a page read sound from another site without CORS (it would leak data); it outputs silence instead. Our audio, both hls.js chunks and the `/file` redirect, is same-origin, so this is fine.
3. **Old iPhones** play HLS natively without hls.js; routing that through Web Audio can go silent, so there we don't connect.
4. **Cost:**
   - no extra network data, since it analyses audio that's already downloaded;
   - the FFT is done by the browser in native code;
   - drawing stops when paused (once the waves settle) and in background tabs.
   - The browser test checks that drawing actually stops.
5. **Accessibility:** moving graphics can bother people with vestibular disorders. If the OS has **"reduce motion"** on (`prefers-reduced-motion`), the visualizer starts off. It's also a switch in the menu, kept per device. The canvas is `aria-hidden` because it's decoration.
6. Videos show the video instead, so the waves are hidden for them.

**Volume note:** the element's volume is applied *before* the analyser, so the waves shrink as you turn the volume down and go flat when muted. It reads as "the waves are the sound you hear".

---

## 8. Testing

**Server (Go):**
- `recentlyPlayed` sorts newest first, keeps at most 10 and leaves out unplayed songs.
- A new user sees the empty message; after a play the song appears with a time.
- One user's history doesn't show up for another.

**Browser** (headless Chrome over the DevTools protocol, on a copy of the database; 26 checks, all passing, no JavaScript errors, plus 9 for the visualizer below):
- **Sorting:** A–Z orders every row, is remembered after a reload, and *Newest first* restores the server order.
- **Play counting:**
  - no play is counted at 8 s;
  - a 60 s seek doesn't count;
  - a play is counted once after 15 s of listening;
  - the song moves to the front of Recently played ("Just now");
  - Most played includes it, sorted by plays, first in the menu.
- **Keyboard:**
  - Space pauses, K plays, → seeks 5 s, M mutes;
  - / focuses search, and typing "n" there doesn't skip;
  - S and N give different songs, and P returns to the one before;
  - R R gives repeat one, which restarts the song at its end.
- **Toasts:**
  - delete shows a toast with Undo, and Undo restores the playlist with its songs;
  - a song with its HLS files hidden is skipped with a toast.

- **Visualizer:**
  - while a song plays: the context is running, it's drawing, the band levels move (0.91 / 0.61 / 0.12), and the canvas has wave pixels;
  - pausing settles the waves and **stops drawing**, and playing resumes it;
  - the menu toggle hides and shows it without interrupting the music;
  - the next song still feeds it.

One thing the browser test caught in the **test** itself: the test account still had a queue saved from Phase 4, so "Next" correctly played the queue first instead of shuffling. The queue-first rule is right; the test now clears the queue first.

---

## Interview questions

**Q: Why replace confirm() with undo?**
A: Confirmation dialogs are modal and get clicked through on autopilot, so they protect less than they seem and slow everyone down. Acting immediately and offering Undo catches the real mistakes at no cost. I implemented Undo by re-creating the playlist from a client-side copy through the existing create endpoint; a soft-delete column would be the choice if the id had to survive.

**Q: How does your shuffle avoid repeats?**
A: It keeps a set of songs played in the current round and picks randomly only from the rest. That's equivalent to playing a random permutation, but it still works if the visible list changes mid-round. Picking independently each time repeats songs early because of the birthday paradox. A history stack makes Previous return to the actual previous song.

**Q: How do you decide a play "counts"?**
A: After 15 s of real listening, or the whole song if it's shorter. I add up small forward steps of `currentTime` between `timeupdate` events and ignore jumps over 1.5 s, so seeking ahead doesn't count. It's client-side, which is fine for a personal app; a public service would also verify on the server, for example with stream-start timestamps.

**Q: Why is "Most played" not stored?**
A: It's derived from play counts that are already stored. Computing it on demand keeps a single source of truth and can't go out of sync. Storing it would mean updating it on every play and keeping it consistent.

**Q: How do keyboard shortcuts avoid conflicts?**
A: They're ignored while typing in form fields, with modifier keys held (those belong to the browser), while a dialog is open, and for Space on a focused button (accessibility). Handled keys call `preventDefault()`. One lookup table maps keys to the same functions the buttons and media keys use.

**Q: What happens when a song fails to load?**
A: First I check the session, which covers expiry, a paused account or a removed one. If that's fine, I retry once with fresh signed links. If it fails again I show a toast and skip to the next song. A circuit breaker stops after 3 consecutive failures, since that points to the network rather than the songs.

**Q: How does the visualizer work, and what can go wrong?**
A: A Web Audio graph routes the audio element through an AnalyserNode, which does an FFT; I read the frequency data every animation frame, average it into bass, mid and treble bands, smooth it, and draw three sine waves on a canvas whose amplitudes follow those bands. The main trap is that `createMediaElementSource` can be used once per element and reroutes all of its sound through the AudioContext, so if the context is still suspended by the autoplay policy the music goes silent. I only connect after `resume()` has succeeded. Cross-origin audio would also be silenced without CORS; ours is same-origin. It stops drawing when paused and respects `prefers-reduced-motion`.

**Q: Why sort with Intl.Collator?**
A: It gives a natural order: case-insensitive, accent-aware and numeric, so "Track 2" comes before "Track 10". It also respects the user's locale, which a plain string comparison doesn't.
