# Ideas for later

These are things we may build some day. None of them is planned yet. Each one says why it was left out, so it's clear what it would cost.

## Player and playlists
- **Previous goes back through what you actually played.** Today Previous plays the song above the current one in the list; with shuffle it already goes back through what shuffle played. A full history would cover songs started from the queue, from playlists and from links too. It needs a history stack and rules for when Previous restarts the current song instead (for example, after 3 s).
- **Playlists: rename and reorder.** Rename is a small `PATCH /api/playlists/{id}`. For reordering by drag and drop, positions need to be unique per playlist, and the whole order can be saved in one PUT, like the queue.
- **Playlist playback context.** Playing a playlist copies its songs into the queue, so "repeat all" doesn't loop the playlist, and the player doesn't show which playlist is playing. A "now playing from: Sunday mix" context would fix both.
- **Undo for removing a song from a playlist** works the same way as Undo for deleting a playlist.
- **Remember volume and mute** per device, like shuffle and repeat.

## Library
- **Metadata from the files:** artist, album and duration (ID3/MP4 tags via ffprobe at scan time), then sort and browse by artist and album. Cover art is done (pulled out on demand for the Now playing screen). Most files in this library are YouTube-style videos with no tags, and the few MP3 tags are unreliable, so this only pays off together with the next idea.
- **Metadata from online services:** identify songs by their sound (Chromaprint `fpcalc` + AcoustID → MusicBrainz + Cover Art Archive) or by a cleaned-up file name (iTunes Search or Deezer, checking that the length matches). Run once as a `musicstream enrich` command within each service's rate limits, store where each answer came from and how sure it is, and let the admin fix unsure matches. Left out for now: it sends song names and fingerprints to outside services, and needs a free AcoustID key.
- **Search and pagination on the server.** The whole library is in the page today, which is fine for hundreds of songs but not for tens of thousands.
- **Rescan without the command line:** an admin "Rescan" button, or watching the folders (fsnotify).
- **Sort by most played or recently played** in the library, next to the name sort.

## Streaming and data
- **Preload the next song** (its first chunk and key) on fast, unmetered connections only, for gapless starts. Left out because it spends data on songs you may skip.
- **Service worker** to cache the app shell for instant loads. Not offline music, because that would mean storing decryption keys on the device.
- **HTTP/2 over HTTPS**, to multiplex chunk requests over one connection.
- **Brotli or zstd** for another 15–20% off text, pre-compressed at build time.
- **HE-AAC or Opus** for better quality at very low bitrates. Opus needs fMP4 chunks instead of MPEG-TS.
- **Video HLS** with quality levels, so data saver applies to videos too. Transcoding video is CPU-heavy.

## Plans
Done: free, pro and ultra plans with a feature table, locked playlists and server-enforced ads on free (see `learnings/11-account-plans.md`). Left:
- **Payments and self-upgrade:** an "Upgrade" page, a checkout (Stripe test mode), and a webhook that sets the plan when a payment succeeds. Webhooks must be verified and idempotent (the same event can arrive twice).
- **Ultra-only features**, one line each in `auth/features.go`: lossless quality (a FLAC or 320k HLS level only ultra may pick), offline downloads in a service worker, or more devices at once.
- **Ads spliced into HLS on the server** (SSAI): the strongest enforcement, but the ads need transcoding per quality level and seeking needs care.
- **Ad stats:** how many ads were heard per day and per ad (one row per finished ad).

## Security
Done: backoff per username, listening on 127.0.0.1, security headers (see `learnings/10-login-hardening.md`). Left:
- **Two-factor login (TOTP)** with an authenticator app, plus backup codes. Stops leaked passwords, and lets the login waits be gentler.
- **Active sessions list:** each device (browser, rough location, last used) with a "sign out" button. Most account takeovers today steal session cookies, not passwords.
- **The visitor's real address behind the tunnel** (`CF-Connecting-IP`, trusted only from 127.0.0.1), so the per-address limit works per visitor again instead of one bucket for everyone.
- **Cloudflare Access** (email one-time code at Cloudflare) in front of the app. Needs a named tunnel and a domain.
- **Security event log** on the admin page (logins, failures, waits, password changes, admin actions), and `govulncheck` for known holes in dependencies.

## Fun
- **Play stats:** listening time per week and top songs per month. The data is already in `user_song_plays` (counts only); per-play rows with timestamps would be needed for history.

## Visualizer: what's left
Two visualizers are built: the waves in the player bar, and a ring of bars around the record on the Now playing screen (log frequency scale, bands worked out from the real sample rate). Both are off for "reduce motion" and stop drawing when the song is paused. These are the parts that are left:
- **Pick a style in the menu:** for example, plain bars in the player bar instead of the waves. Save the choice per device, like the on/off switch.
- **Beat detection:** compare the bass energy with its average over the last second. A sudden jump is a beat, which could make the play button or the cover pulse.
- **Colours from the cover art:** take the main colour of the cover (now served by `/api/songs/{id}/cover`) and use it for the ring and the screen's background glow.
- **Video and old iPhones** get no visualizer today: the video plays its own picture, and native HLS on old iOS can go silent through Web Audio. This is fine as it is, so it is listed only for completeness.
- **Draw off the main thread** with `OffscreenCanvas` in a worker, so a busy page can't make the waves stutter.

## Bigger projects (hard, new, good to talk about in interviews)
Each of these brings in a new idea that the project doesn't have yet. Each one also has a hard part you can explain step by step.

- **Listen together (group sessions).** One person opens a room, and everyone in it hears the same song at the same second. Play, pause, seek and skip by the host reach everyone.
  - *New:* WebSockets (or SSE plus POST), a room hub in Go with one goroutine per room, and presence (who is listening).
  - *Hard part:* clock sync. Each client measures its offset from the server clock, NTP style: send `t0`, the server replies with its time, then offset = server time − (t0 + round trip / 2). The server sends "song 42 started at server time T", and every client seeks to `now + offset − T`. Small drift is fixed by changing `playbackRate` slightly (for example to 1.02) instead of seeking, so nobody hears a jump.
  - *Interview angle:* distributed state, latency, why the clients and not the server decide where to seek, and what happens when the host disconnects (host handover).

- **Continue on another device.** The server already saves the queue. Push the play state to your other open devices too, with a "Playing on Laptop: move here?" button.
  - *New:* real-time push per user over Server-Sent Events, a list of devices, and deciding which device is "active".
  - *Hard part:* two devices changing the queue at the same time. Give every change a version number (optimistic concurrency: `UPDATE ... WHERE version = ?`), and when a save is rejected, load the latest queue and try again.

- **Song radio and recommendations.** "Play songs like this one", from listening data alone.
  - *New:* store every play as its own row (user, song, time, how long they listened). Then use item-to-item collaborative filtering: two songs are similar when the same people play them in the same session (co-occurrence, scored with cosine similarity or PMI). Skips count against a song.
  - *Hard part:* the cold start (new songs and new users have no data). Fall back on audio features measured at scan time with ffmpeg: loudness, tempo and how bright the sound is.
  - *Interview angle:* how this compares with how big apps do it, computing scores offline vs. on request, and how you would check that the results are good (for example, the skip rate of radio songs).

- **Loudness normalization.** Every song plays at the same loudness, so nobody has to change the volume between a quiet song and a loud one.
  - *New:* measure each song once at scan time with ffmpeg's `ebur128` / `loudnorm` filter (integrated loudness in LUFS), store the gain needed to reach −14 LUFS, and apply it on the client with a Web Audio `GainNode`. Never boost so far that the peaks clip.
  - *Interview angle:* why you store the gain and apply it at playback instead of changing the files (the original stays untouched and the setting can be turned off), and the difference between peak and perceived loudness.

- **Crossfade and gapless playback.** Fade the next song in while the current one fades out (0–12 s, chosen in the menu).
  - *Hard part:* two media elements and two HLS sessions at the same time, gain ramps with `linearRampToValueAtTime`, starting the next song's stream early enough, and still counting plays correctly. It also builds on the "preload the next song" idea above.

- **Upload and a background transcoding queue.** Admins upload songs in the browser. The server transcodes them in the background, and the page shows live progress.
  - *New:* a job table in SQLite (queued → running → done / failed, with retries and backoff), a fixed pool of worker goroutines so only N ffmpeg processes run at once, progress read from `ffmpeg -progress` and pushed over SSE, and cancelling with `context`.
  - *Hard part:* a server restart in the middle of a job. Jobs left "running" go back to "queued" at startup, and the work is idempotent because the output folder is named by the content hash.
  - *Interview angle:* the producer/consumer pattern, back-pressure, and why the work isn't done inside the HTTP request.

- **Measure streaming quality (QoE).** The player reports how long it took to start, how often it stalled to buffer, and which quality levels it played. The admin page shows the numbers.
  - *New:* client events sent in batches with `navigator.sendBeacon`, a Prometheus `/metrics` endpoint (request latency histograms, chunk bytes served, transcode time, failed key requests), and a Grafana dashboard.
  - *Interview angle:* the difference between "the server is up" and "users have a good experience", percentiles (p50/p95/p99) vs. averages, and proving with numbers that data saver works.

- **Run on more than one server.** Today everything (database, chunks, keys, rate limits) lives on one machine.
  - *New:* chunks in object storage (S3 or MinIO) behind a CDN with signed URLs; the AES key requests still go to the app server, so the CDN never sees a key. Postgres instead of SQLite, and rate limits and refresh tokens shared in Redis, so any server can answer any request.
  - *Hard part:* what has to move out of memory (rate limiters, caches) and what can stay, plus database migrations with zero downtime.
  - *Interview angle:* this is the classic system design question ("design Spotify"), answered with a system you actually built. Add a load test with k6 and report how many listeners one server handles before and after.

- **Fast search with typos allowed.** Replace the in-page filter with SQLite FTS5 on the server (a trigram index), so "beatels" still finds "Beatles", ranked by relevance plus how often you play the song.
  - *Interview angle:* how an inverted index works, and BM25 ranking. This goes together with "search and pagination on the server" above.

- **Synced lyrics.** Read `.lrc` files next to the songs, highlight the current line as the song plays, and click a line to jump to it.
  - *Hard part:* a small parser, binary search on the timestamps at every `timeupdate`, and smooth scrolling that stops while the user scrolls by hand.
