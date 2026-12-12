# Phase 5: Low-data mode

**Goal:** play music on a slow or expensive connection using as few bytes as possible, without breaking anything for fast connections.

Every byte the app sends falls into one of three groups, and each needs a different fix:

| Bytes | Example | Fix in this phase |
|---|---|---|
| **Audio** | HLS chunks: about 1 MB a minute at 128k | 1. don't download more than needed (the buffer fix), 2. a **Data saver** switch holding songs at 64k, 3. turn it on automatically on slow connections |
| **App code** | `app.js`, `app.css`, `hls.js` (~460 KB) | **pre-compressed** once at startup, **cached for a year** by content hash |
| **Generated text** | the library page (624 KB of HTML), JSON, playlists | **gzip** on the fly |

Results, measured on your library:

| | Before | After |
|---|---|---|
| First visit (page + CSS + JS) | 1,087 KB | **169 KB** |
| Next visits | ~1,087 KB (everything re-checked) | **~29 KB** (just the page; code comes from cache) |
| 23 s of listening (test below) | **7.5 MB** (two whole copies of the song) | **1.0 MB** |
| A minute with data saver | ~1 MB | **~0.5 MB** |

---

## 1. The bug: we downloaded every song twice

First we tested Phase 3b in a **real browser**: headless Chrome driven by a script over the Chrome DevTools Protocol. It logged in, played a song for 9 s, switched data saver on, and listed every network request:

```
after 9s:                     128 kbps, "Streamed this session: 5.1 MB"
after data saver on + 14s:     64 kbps, "Streamed this session: 7.5 MB"
chunks: 95  by level: {"64":47, "128":48}
```
95 chunks in 23 seconds: **the entire song at 128k, then the entire song again at 64k.** That's the opposite of streaming.

**Why:** we had set `maxBufferLength: 30`, expecting "keep 30 s ahead". In hls.js that value is a *minimum*. The real target is:
```
target = max(maxBufferLength, min(maxBufferSize × 8 ÷ bitrate, maxMaxBufferLength))
       = max(30,               min(60 MB × 8 ÷ 140 kbps ≈ 3400 s,   600 s))
       = 600 s                ← a 4-minute song, completely
```
It was built for video, where 60 MB is only a few minutes. At audio bitrates the byte limit is huge, so only `maxMaxBufferLength` (600 s by default) applies.

**The fix:** set both values.
```js
maxBufferLength: ahead,      // 30 s, or 15 s with data saver
maxMaxBufferLength: ahead,
```
Re-running the same test:
```
after 9s:                      128 kbps, 0.8 MB
after data saver on + 14s:      64 kbps, 1.0 MB
requests during 10s paused:     1   (the resume-position save; no chunks)
chunks: 13
```

**Lesson** (good in an interview): *read what your library actually does, then measure it*. The unit tests passed and the network tab "looked like streaming", because chunks did arrive one by one. Only counting the bytes showed the problem.

**Why buffer at all?** Buffering is a trade-off:
- **Too little:** any hiccup on the network stalls playback.
- **Too much:** you download music you then skip. That's wasted data, which is exactly what this phase is about.

30 s rides out typical mobile dropouts. Data saver uses 15 s: a skip wastes at most ~1 MB at 128k, or ~0.1 MB at 64k.

---

## 2. Data saver

A switch in the menu: **Data saver: songs at 64 kbps.**

### How it works with hls.js
Our master playlist always lists levels lowest first, so **level 0 is 64k**:
```js
hls.autoLevelCapping = 0;   // adaptive bitrate may only pick level 0
hls.nextLevel = 0;          // and switch down at the next chunk, not "eventually"
// off again:
hls.autoLevelCapping = -1;  // no cap
hls.nextLevel = -1;         // back to automatic
```
- It also sets `startLevel: 0` for new songs, so the first chunk is already 64k. Otherwise hls.js would guess from its bandwidth estimate and might start at 128k.
- Turning it on mid-song switches at the next 6-second chunk boundary. There's no restart and no gap, because every level is cut at the same points (Phase 3b).

### Where the setting lives: the device, not the account
Your phone on mobile data and your laptop on wifi want different answers. So the setting is kept in `localStorage`, per browser, not in the database. Phase 4's doc had the rule: *server state is what you expect to follow you; device state is what belongs to this screen.*

### Turned on automatically
Until you choose, the page follows the browser:
```js
const c = navigator.connection;           // Network Information API
c.saveData                                 // the user enabled "Lite mode" / Data Saver in the browser or OS
c.effectiveType === "2g" || "slow-2g"      // the browser measured a very slow connection
```
`navigator.connection` exists in Chrome, Edge and Android browsers, but not in Firefox or Safari, where the default is off. A `change` listener re-checks if the network changes. As soon as you flip the switch yourself, your choice is saved and wins.

### Videos
Data saver doesn't reduce video: they're plain files (Phase 3b), so there's only one quality. The switch says so. Video quality levels would need video transcoding.

### What you see
- A **badge next to the song title**: `128 kbps`, `64 kbps` (highlighted when data saver chose it), `Video` or `Original` (not transcoded yet). It updates on hls.js's `LEVEL_SWITCHED` event, so you can watch adaptive bitrate at work.
- **"Streamed this session: 3.4 MB"** in the menu: the sum of `frag.stats.loaded`, the bytes of every chunk downloaded (`FRAG_LOADED` event).

### Adaptive bitrate still runs
With data saver **off**, hls.js still measures every chunk download and picks the best level the connection can sustain (Phase 3b). On a bad connection it drops to 64k by itself. Data saver adds "**always** 64k, even when the connection could do more", because the connection being fast doesn't make the data cheap.

---

## 3. Compression: gzip

Text is very repetitive (`<div class="track" data-song-id=` 400 times), so general-purpose compression shrinks it a lot. **gzip** (the DEFLATE algorithm, 1992) replaces repeated sequences with back-references, then Huffman-codes the result. Every browser supports it.

### Content negotiation
```
browser → Accept-Encoding: gzip, deflate, br, zstd      "I can decode these"
server  → Content-Encoding: gzip                        "this body is gzipped"
          Vary: Accept-Encoding                         "caches: the answer depends on that header"
```
`Vary` matters: without it a shared cache could hand a gzipped body to a client that never asked for gzip.

### Two strategies, both used here

**a) Pre-compressed static files** (`internal/server/assets.go`)
The CSS and JS are embedded in the binary, so they can't change while the server runs. We gzip each one **once at startup**, at the best (slowest) level, and keep both versions in memory. Every request is then a memory copy, with no compression CPU at all. Files are only compressed if it saves more than 10%; images like PNG are already compressed.

**b) On-the-fly compression of generated responses** (`internal/server/compress.go`)
Pages, JSON and playlists differ per user and per request, so they're compressed as they're written. The middleware wraps the `ResponseWriter` and decides when the handler sends its headers, because only then is the `Content-Type` known:

| Compress? | Why |
|---|---|
| `text/html`, JSON, `.m3u8`, SVG | yes: text |
| audio, video, HLS chunks (`video/mp2t`) | **no**: AAC/MP3/H.264 are already compressed; gzip would burn CPU and gain ~0% |
| requests with `Range` | **no**: byte ranges refer to the uncompressed file. Mixing the two breaks seeking |
| 204 / 304 | **no**: there's no body |
| already has `Content-Encoding` | **no**: the static files are pre-compressed |

Details:
- gzip writers are **pooled** (`sync.Pool`): each holds ~250 KB of buffers, and creating one per request would churn memory.
- `Content-Length` is removed when compressing (the compressed size isn't known yet), and Go switches to chunked transfer encoding.
- Level 6 (the default) for dynamic responses: a good balance of speed and size. Level 9 (best) for the startup-compressed files, where speed doesn't matter.

### Results
| Response | Plain | gzip | Smaller by |
|---|---|---|---|
| library page (HTML) | 623,708 B | 29,206 B | **21×** |
| `hls.light.min.js` | 389,504 B | 120,133 B | 3.2× |
| `app.js` | 51,155 B | 14,949 B | 3.4× |
| `app.css` | 22,215 B | 5,103 B | 4.4× |
| a level playlist (`.m3u8`) | 5,152 B | 407 B | 12.7× |

The library page compresses so well because it's the same few lines of markup for every song.

**Brotli** (`br`) and **zstd** would be another ~15–20% smaller. Go's standard library doesn't include them; adding one would mean a third-party package, or pre-compressing at build time.

---

## 4. Caching: content-hashed URLs

The best download is no download. Before this phase every static file was sent with `Cache-Control: no-cache` and no ETag, so the browser downloaded all ~460 KB again on every visit.

### Cache busting with a content hash
At startup each file gets a short hash of its bytes, and templates link to it with that hash in the URL:
```html
<script src="{{asset "app.js"}}"></script>
→ <script src="/static/app.js?v=74a0126f41"></script>
```
```
Cache-Control: public, max-age=31536000, immutable
```
- **"Cache for a year, and don't even ask"** is safe, because a given URL's content can *never* change. Edit `app.js` and its hash changes, so the page links to a new URL and the browser fetches it.
- `immutable` tells the browser not to revalidate even on reload.
- This is what bundlers like webpack and Vite do with names like `app.3f9a1c.js`. We do it in Go at startup instead of in a build step.

### ETags for everything else
A request without the right `?v=` (an old bookmark, a hand-typed URL) gets `Cache-Control: no-cache` plus an **ETag**, a fingerprint of the content:
```
1st:  GET /static/app.js                              → 200, ETag: "74a0126f41"
next: GET /static/app.js  If-None-Match: "74a0126f41" → 304 Not Modified, 0 bytes
```
The gzipped and plain versions get different ETags (`"…-gz"`), because they are different bytes.

### Measured
```
/static/app.js?v=74a0126f41   →  Cache-Control: public, max-age=31536000, immutable
                                 Content-Encoding: gzip, ETag: "74a0126f41-gz"
/static/app.js (no hash)      →  Cache-Control: no-cache, ETag: "74a0126f41"
revalidate with ETag          →  304, 0 bytes
```

### A Windows detail
Go's `mime` package reads file types from the **Windows registry**, where `.js` is sometimes registered as `text/plain`. Browsers refuse to run scripts with that type, so `assets.go` pins the types of our own extensions (`.js` → `text/javascript`).

---

## 5. What we left out, and why

| Idea | Why not now |
|---|---|
| **Preload the next song** | It saves ~0.3 s between songs but spends data on songs you may skip, which conflicts with this phase's goal. It could be enabled only on fast, unmetered connections. |
| **Service worker / offline** | It could cache the app shell for instant loads. Offline *music* would mean storing decryption keys on the device, which undoes Phase 3b. |
| **HTTP/2** | Multiplexes many chunk requests over one connection. Go enables it automatically, but browsers only use it over **HTTPS**; it comes with a TLS setup. |
| **HE-AAC at 32–48k** | Much better quality per bit at very low rates, but ffmpeg's built-in encoder can't produce it (Phase 3b doc). |
| **Opus** | The best low-bitrate codec, but MPEG-TS HLS support is patchy; it needs fMP4 chunks. |

---

## 6. Tests
- **Compression:**
  - pages and JSON are gzipped when asked for and decompress correctly;
  - a client without gzip gets plain text;
  - media files and Range requests are never compressed, and seeking still returns `206` with the right bytes;
  - 204 has no encoding.
- **Caching:**
  - the page links `app.js` with a hash;
  - that URL is `immutable`, gzipped and `text/javascript`, and decompresses to the real script;
  - an old or missing hash gets `no-cache` and an ETag, and `If-None-Match` gets `304` with an empty body;
  - a missing file gets 404.
- **Browser** (headless Chrome over the DevTools protocol; a script in the scratchpad, not in the repo):
  - an encrypted song plays at 128k;
  - data saver switches it to 64k within one chunk;
  - pausing stops downloads;
  - no `.mp3`/`.m4a`/direct file requests appear;
  - no JavaScript errors.

---

## Interview questions

**Q: How did you reduce data usage for streaming?**
A: Three layers:
- Audio: an adaptive bitrate ladder (64/128/256k), a data-saver mode that caps the player at 64k and starts there, and a fixed buffer limit so only ~30 s (or 15 s) is fetched ahead.
- App code: pre-compressed once and cached for a year by content-hashed URLs.
- Generated pages and JSON: gzipped on the fly, with media and Range requests excluded.

**Q: What bug did you find?**
A: hls.js's `maxBufferLength` is a minimum. For low-bitrate audio the effective limit is `maxMaxBufferLength`, 600 s by default, so every song was downloaded completely, and again after a quality switch. I found it by driving headless Chrome over the DevTools protocol and counting chunk requests, then capped both settings. Listening for 23 s went from 7.5 MB to 1 MB.

**Q: Why not gzip everything?**
A: Audio and video are already compressed, so gzip costs CPU for no gain. Range requests address bytes of the uncompressed file, so compressing them breaks seeking. Responses without a body have nothing to compress.

**Q: Explain cache busting.**
A: Put a hash of the file's content in its URL and cache that URL for a year as immutable. A change to the file changes its URL, so browsers fetch the new version immediately and never revalidate unchanged ones. Unversioned URLs fall back to ETag revalidation, which returns a 0-byte 304 when nothing changed.

**Q: What does `Vary: Accept-Encoding` do?**
A: It tells caches that the response depends on the request's `Accept-Encoding`, so they store the gzipped and plain versions separately and don't send gzip to a client that can't decode it.

**Q: Where should a "data saver" setting be stored?**
A: On the device (localStorage), not the account: it depends on the device's connection. It defaults from the Network Information API (`saveData`, `effectiveType`), and the user's explicit choice always wins.
