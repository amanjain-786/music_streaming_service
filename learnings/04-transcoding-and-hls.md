# Phase 3b: Transcoding and encrypted HLS streaming

**Goal:** a song can no longer be saved from the browser's network tab. Instead of one `.mp3`/`.m4a` file, the browser receives many small **encrypted chunks**. The browser decrypts them in memory as it plays, using a key it gets only while logged in.

To get there we:
1. **transcode** every song into AAC at a few quality levels,
2. cut each level into **6-second chunks** (HLS),
3. **encrypt** every chunk with **AES-128**,
4. serve the chunks through **signed, expiring links**,
5. play them in the browser with **hls.js**.

| Before | After |
|---|---|
| `GET /api/songs/42/stream` returned the whole original file | `master.m3u8` → `128.m3u8` → `key` → `seg_00000.ts`, `seg_00001.ts`, … |
| Network tab: one playable `.m4a`, "Open in new tab" → Save | Network tab: encrypted `.ts` chunks that don't play on their own |
| The URL worked for as long as you were logged in | Chunk and key links expire after an hour and only work for your user |
| One quality, whatever the file was | 64k / 128k / 256k levels: the player can drop to 64k on a slow network (used in Phase 5) |

New command: `musicstream transcode`. New folder: `hls/` in the project (ignored by Git).

---

## Part 1: Audio basics you need first

### Codec vs container
These two get mixed up constantly, so separate them now:

- A **codec** is *how sound is compressed*: MP3, AAC, Opus, FLAC. It's the algorithm that turns samples into bytes and back.
- A **container** is *the file format that holds the compressed data* plus timing and metadata: `.mp3`, `.m4a`/`.mp4` (MPEG-4 container), `.ts` (MPEG-TS), `.mkv`, `.webm`.

`.m4a` is "AAC audio inside an MP4 container". `.ts` is "anything inside an MPEG Transport Stream container". In our chunks it's AAC inside MPEG-TS.

### PCM, sample rate, channels
Uncompressed digital audio (**PCM**) is just numbers: the air pressure measured many times a second.
- **Sample rate:** 44,100 times a second (44.1 kHz, the CD rate). By the Nyquist theorem that captures frequencies up to about 22 kHz, just above human hearing (~20 kHz).
- **Bit depth:** 16 bits per sample.
- **Channels:** 2 (stereo).

So CD audio is 44,100 × 16 × 2 = **1,411 kbps**, about **10 MB per minute**. That's why we compress.

### Bitrate
**Bitrate** = bits per second of compressed audio. It decides both **size** and **quality**:

```
size (bytes) = bitrate (bits/s) × duration (s) ÷ 8
128 kbps × 60 s ÷ 8 = 960,000 bytes ≈ 0.96 MB per minute
```

| Bitrate | Per minute | Sounds like |
|---|---|---|
| 64 kbps AAC | 0.48 MB | fine on a phone speaker or in a noisy place, slightly dull |
| 128 kbps AAC | 0.96 MB | most people can't tell it from the CD |
| 256 kbps AAC | 1.9 MB | transparent: trained ears in good headphones can't tell |
| 1,411 kbps PCM | 10.6 MB | the CD itself |

**Lossy** codecs (MP3, AAC, Opus) throw away what a model of human hearing says you won't notice: quiet sounds right next to loud ones (masking), very high frequencies. **Lossless** codecs (FLAC) only pack the data tighter, like ZIP, and get back every bit.

### Transcoding vs remuxing, and why "up-converting" is pointless
- **Transcoding** = decode to PCM, then **encode again** (possibly with another codec or bitrate). It costs CPU and, with lossy codecs, *loses quality every time*. That loss is called **generation loss**, like photocopying a photocopy.
- **Remuxing** (transmuxing) = move the *same compressed data* into a different container without decoding (`ffmpeg -c copy`). Fast and lossless, but the bitrate stays what it was.

We transcode because we want **several bitrates** (a 64k level must be re-encoded). But there's a rule: **you can't add quality back.** A 128 kbps original re-encoded at 256 kbps is twice the size and still sounds like 128k, or slightly worse. So we only make levels **at or below** the original's bitrate (see Part 3).

### Why AAC?
- Every browser and phone that plays HLS can decode **AAC-LC** (Low Complexity). It's the default audio of HLS, MP4 and YouTube.
- At the same bitrate it sounds better than MP3: AAC is MP3's designed successor.
- In playlists it's identified as `CODECS="mp4a.40.2"`: `mp4a` = MPEG-4 audio, `40` = the MPEG-4 Audio object type family, `2` = AAC-LC.
- **Opus** is technically better still, especially at 64k, but it isn't supported everywhere in MPEG-TS HLS. **HE-AAC** (`mp4a.40.5`) is great at 32–64k, but ffmpeg's built-in encoder can't make it; that needs the separately licensed `libfdk_aac`. AAC-LC is the safe choice.

---

## Part 2: Your library, measured

Before choosing anything we measured the real files with `ffprobe` instead of guessing:

```
425 files, 10.42 GB
audio: 164 songs, 0.70 GB, 11.1 hours   (bitrates: 47 at ≤128k, 112 at 129–192k, 5 above)
video: 259 files, 9.70 GB, 16.8 hours
```

So most songs are **~165 kbps AAC** already. That fact drove the ladder decision below. (The catalog counts 145 songs to transcode: 20 of the "audio" files are audio-only `.mp4` files, which the app treats as video by their extension, and duplicates are stored once.)

### ffprobe
`ffprobe` is ffmpeg's inspection tool. We ask it for exactly three numbers:

```
ffprobe -v error -select_streams a:0 \
        -show_entries stream=bit_rate:format=bit_rate,duration -of json song.m4a
```
| Flag | Meaning |
|---|---|
| `-v error` | print nothing except errors |
| `-select_streams a:0` | only the first audio stream (`a` = audio, `0` = first). A file can also hold cover art as a "video" stream. |
| `-show_entries stream=bit_rate:format=bit_rate,duration` | the stream's bitrate, plus the whole file's bitrate and duration |
| `-of json` | output as JSON, so Go can parse it reliably |

We prefer the **stream** bitrate; the **format** bitrate is the fallback, because it also counts cover art and container overhead. Code: `internal/hls/transcode.go`, `Probe`.

---

## Part 3: The bitrate ladder

A **ladder** is the set of quality levels a stream offers. Ours: **64k, 128k, 256k**.

```go
// internal/hls/levels.go
func ChooseLevels(sourceKbps int) []int  // 64k always; 128k/256k only if the original has at least that (+5%)
```

| Original | Levels made | Why |
|---|---|---|
| 96k | 64 | 128k would be bigger and no better |
| 165k (most of your songs) | 64 + 128 | 256k would waste ~1.5 GB for nothing |
| 320k | 64 + 128 + 256 | the original has the quality to keep |
| unknown | 64 + 128 | don't guess high |

The **5% slack** exists because encoders aren't exact: a file encoded "at 256k" often measures 250k.

**What it costs**, measured beforehand: all three levels for every song ≈ 2.3 GB; skipping levels above the original ≈ 0.85 GB. Real numbers from your library are in Part 9.

---

## Part 4: HLS, HTTP Live Streaming

Apple created HLS in 2009 to stream over plain HTTP, using ordinary web servers and CDNs. YouTube, Netflix, Spotify, Twitch and Hotstar all use HLS or its cousin **MPEG-DASH**. The idea:

> Cut the media into small files ("chunks" or "segments"), and give the player a text file (a **playlist**, `.m3u8`) listing them in order.

### Two kinds of playlist

**Master playlist:** "these quality levels exist". The player picks one.
```
#EXTM3U
#EXT-X-VERSION:3
#EXT-X-STREAM-INF:BANDWIDTH=70400,CODECS="mp4a.40.2"
64.m3u8
#EXT-X-STREAM-INF:BANDWIDTH=140800,CODECS="mp4a.40.2"
128.m3u8
```
`BANDWIDTH` is bits per second **including container overhead**. MPEG-TS adds about 9–10% to audio (we measured 9%), so 64k → 70,400. The player compares it with how fast chunks are actually arriving.

**Media playlist:** "this level's chunks, in order", plus the key.
```
#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-PLAYLIST-TYPE:VOD
#EXT-X-KEY:METHOD=AES-128,URI="key?t=7.1797091904.xkRW..."
#EXTINF:6.013967,
/hls/42/128/seg_00000.ts?t=7.1797091904.xkRW...
#EXTINF:5.990756,
/hls/42/128/seg_00001.ts?t=7.1797091904.xkRW...
...
#EXT-X-ENDLIST
```
| Tag | Meaning |
|---|---|
| `#EXTINF:6.01,` | the next chunk's duration in seconds |
| `#EXT-X-TARGETDURATION` | no chunk is longer than this |
| `#EXT-X-MEDIA-SEQUENCE:0` | the first chunk's number (0, 1, 2…). **This number is the IV**, see Part 5 |
| `#EXT-X-PLAYLIST-TYPE:VOD` + `#EXT-X-ENDLIST` | video on demand: the list is complete and won't grow, unlike a live stream |
| `#EXT-X-KEY` | how the following chunks are encrypted, and where to get the key |

### Adaptive bitrate (ABR)
Because every level is cut at the **same** 6-second boundaries, the player can switch levels between any two chunks: chunk 5 at 128k, chunk 6 at 64k when the train enters a tunnel. hls.js measures the download speed of each chunk and picks the highest level it can sustain. That's the whole trick behind "Netflix gets blurry instead of stopping". In Phase 5 a **data saver** switch will cap it at 64k.

### Why 6-second chunks?
- **Shorter** (2s): faster start and level switches, but 3× more requests and more container overhead.
- **Longer** (10s): fewer requests, but slower starts, slower seeking, slower reaction to a bad network.
- 6s is Apple's recommendation and a common default.

### MPEG-TS
The chunks are **MPEG Transport Stream**, a container from digital TV broadcasting (1995). Everything is cut into **188-byte packets**, each starting with the **sync byte `0x47`**, so a receiver can lock on mid-stream. That's why it suits chunks: each chunk is self-contained and can be decoded on its own. Our tests check for `0x47` every 188 bytes to prove a chunk decrypted correctly. (The modern alternative is fragmented MP4 / **CMAF**, which is a little smaller and shared with DASH. TS is simpler and universally supported, so we start there.)

---

## Part 5: Encryption, AES-128

### What we're encrypting, and with what
HLS defines `METHOD=AES-128`, which means:
- **AES**, the Advanced Encryption Standard: a **block cipher** that encrypts 16-byte blocks with a secret key. It's the most widely used cipher in the world, used by TLS, disk encryption and Wi-Fi.
- **128-bit key** (16 bytes). There are 2¹²⁸ ≈ 3.4 × 10³⁸ possible keys. Trying a trillion keys a second would take ~10¹⁹ years, so you can't guess one.
- **CBC mode** (cipher block chaining), applied to the **whole chunk file**.
- **PKCS#7 padding.**

It's **symmetric**: the same key encrypts and decrypts. So the key itself is the secret, and protecting the key is the whole game (Part 7).

### CBC mode, step by step
AES alone encrypts one 16-byte block. A chunk is ~100 KB, so a **mode** chains the blocks:

```
            IV                 C1                 C2
            │                  │                  │
 P1 ──────► ⊕ ──► AES(key) ──► C1   P2 ──► ⊕ ──► AES(key) ──► C2   P3 ──► ⊕ ──► ...
```
Each plaintext block P is XORed (⊕) with the **previous ciphertext block** before encryption. The first block has no previous block, so it's XORed with the **IV** (initialization vector).

**Why chaining matters:** without it (ECB mode), identical input blocks give identical output blocks, and patterns show straight through the encryption. The famous example is the "ECB penguin" image that's still recognisable after encryption. MPEG-TS is *full* of identical blocks: every packet starts with the same header bytes.

### The IV, and what we found out about ffmpeg
The IV must be **different for each chunk** encrypted with the same key. Otherwise two chunks that start with the same bytes (and TS chunks do) produce the same first ciphertext block, which leaks information.

HLS's rule: **if the playlist has no `IV=` attribute, the player uses the chunk's media sequence number as the IV**, written as a 16-byte big-endian number. Chunk 0 → IV `00…00`, chunk 1 → `00…01`, chunk 258 → `00…0102`.

ffmpeg can encrypt chunks itself (`-hls_key_info_file`). We tested that, decrypting its output with `openssl` to see which IV it actually used:

```
seg1 decrypted with IV=0 : 474011110042f0250001c10000ff01ff   ← valid TS header
seg1 decrypted with IV=1 : 474011110042f0250001c10000ff01fe   ← last byte wrong
```
ffmpeg wrote `IV=0x000…0` into the playlist and used it for **every** chunk. That's legal and plays fine, but it's the reused-IV pattern above. So **ffmpeg writes plain chunks, and our Go code encrypts them**, each with its sequence-number IV:

```go
// internal/hls/encrypt.go
func SequenceIV(seq uint64) []byte {          // chunk number -> 16-byte IV
	iv := make([]byte, 16)
	binary.BigEndian.PutUint64(iv[8:], seq)
	return iv
}

func EncryptChunk(key []byte, seq uint64, plain []byte) ([]byte, error) {
	block, _ := aes.NewCipher(key)
	n := 16 - len(plain)%16                                 // PKCS#7: pad with n bytes of value n
	padded := append(bytes.Clone(plain), bytes.Repeat([]byte{byte(n)}, n)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, SequenceIV(seq)).CryptBlocks(out, padded)
	return out, nil
}
```
Doing it ourselves has three more benefits:
1. **The key never touches the disk.** ffmpeg needs the key in a file; our way, it only ever exists in memory and in the database.
2. You can **see** the encryption: it's about 20 lines.
3. We can test it exactly: `TestTranscodeRealFile` decrypts every chunk with the key and chunk number and checks for valid TS packets.

### PKCS#7 padding
CBC only works on whole 16-byte blocks. PKCS#7 pads with *n* bytes, each of value *n*: 3 missing bytes → `03 03 03`. If the data is already a multiple of 16, a **whole block** of `10 10 … 10` (16 × 0x10) is added, so the last byte *always* tells the decryptor how much to remove. A wrong key or IV usually produces invalid padding, which is how `DecryptChunk` notices.

### One key per song
Each song gets its own random key from `crypto/rand`, the operating system's cryptographically secure generator. Never use `math/rand` for keys: it's predictable by design. One key per song limits damage: a leaked key unlocks one song, not the library.

---

## Part 6: The transcode command, end to end

```
musicstream transcode [--jobs N] [--redo]
```

### The ffmpeg command, flag by flag
For one song with levels 64k and 128k, Go runs:
```
ffmpeg -nostdin -hide_banner -loglevel error
       -i "D:/gaane/song.m4a"
       -vn -sn -dn
       -map_metadata -1
       -map 0:a:0 -map 0:a:0
       -c:a aac -ac 2 -ar 44100
       -b:a:0 64k -b:a:1 128k
       -f hls -hls_time 6 -hls_playlist_type vod -hls_segment_type mpegts
       -hls_segment_filename "<tmp>/plain/%v/seg_%05d.ts"
       -var_stream_map "a:0,name:64 a:1,name:128"
       "<tmp>/plain/%v/index.m3u8"
```
| Part | What it does |
|---|---|
| `-nostdin` | don't read the keyboard (ffmpeg normally listens for `q`); required when run from a program |
| `-hide_banner -loglevel error` | quiet, except real errors, which we capture and show |
| `-i file` | the input |
| `-vn -sn -dn` | no video (cover art), subtitles or data streams in the output |
| `-map_metadata -1` | drop tags (title, artist, comments); chunks don't need them |
| `-map 0:a:0` ×2 | make **two output streams** from input 0's first audio stream |
| `-c:a aac` | encode with ffmpeg's built-in AAC-LC encoder |
| `-ac 2 -ar 44100` | stereo, 44.1 kHz, so every level is consistent |
| `-b:a:0 64k -b:a:1 128k` | bitrate of output audio stream 0 and stream 1 |
| `-f hls` | the HLS muxer: write chunks plus a playlist |
| `-hls_time 6` | cut about every 6 seconds (AAC frames are ~23 ms, so cuts land close) |
| `-hls_playlist_type vod` | a finished file: list everything and end with `#EXT-X-ENDLIST` |
| `-hls_segment_filename …/%v/seg_%05d.ts` | `%v` = the stream's name (64/128), `%05d` = chunk number, padded (`seg_00007.ts`) |
| `-var_stream_map "a:0,name:64 a:1,name:128"` | "output stream a:0 is variant 64, a:1 is variant 128": one folder per level |

**Decode once, encode many.** One ffmpeg run decodes the original once and feeds both encoders, which is much cheaper than one run per level.

### The steps in Go (`hls.Transcoder.Transcode`)
```
1. ffprobe   → bitrate, duration → ChooseLevels
2. mkdir     hls/.tmp-<hash>-<random>/
3. ffmpeg    → .tmp/plain/64/{index.m3u8, seg_*.ts}, .tmp/plain/128/...
4. key       = 16 random bytes
5. for each level, for each chunk:  encrypt(key, chunk number) → .tmp/enc/<kbps>/seg_*.ts
   write the playlist with an #EXT-X-KEY line inserted before the first chunk
6. rename    .tmp/enc → hls/<content_hash>        ← the song appears all at once
7. delete    .tmp (the plain chunks)              ← plain audio never stays on disk
8. database  song_streams: key, levels, bitrate, duration, size
```

### Design decisions inside the command
- **Folder named by content hash, not song ID.** The catalog already identifies content by SHA-256. Duplicate files share one folder. If the database were rebuilt, IDs would change, but a hash always means the same audio.
- **Atomic publish (temp folder + rename).** A rename within one disk is atomic: the folder is either fully there or not there. Ctrl+C, a crash or a failed ffmpeg run can never leave half a song that the server would serve.
- **Key in the database, chunks on disk.** Two places, on purpose: copying the `hls/` folder gives you nothing playable.
- **Idempotent.** Running it again only does new songs. It also redoes songs whose folder went missing, and `--redo` redoes everything. Like `scan`, it's safe to run any time.
- **Self-cleaning.** `Clean` deletes leftover `.tmp-*` folders and folders with no key in the database, since those can never be decrypted. It only touches names that look like a hash or a temp folder, never anything else.
- **A worker pool.** `--jobs` (default: half your cores, at most 4) songs at once. It's a channel of jobs and N goroutines reading from it; a mutex guards the progress counter. The AAC encoder is mostly single-threaded per stream, so parallel songs use the CPU well.
- **Ctrl+C is safe.** `exec.CommandContext` kills ffmpeg when the context is cancelled, the temp folder is removed by `defer`, and unfinished songs are simply picked up next run.
- **Videos are skipped.** They stream as plain files behind expiring links (Part 7).

### Where the originals fit (and what `scan` does now)
**Your original files don't move**: they stay in `D:/gaane` and `D:/gaane_novideo`. `scan` still catalogs the originals, because the catalog decides *what songs exist*, and `transcode` reads the originals to make chunks. Only the encrypted copies live in the project's `hls/` folder. After a scan, `scan` now prints how many songs aren't transcoded yet, so you know to run `transcode`. Typical routine after adding music:
```
musicstream scan        # find new files
musicstream transcode   # encrypt the new songs
```
Until a song is transcoded it still plays, as a plain file through an expiring link.

### The database
```sql
CREATE TABLE song_streams (
	song_id          INTEGER PRIMARY KEY REFERENCES songs(id),
	aes_key          BLOB NOT NULL CHECK (length(aes_key) = 16),
	levels           TEXT NOT NULL,      -- "64,128"
	source_kbps      INTEGER NOT NULL,
	duration_seconds REAL NOT NULL,
	size_bytes       INTEGER NOT NULL,
	created_at       DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);
```
It's migration 5, appended to the list as Phase 1 set up.

---

## Part 7: Serving it safely

### The four requests the player makes
```
1. GET /api/songs/42/hls/master.m3u8       login cookie            → levels
2. GET /api/songs/42/hls/128.m3u8          login cookie            → chunk list with signed links
3. GET /api/songs/42/hls/key?t=…           login cookie AND token  → 16-byte key
4. GET /hls/42/128/seg_00000.ts?t=…        token only              → encrypted chunk
```

### Signed, expiring tokens (`internal/auth/mediatoken.go`)
A `<audio>` element or HLS player can't add an `Authorization` header to its requests, so the proof goes in the URL as `?t=<token>`:

```
token = <userID>.<expiry unix time>.<HMAC-SHA256(secret, "hls|songID|userID|expiry")>
        7       .1797091904        .xkRWejWkMZEHZwN8ttyYWGqA5yOK5DcpRWrRuo1mooo
```
- **HMAC** (hash-based message authentication code): only someone with the secret can make the signature. Change the user, song or expiry and the signature no longer matches. It's the same idea as the JWT signature in Phase 3a, but smaller.
- **Stateless:** checking a token is one HMAC computation, with no database lookup. That matters because a song makes ~40 chunk requests.
- **Bound to the song:** a token for song 42 fails on song 43.
- **Bound to a purpose:** an `hls` token can't open a direct `file` link.
- **Bound to the user:** the key endpoint also checks that the token's user is the one logged in. Alice's link fails for Bob.
- **Expires after an hour:** a copied link dies. Why an hour and not 5 minutes? A playlist is fetched once, when the song starts, and every chunk URL in it carries the same token. The token must outlive the song plus some pause time. If you pause for longer than that, the next chunk request fails, and the page reloads the song with fresh links from the same position (see Part 8).
- **A separate secret** (`media_token_hs256`) from the login-token secret: one key per job.

### Why chunks are public but the key isn't
- **Chunks** need only the token. They're encrypted, so they're worthless without the key, and the token makes leaked links expire. Leaving cookies out of chunk requests also means they could be served from a CDN later.
- **The key** is what turns chunks into music, so it needs everything: a **live login** (it goes through the Phase 3a middleware, so removed users get 401 and paused users 403), the **same user** as the token, and a **rate limit** of 60 keys per minute per user (one key per song played, so this is generous). It's sent with `Cache-Control: no-store` so it's never written to the browser's disk cache.

### Never serve the original of a transcoded song
`/api/songs/{id}/stream` now refuses songs that have an encrypted stream (404). Otherwise anyone could skip the encryption by asking for the original. Encrypting a song is only worth anything if the unencrypted version is unreachable.

### Videos: expiring links
`/api/songs/{id}/stream` is the stable URL the `<video>` tag is given. It **redirects** (302) to `/api/songs/{id}/file?t=<token>`, which serves the file only to that user, only with a valid login, and only for an hour.
**Honestly, this protects little:** the video is a plain MP4, and anyone logged in can save it from the network tab while the link is valid. Real protection for video means transcoding it to encrypted HLS too. That's 15–20 GB of extra disk space for your library and hours of CPU, so it's left for later.

### Paths can't be smuggled in
Chunk URLs contain a level and a file name chosen by the client, so both are checked: the level must be one the song actually has, the name must match `^seg_[0-9]{5}\.ts$`, and the folder name must match `^[0-9a-f]{64}$`. `../../plays.db` matches none of those (there's a test for it).

### Playlists are rewritten per request
The stored playlist (on disk) has placeholder URLs:
```
#EXT-X-KEY:METHOD=AES-128,URI="key"
seg_00000.ts
```
Every request rewrites them with a fresh token for *that user*: `key?t=…` and `/hls/42/128/seg_00000.ts?t=…`. That's why playlists are generated, never served as static files, and sent with `no-store`.

---

## Part 8: The browser side

### hls.js and Media Source Extensions
Chrome, Firefox and Edge can't play HLS by themselves. **hls.js** (an open-source library used by thousands of sites) does it in JavaScript:

```
fetch playlist → fetch key → fetch chunk → decrypt (WebCrypto, AES-CBC) → unpack TS
              → feed AAC frames into a MediaSource buffer → <audio> plays it
```
**Media Source Extensions (MSE)** is the browser API that lets JavaScript *feed* media data to an `<audio>`/`<video>` element piece by piece, instead of giving it a URL. The element's `src` becomes a `blob:` URL pointing at a `MediaSource` object. Decryption uses **WebCrypto** (`crypto.subtle.decrypt({name: "AES-CBC", iv})`), the browser's native, fast crypto.

We vendor the **light** build (`web/static/vendor/hls.light-1.7.5.min.js`, ~390 KB). It includes AES-128 decryption but leaves out subtitles, alternate audio tracks and DRM, which we don't use. "Vendored" means a copy lives in the repo: no CDN, so it works offline, can't be changed under us, and adds no third-party request. The version is in the file name, so the server can safely tell browsers to cache it for a year (`immutable`).

**Safari** (iPhone especially) plays HLS natively, so when hls.js can't run we set `audio.src = master.m3u8` directly and Safari does the same steps internally.

### What changed in `app.js`
- Each song row carries `data-stream="hls"` or `"file"`, decided by the server.
- `loadSource()`: for HLS songs, `new Hls({startPosition, maxBufferLength: 30})` → `attachMedia` → `loadSource(master.m3u8)`. **Resume** works through `startPosition`, so hls.js starts downloading at the right chunk instead of from 0:00. For files, nothing changes.
- `maxBufferLength: 30` was *meant* to buffer about 30 s ahead. **Correction, found in Phase 5:** on its own it doesn't. hls.js treats it as a minimum, and for low bitrates like audio it keeps buffering up to `maxMaxBufferLength` (600 s by default), so this phase actually downloaded the whole song within seconds. Phase 5 sets both values (30 s, or 15 s with data saver), and the browser test confirmed chunks now arrive steadily as the song plays. See `07-low-data-mode.md`.
- `destroyHls()` runs before switching songs, otherwise the old player keeps downloading.
- **Errors:** hls.js retries small hiccups itself and only reports `fatal` errors, which go to the same `handleMediaError` as in Phase 3a. That function asks `/api/me` (which refreshes the login, reloads a paused account, or sends a removed one to login), then reloads the song **once** from where it stopped with fresh links. This is what makes the 1-hour token invisible to you.

---

## Part 9: Real numbers from your library

The first full run (8-core machine, default `--jobs 4`), on a copy of the real database:

```
Transcoded 145 song(s), 858.7 MB, in 12m13s.   0 failed.
```
| Levels made | Songs | Why |
|---|---|---|
| 64k only | 22 | originals below ~122 kbps |
| 64k + 128k | 118 | the typical ~160 kbps AAC originals |
| 64k + 128k + 256k | 5 | 320 kbps originals |

- **Space:** 0.86 GB of chunks for 0.70 GB of originals. Making all three levels for every song would have been ~2.3 GB.
- **Speed:** about 10–13 s per song per job, so about 5 s per song overall with 4 parallel jobs, roughly **60× faster than real time**. The next runs only process new songs, so they take seconds.
- **One chunk, checked by hand:** a 64k chunk is 52,832 bytes. On its own `ffprobe` says *"Invalid data found when processing input"*. Decrypted with the key and IV = its chunk number (1), it reads `codec_name=aac, sample_rate=44100, channels=2, bit_rate=65530`.

---

## Part 10: What this does and doesn't protect, honestly

| Threat | Protected? |
|---|---|
| "Save as" / open the stream URL from the network tab | **Yes.** Only encrypted chunks; no playable file is ever sent |
| Sharing or hotlinking a URL | **Yes.** Chunk links expire in an hour and the key needs a login |
| Someone who copied the `hls/` folder | **Yes.** No keys in it |
| A removed or paused user | **Yes.** The key endpoint checks the live account on every request |
| A logged-in user who reads the key in DevTools, downloads the chunks and decrypts them with `ffmpeg`/`openssl` | **No.** The browser must have the key to play; whoever controls the browser can take it |
| Recording the sound card while it plays ("the analog hole") | **No.** Nothing can stop this, not even Netflix |

**How real DRM differs.** Spotify, Netflix and Prime use **Widevine/PlayReady/FairPlay** through the browser's EME API. The key is delivered *encrypted* by a **licence server** to a **CDM** (content decryption module): a closed, obfuscated component of the browser, or on phones a hardware secure enclave (Widevine **L1**). The decrypted media never reaches JavaScript, and in L1 it never reaches normal memory at all. That needs a licence agreement with Google, Microsoft and Apple and a paid licence server, which isn't realistic for a personal project, and even it falls to the analog hole. HLS + AES-128 is the honest, standard step below it: **"clear key" encryption**. It raises the effort from "right-click → save" to "write a script", which is the goal here.

---

## Part 11: What's next
- **Phase 5, low data:** the 64k level already exists. A "data saver" switch just caps hls.js at 64k (`hls.autoLevelCapping`), and slow connections get 64k automatically through ABR.
- **Video HLS:** the same pipeline with H.264 levels (360p/720p), when disk space allows.
- **fMP4/CMAF chunks** instead of TS: about 5% smaller, and shared with DASH.
- **Key rotation:** a new key every N chunks (`#EXT-X-KEY` can appear several times).

---

## Interview questions

**Q: What is transcoding, and how is it different from remuxing?**
A: Transcoding decodes media and encodes it again, usually to another codec or bitrate. It costs CPU and loses quality with lossy codecs (generation loss). Remuxing copies the same compressed data into a different container without decoding (`-c copy`): fast and lossless, but the bitrate can't change. I transcode because I want several bitrates for adaptive streaming.

**Q: How does HLS work?**
A: The media is cut into small chunks (6 s here) and described by playlists. A master playlist lists quality levels with their bandwidth. A media playlist per level lists the chunks in order, plus encryption info. The player downloads playlists and chunks over plain HTTP, and since all levels are cut at the same boundaries, it can switch levels between chunks based on measured throughput. That's adaptive bitrate.

**Q: Why not just make every level for every song?**
A: You can't add quality back by re-encoding. A 165k original at 256k is bigger and sounds the same or worse. I measured my library with ffprobe and only make levels at or below each original's bitrate, which cut storage from about 2.3 GB to under 1 GB.

**Q: Explain AES-128 CBC and the IV.**
A: AES encrypts 16-byte blocks with a 128-bit key. CBC XORs each block with the previous ciphertext block before encrypting, so identical plaintext blocks don't produce identical ciphertext. The first block is XORed with the IV. The IV must differ per chunk under the same key. HLS's default is the chunk's sequence number. I found ffmpeg used IV 0 for every chunk, so my Go code encrypts the chunks itself with sequence-number IVs, which also keeps the key off disk.

**Q: Where's the key, and how is it protected?**
A: One random key per song, from crypto/rand, stored only in the database. The key endpoint requires a live login, an active account, a signed token for the same user and song, and is rate-limited and never cached. The chunks on disk and the hls folder contain no keys.

**Q: How do the expiring links work?**
A: A token in the query string: user ID, expiry and an HMAC-SHA256 over purpose, song, user and expiry. Verification is one HMAC: stateless and cheap, which matters for ~40 chunk requests per song. Tokens last an hour because a playlist is fetched once per song. When one expires mid-pause, the client reloads the song from its position with fresh links.

**Q: Can a user still download a song?**
A: A determined logged-in user can. The browser has to hold the key to play, so they can extract it and decrypt the chunks. This stops casual saving, link sharing and hotlinking, not a technical user. Real DRM (Widevine via EME) moves decryption into a closed CDM or secure hardware, which needs a licence server and agreements with the platform vendors, and even that can't stop recording the audio output.

**Q: Why MPEG-TS?**
A: It's the classic HLS chunk container. It's built from 188-byte packets with a sync byte, so each chunk decodes on its own, and every HLS player supports it. Fragmented MP4 (CMAF) is the modern alternative: slightly smaller and shared with DASH.

**Q: How do you make transcoding robust?**
A: Work happens in a temp folder that is renamed into place only when every level is done, so a crash never leaves half a song. Folders are named by content hash so duplicates share one copy. The command is idempotent and cleans up leftovers and folders without keys. ffmpeg runs under `exec.CommandContext`, so Ctrl+C kills it cleanly. A worker pool processes several songs in parallel.
