# Phase 7: The Now playing screen

**Goal:** a full-screen view of only the current song: a spinning record with the song's cover art, a new visualizer (a ring of bars around the record), and the song that plays next. Playing works exactly as before; the screen opens only when you ask for it.

| Before | After |
|---|---|
| Only the player bar | A **Now playing** screen, opened with the new record button in the player bar or **F**; Esc, F or ✕ close it |
| No pictures for songs | **Cover art** pulled out of the song file (MP3/M4A tags) and shown on the record's label; a plain label when there is none |
| One visualizer (waves) | **A ring of bars** around the record, bass at the bottom, treble at the top; the waves stay in the player bar |
| Shuffle picked the next song at the last moment | Shuffle **picks ahead**, so "Up next" is always the song that really plays |
| Visualizer bands assumed 44.1 kHz | Bands are set in **Hz** and converted with the real sample rate (often 48 kHz) |

Files: `internal/cover/` (new), `internal/server/handlers_cover.go` (new), `GET /api/songs/{id}/cover`, and in the browser `index.html`, `app.css`, `app.js` (sections 5b, 5c, 5d).

---

## 1. One view, not a second page

The screen is a `<section>` on the same page, shown and hidden by `app.js`. It is a **view of the same player**, not a second player:
- the buttons call the same functions as the player bar (`togglePlayback`, `playNextTrack`, `setShuffle`...);
- `renderNowPlaying()` runs from the same places that update the bar (`syncActive`, `showPlayer`, `renderModes`, `paintTime`), so the two can't drift apart;
- a **video is moved** onto the screen with `appendChild` and moved back on close. It's the same `<video>` element, so it keeps playing. (Moving an element removes and re-inserts it in the same task, and the browser only pauses media that is *still* out of the page afterwards.)

**Rejected:** a separate `/now-playing` page. It would need its own player and a hand-off of the queue, position and stream, and the music would stop while the page loads.

**Accessibility:** the section is `role="dialog"` + `aria-modal="true"`. While it's open, the page behind gets the `inert` attribute (no clicks, no Tab, hidden from screen readers), focus moves to Close, and it goes back to the button you came from when the screen closes. Esc closes the top-most thing first: an open drawer, then the screen.

## 2. Cover art: extract once, keep forever

Music files carry their cover as an **attached picture**: to ffmpeg it looks like a one-frame video stream marked `attached_pic`. One command pulls it out:

```
ffmpeg -i song.mp3 -an -map 0:v:0 -frames:v 1 -c:v mjpeg -q:v 3 cover.jpg
```

The server does this **the first time anyone asks** for the song's cover, then serves the saved file:

```
GET /api/songs/42/cover
  -> look up file + content hash (the client only ever sends an ID)
  -> hls_dir/covers/<hash>.jpg   exists?  serve it
  -> hls_dir/covers/<hash>.none  exists?  404 (we know it has no picture)
  -> otherwise: run ffmpeg, then save .jpg or .none
```

Design choices worth explaining:
- **Lazy, not at scan time.** Nothing to run, no migration, and songs nobody opens cost nothing. The price is one ffmpeg run the first time a cover is shown.
- **Named by content hash**, not by song ID or file name. A moved or renamed file keeps its cover, and the same song in two folders is extracted once. The hash is checked against `^[0-9a-f]{64}$` before it becomes a file name, so a value like `../../x` can never reach the disk.
- **Negative caching** (the `.none` file). Most of this library is videos and tagless files. Without it, every look at such a song would start ffmpeg again just to learn "no picture" again.
- **Write to a temp file, then rename.** A rename is atomic: a reader sees either no file or the whole file, never half a JPEG. Two requests racing on the same song both finish with the same complete file.
- **A semaphore limits ffmpeg.** A buffered channel of size 2: a request must put a token in before ffmpeg starts and takes it out after. However many covers are asked for at once, at most two ffmpeg processes run. After getting a token, the code checks the cache again, because the request before it may have just made the file.
- **Only "no picture" is remembered.** If ffmpeg fails for another reason (not installed, file unreadable), nothing is cached, so fixing the problem fixes the cover.
- **Caching in the browser:** `Cache-Control: private, max-age=31536000, immutable`. The cover belongs to the song's content, which never changes for that ID. The 404 is cached for a day.
- Videos get no cover: the screen shows the video itself.

**Alternatives considered:** looking songs up online (MusicBrainz + AcoustID fingerprints, or iTunes/Deezer search) would give covers and artists to almost every song. It was dropped to keep this phase simple and the library private; it's in `FUTURE_IDEAS.md`.

## 3. "Up next" that tells the truth

Before this phase, shuffle chose a random song at the moment the current one ended. A screen showing "Up next" would have had to guess, and the guess would usually be wrong.

Now one function answers the question, without playing anything:

```js
peekNext()  // queue first, then the shuffle pick, then the next visible row
```

`playNextTrack()` plays what `peekNext()` returns, and the "Up next" line shows what `peekNext()` returns, so they **can't disagree**: one source of truth. Shuffle's choice is made ahead of time and kept in `state.shuffleNext`. The kept pick is thrown away (`forgetNext()`) whenever the answer could change:
- a new song starts;
- shuffle or repeat changes;
- the search, filter or sort changes (the pick must still be a visible row).

A queued song always wins, so queue changes only redraw the line. The browser test pressed Next 8 times with shuffle on and checked the shown and the played song every time.

With **repeat one**, the song that follows is the same song again, so the line says "<this song> (on repeat)" instead. The review at the end of the phase caught this: the first version kept showing the next song in the list, which isn't what plays when the song ends.

## 4. The ring visualizer

The same `AnalyserNode` as the waves, drawn differently:
- **56 bars on each side**, mirrored, with bass at the bottom and treble at the top.
- **Log frequency scale.** Bar *i* covers `60 Hz × 200^(i/56)` to the next step (60 Hz to 12 kHz). Hearing is logarithmic: every octave (a doubling of frequency) feels like the same step. On a linear scale, bass and voice would fit in the first few bars and the rest would be cymbal noise.
- **FFT size 2048** (was 512): 1024 bins of about 23 Hz at 48 kHz. Otherwise the low bars would all read the same bin.
- Each bar reads its slice in **decibels** (`getFloatFrequencyData`, shown from −85 to −10 dB), averaged over the slice, and is lifted by **3 dB per octave**, because music naturally gets quieter going up.
- **Automatic gain for each bar.** The first version used raw loudness, and on fast, loud songs (rap, EDM) the ring became a full circle: a mastered track is loud in every band, and the byte data (`getByteFrequencyData`) tops out at −30 dB. Now each bar remembers its own recent **average** (about 1 s) and a **peak** that sinks slowly, and its height shows where this moment sits between them. A band that just hums along stays mid-height and moves a little; a kick or a snare jumps its band to the top. Louder bands get a bit more room to grow.
- Bars **rise fast and fall slowly** (attack 0.6, release 0.12 per frame), like a level meter: beats land at once and nothing flickers.
- **Drawing for the eye.** A bar's length is `level ** 0.7` of the available room, and bars use all the room up to the canvas edge. The levels were right (a real song rested at about 0.45), but drawn straight they looked like stubs; the curve draws 0.45 as 0.57 and leaves full bars full. Numbers and looks are two separate things to tune.
- Tuned against a real song too (a Punjabi rap track from the library, copied into the test server): the average height is 0.45, 5 % of bars are near the top, the tallest bar reaches 0.91 on beats, and the bass moves by 0.88.
- A test track was made to reproduce the full-circle problem: limited pink noise plus a 55 Hz kick every half second. Before the change, 100 % of the bars were above 85 % height and the tallest and shortest bar differed by 0.04. After it, 0 % were above 85 %, the spread was 0.50, and the bass bars moved by 0.58 with each kick. A synthetic track isn't real music, so the real test is your own songs.
- **One animation loop** (`drawVisualizer`) draws whichever is showing: the ring while the screen shows the record, the waves otherwise. Paused, it keeps drawing until the **tallest** bar has settled, then stops: no CPU while nothing moves. (The first version stopped on the *average* height, and the browser test caught a few bars left frozen in the air.)
- The visualizer switch and the OS "reduce motion" setting turn it off, and the record stops spinning with reduce motion.

### The sample-rate bug, fixed
The wave bands were written as FFT bin numbers that assumed 44.1 kHz. Browsers usually run Web Audio at the **sound card's rate, often 48 kHz**, which moved every band up by about 9 %. Bands are now written in Hz and converted with the real rate:

```js
binHz = context.sampleRate / analyser.fftSize   // 48000 / 2048 ≈ 23.4 Hz
bin   = Math.floor(hz / binHz)
```

## 5. The record

Plain CSS: grooves are a `repeating-radial-gradient`, the shine is a `linear-gradient` on top, and it turns with a `@keyframes` rotation (one turn every 4 s). Pausing sets `animation-play-state: paused`, so the record **stops where it is** instead of jumping back to the start. The cover fills the label with `object-fit: cover`, which crops the wide (16:9) YouTube thumbnails in these files into the circle.

## 6. Testing

- **Go:** `internal/cover` tests use real ffmpeg on generated files: a tone with a 64×64 picture, a tone without one, a bad hash, a video, and 8 requests at once (exactly one `.jpg` and no temp files left). The server test checks the route: logged-out 401, unknown song 404, a cached cover served with `immutable`, and a cached "no picture" 404.
- **Browser:** headless Chrome over the DevTools protocol against a test server with generated songs (never the real library or database), 30 checks: F and the button open the screen and playing never does, focus and `inert`, the cover loads, the record spins and stops, the ring draws and reacts (and keeps a shape on a loud track), up next for list order, shuffle (8/8), repeat one and the queue, the plain label when there is no cover, the video moving onto the stage and back while it keeps playing, Esc, the phone layout, and no JavaScript errors.
- An older test (`TestPlaysAndPlaybackTakeJSONSongIDs`) failed on Windows before this phase: it looked for `"\n"` in a page rendered from a template checked out with `\r\n`. It now ignores `\r`.

---

## Interview questions

**Q: How do you serve cover art without slowing down the library scan?**
A: Lazily. The first request for a song's cover runs ffmpeg to pull out the attached picture and saves it under the song's content hash. Later requests read the file, and browsers cache it for a year because the content never changes. Songs with no picture leave a `.none` marker, so ffmpeg never runs twice for the same answer.

**Q: Two users open the same song's cover at the same moment. What happens?**
A: Both may run ffmpeg, each into its own temp file, and each renames it into place. A rename is atomic, so readers only ever see a whole file, and both end with the same picture. A semaphore (a buffered channel) caps ffmpeg at two processes, and after waiting for a slot a request checks the cache again, so in practice the second one usually finds the file ready.

**Q: Why a semaphore and not a worker pool?**
A: The request is waiting for the answer, so the work belongs on the request's goroutine; the semaphore just limits how many run at once. A pool with a job queue pays off when work is done in the background and nobody is waiting, like transcoding.

**Q: How do you stop a user from reading any file through the cover endpoint?**
A: The client sends only a song ID. The path comes from our database, and the content hash that names the cached file must be exactly 64 hex characters, so nothing like `../` can be part of a path.

**Q: How did you make "Up next" accurate with shuffle?**
A: By deciding the next song in one place, `peekNext()`, and making both the screen and the Next button use it. Shuffle picks ahead and keeps the pick until something that affects it changes: a new song, the shuffle or repeat setting, or the visible list.

**Q: Your visualizer looked like a full circle on rap songs. How did you fix it?**
A: Loud, mastered tracks are loud in every band, so raw loudness pinned every bar at the top. I switched to decibels with more headroom, and gave each bar automatic gain: it tracks its own recent average and peak and shows where the current moment sits between them, with fast attack and slow release. Steady sound sits mid-height; beats jump. I reproduced the problem with a synthetic loud track and measured it before and after: the share of maxed-out bars, the spread between bars, and how much the bass moves with the kick.

**Q: Why a log scale for the visualizer?**
A: We hear pitch logarithmically: each octave doubles the frequency. On a linear FFT scale, bass and vocals take the first few bars and most bars show hiss. On a log scale every octave gets the same number of bars.

**Q: What was wrong with the old visualizer bands?**
A: They were FFT bin numbers computed for 44.1 kHz, but the AudioContext runs at the device's rate, often 48 kHz, so each band covered higher frequencies than intended. Now the bands are written in Hz and converted with `sampleRate / fftSize`.

**Q: How does the screen show a video without restarting it?**
A: It moves the same `<video>` element with `appendChild`. The element is removed and re-inserted in the same task, and browsers only pause a media element that is still disconnected after the task, so it keeps playing. Closing the screen moves it back.

**Q: What makes the overlay accessible?**
A: `role="dialog"` and `aria-modal`, `inert` on everything behind it, focus moved in on open and returned on close, Esc to close, and the keyboard shortcuts still work. With "reduce motion", the record doesn't spin and the ring is off.
