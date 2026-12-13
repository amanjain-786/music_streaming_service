# Music Streamer

A local Go music and video library backed by SQLite. The server reads its library from the persistent catalog; media folders are scanned only when the catalog command is run.

## Requirements

- Go 1.27 or newer
- Windows paths are supported by the current configuration; Go's path handling also supports other operating systems
- Media folders readable by the account running the commands
- [ffmpeg](https://ffmpeg.org/) (with ffprobe) for the `transcode` command, e.g. `winget install Gyan.FFmpeg`

## Configuration

Copy `config.example.json` to `config.json`, then replace the placeholder media folders with your own paths:

```json
{
  "media_roots": ["C:/Path/To/Music", "C:/Path/To/Videos"],
  "database_path": "plays.db",
  "credentials_file": "users.txt",
  "listen_address": "127.0.0.1:8080",
  "hls_dir": "hls",
  "ffmpeg_path": "ffmpeg",
  "ffprobe_path": "ffprobe"
}
```

`config.json` is ignored by Git, while `config.example.json` contains only placeholders and is safe to commit. Paths may be absolute or relative to `config.json`. The config is shared by the server and catalog scanner. Keep the database private: it holds accounts (bcrypt password hashes) and the key that signs login tokens.

`credentials_file` is only read by the one-time `import-users` command (see below). Accounts live in the database.

`listen_address` defaults to `127.0.0.1:8080`: only this computer can connect. To reach it from a phone, use a tunnel such as `cloudflared tunnel --url http://localhost:8080` (HTTPS, and nothing opened on your network). Set it to `:8080` only if you really want every device on your Wi-Fi to reach it over plain HTTP.

`hls_dir` is where `transcode` writes encrypted song chunks (default: `hls` next to `config.json`, ignored by Git). `ffmpeg_path` and `ffprobe_path` can be bare names found on `PATH` or full paths.

## Commands

Run commands from this project directory.

### Accounts

Create the first admin before starting the server. You're asked for the password twice; typing is hidden. Flags go before the name.

```powershell
go run ./cmd/musicstream add-user --admin aman
go run ./cmd/musicstream add-user guest            # a regular user, on the free plan
go run ./cmd/musicstream add-user --plan pro sam   # a regular user on pro
```

**Plans.** Every account is on a plan: `free` (no playlists, an ad every 3 songs), `pro` (everything) or `ultra` (pro, plus future extras). Admins get everything whatever their plan. Change plans on the admin page. Accounts that existed before plans became pro. Ads are audio files in `ads_dir` (default `ads` next to `config.json`); with no files, free accounts just listen.

Coming from the old plain-text `users.txt`? Import it once, choosing who becomes admin, then delete the file. Passwords are stored as bcrypt hashes; running it again skips existing users.

```powershell
go run ./cmd/musicstream import-users --admin-user aman
go run ./cmd/musicstream import-users --file path\to\users.txt
```

Forgot the admin password? Stop the server, then:

```powershell
go run ./cmd/musicstream reset-password aman
```

Everything else happens in the app. Every user can change their password and sign out on all devices from **Account** in the menu. Admins also get **Manage users**, where they can:

- add users;
- **pause** someone: they can sign in and browse but not play;
- **remove** someone: deletes their playlists, queue and history and signs them out on their next request;
- reset someone's password;
- promote someone to admin, or demote them.

An admin can't pause, demote or remove themselves, so at least one admin always remains.

### Library and server

Build the catalog before the first server start:

```powershell
go run ./cmd/musicstream scan
```

Start the web server:

```powershell
go run ./cmd/musicstream server
```

The server is also the default command:

```powershell
go run ./cmd/musicstream
```

Use a different config file with any command:

```powershell
go run ./cmd/musicstream scan --config path\to\config.json
go run ./cmd/musicstream server --config path\to\config.json
```

Reset play counts, saved playback positions, and remove old path-based play tables while preserving the catalog:

```powershell
go run ./cmd/musicstream reset-play-data --yes
```

The scan command is safe to run repeatedly and can be scheduled independently. It recursively discovers supported audio and video files. It hashes new files and files whose size or modification time changed; unchanged files are not reread. Files with identical SHA-256 content share a row in `songs`, while each distinct path has its own unique row in `media_locations`. Each scan prints duplicate file paths with the first matching catalog path and content hash. A completed scan marks missing paths unavailable instead of deleting them. If a configured root cannot be scanned, that root's catalog state is left unchanged and the command reports an error.

The server does not scan folders at startup or for each page request. Its library view contains songs with at least one available catalog location. Run `go run ./cmd/musicstream scan` after adding, removing, moving, or changing files.

### Encrypted streaming

After a scan, transcode the new songs so they stream as encrypted HLS:

```powershell
go run ./cmd/musicstream transcode              # only songs not done yet; safe to stop with Ctrl+C
go run ./cmd/musicstream transcode --jobs 2     # fewer songs at once (default: half the CPU cores, max 4)
go run ./cmd/musicstream transcode --redo       # transcode everything again
```

Each song becomes AAC at 64k, 128k and 256k, keeping only levels at or below the original's bitrate. Each level is cut into 6-second MPEG-TS chunks, and every chunk is encrypted with AES-128 using a random key per song. Chunks go in `hls_dir/<content hash>/<kbps>/`; keys are stored only in the database. The original files are not moved or changed; `scan` keeps cataloging them and reports how many songs still need transcoding.

The browser plays transcoded songs with hls.js. It gets a key only while logged in and active, and chunk and key links carry a signed token that expires after an hour. The original file of a transcoded song is never served. Videos, and songs not transcoded yet, stream as plain files through an expiring link. See `learnings/04-transcoding-and-hls.md` for the full design and its limits.

## Catalog schema

- `songs.id` is the stable internal song ID.
- `songs.content_hash` is a unique SHA-256 hash of the file bytes. Re-encoded copies are different catalog songs even if they represent the same recording.
- `media_locations.file_path` is unique. Multiple locations with identical contents point to the same song ID.
- Unavailable locations and their song IDs are retained so future playlists and queues can continue to reference stable IDs.

Play counts and resume positions are keyed by stable song ID: `song_play_counts` stores global totals, `user_song_plays` stores each user's totals, and `user_playback_state` stores each user's last song and position. The reset command clears these records and drops the old path-based `plays`, `user_plays`, and `playback_state` tables. Normal server and scan startup do not migrate or clear play data. New timestamps use SQLite's `CURRENT_TIMESTAMP` format.

## Queue and playlists

Each user's queue ("up next") is saved on the server, so it survives a reload and shows up on their other devices; switching back to a tab picks up changes made elsewhere. The page saves the whole list (`PUT /api/queue`) shortly after each change. **Save** in the queue panel turns the playing song plus the queue into a new playlist with the name you give it.

## Playing

- A play counts after **15 seconds of listening** (or the whole song, if it's shorter). Seeking ahead doesn't count as listening.
- **Recently played** at the top shows your last 10 songs. **Most played** is an automatic playlist at the top of the playlist menu: your top 25 songs by play count.
- **Sort** the library by newest first or by name (A–Z, Z–A). Search, filter and sort also decide what Next and Previous play.
- **Shuffle** plays every visible song once in random order; Previous goes back through what shuffle played. **Repeat** cycles off → all → one. Both are remembered per device.
- A song that won't load is skipped with a message; after 3 failures in a row playback stops.
- A **visualizer** draws faint waves behind the player bar that move with the song (audio only; it can be turned off in the menu and follows the OS "reduce motion" setting).
- **Keyboard:** Space/K play-pause, ←/→ seek 5 s (Shift: 30 s), N/P next/previous, ↑/↓ volume, M mute, S shuffle, R repeat, / search, Q queue, ? the full list.

Ideas for later are in `FUTURE_IDEAS.md`.

## Low-data mode

**Data saver** in the menu holds songs at 64 kbps (about 0.5 MB a minute). It's a per-device setting, kept in the browser, and turns on by itself when the browser reports a "save data" preference or a 2G connection. Without it, hls.js picks the quality from the measured connection speed. A badge next to the title shows the current quality, and the menu shows how much has been streamed this session. The player buffers 30 s ahead (15 s with data saver).

Pages, JSON and playlists are gzipped. Static files are compressed once at startup and linked by content hash (`/static/app.js?v=<hash>`), so browsers cache them until they change. Media is never gzipped because it's already compressed. See `learnings/07-low-data-mode.md`.

## How sign-in works

Signing in sets two HttpOnly, SameSite=Strict cookies, so page scripts can never read them:

- **Access token:** a JWT signed with HMAC-SHA256, valid for 15 minutes, sent with every request. The server checks the signature without a database query. It also checks an in-memory table of users, so a removed user, a password change or "sign out everywhere" takes effect on the very next request.
- **Refresh token:** a random 256-bit value, valid for 30 days, sent only to `/api/auth/*`. Only its SHA-256 hash is stored. Each use replaces it with a new one (rotation). If a replaced token is used again later, the whole login is revoked, because that means a copy was stolen.

Every authenticated response carries `X-Account-Status: active|paused`. The page reloads when this changes, so pausing or resuming someone shows up on their next request. See `learnings/03-authentication.md` for the full design.

## Project layout

```
cmd/musicstream/     command-line entry point: server, scan, transcode, accounts
internal/config/     loads and validates config.json
internal/catalog/    scans media folders into the songs / media_locations tables
internal/store/      opens SQLite, runs schema migrations, all app queries
internal/auth/       accounts, passwords, JWT access + refresh tokens, media link tokens, middleware
internal/hls/        ffprobe/ffmpeg transcoding, AES-128 chunk encryption, HLS playlists
internal/server/     HTTP routes, handlers and page rendering
web/templates/       HTML templates (index, login)
web/static/          CSS, JavaScript and icons
learnings/           notes explaining how and why things are built
```

Templates and static files are embedded into the binary with `//go:embed`, so the server can be started from any folder. Build a single executable with:

```powershell
go build -o musicstream.exe ./cmd/musicstream
```

The database schema is versioned with SQLite's `PRAGMA user_version`. On startup, every command applies any missing migrations from `internal/store/migrate.go`, each in its own transaction. A database written by a newer build is refused rather than misread.

Press Ctrl+C to stop the server; it finishes requests in flight before exiting.

## Development checks

```powershell
go vet ./...
go test ./...
go build ./...
```
