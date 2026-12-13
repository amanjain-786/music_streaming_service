# Account plans (free, pro, ultra): design

**Size:** a project (one phase).

## Why
The user is curious how products like Spotify gate features by plan. It goes on their resume, so the interesting part is a **single, server-enforced** answer to "can this account do X?", not hidden buttons. Ads are the showcase: the server, not the page, makes sure a free listener actually hears them.

## Goals
1. Each account has a **plan**: `free`, `pro` or `ultra`. The existing **role** (admin/user) stays separate: admins manage people and get every feature whatever their plan.
2. **Free:** listen, search, queue (as today), but **no playlists**, and **an ad after every 3 songs**.
3. **Pro:** exactly today's app, no ads.
4. **Ultra:** same as pro for now; the feature list is ready for ultra-only features later.
5. Admins set a user's plan on the admin page (and `add-user --plan`). A change applies instantly, like role changes today.

## Non-goals
- No payments or self-service upgrade (the admin sets plans). The upsell text just says "Pro feature".
- No real ad network: ads are audio files the admin puts in an `ads` folder (e.g. home-made "Upgrade to Pro!" clips).
- No ultra-only features yet.
- Ads only between songs, not inside videos' own playback beyond the same every-3 rule.

## Anti-goals
- A feature check that only exists in the page (a direct API call must be refused).
- An ad that is skipped just by editing JavaScript.
- A downgrade that deletes someone's playlists.

## Approaches considered (ads enforcement)
- **(a) Server gate on the next song (chosen):** the server counts songs a free user starts; on the 4th it refuses the song's key/file with `ad_due` until an ad has been "heard". Real enforcement, and a good interview story.
- (b) Page-only ads: the player inserts an ad every 3 songs. Simple, but one line of JavaScript removes it.
- (c) Splice ads into the HLS playlist server-side (like YouTube's SSAI). Strongest, but needs ads transcoded per quality level and breaks seeking; too big for now.

## Design
### Plans and features
- `users.plan TEXT NOT NULL DEFAULT 'free' CHECK (plan IN ('free','pro','ultra'))`. The migration sets **existing accounts to `pro`**, so nobody loses anything; new accounts default to `free`.
- One table in `auth`: feature → plans allowed.
  - `playlists`: pro, ultra
  - `no_ads`: pro, ultra
- `Identity` gains `Plan` and `Can(feature) bool` (true for an active admin, else the table). The `live` user cache carries the plan, so changes apply on the next request.
- `/api/me` returns `plan` and `features` (the list `Can` allows), so the page uses the same table.

### Playlists for free accounts
- Every `/api/playlists*` route answers **403** `{"error":"Playlists are a Pro feature"}` without `Can("playlists")`.
- The page shows the playlist controls (sidebar list, "add to playlist", "save queue as playlist") with a lock and "Pro feature"; clicking explains instead of failing.
- Playlists made before a downgrade stay in the database and come back on upgrade.

### Ads
- Config `ads_dir` (default `ads` next to `config.json`, git-ignored). On startup the server lists the audio files there and reads each one's length with ffprobe. No files → ads are off (logged), free accounts just listen.
- **Counting:** in memory per user, the server counts *distinct songs started* since the last ad: a song counts when its HLS key or its `/file` is first fetched. Re-fetching the same song (quality change, seek, token refresh) doesn't count.
- **The gate:** when a free user has started 3 songs and asks for a 4th's key or file, the server answers **403** with `{"error":"ad_due"}`. Admins and `no_ads` plans are never gated.
- **Playing the ad:** the page calls `POST /api/ads/next` → `{id, title, duration, url}` (a token-signed file URL for that ad). It plays it in the normal player with no seek or skip, showing "Ad · 0:12". When it ends, the page calls `POST /api/ads/done`. The server accepts that only if at least the ad's length (minus 2 s slack) has passed since `next` was issued; then the count resets and the page retries the song.
- Pausing during an ad is allowed; the ad just takes longer. Leaving and coming back keeps the ad due.
- The counter lives in memory: a restart forgets it (a few free songs, accepted).

### Admin and CLI
- The admin page's user table gets a plan dropdown (PATCH `/api/admin/users/{id}` with `plan`).
- `add-user --plan free|pro|ultra` (default `free`; `--admin` accounts get everything anyway).

## Constraints
- Go standard library, SQLite migration in `internal/store/migrate.go`, same JSON error style as today.
- CSP from the last phase: ad files are served from this server (`media-src 'self'`).
- Existing tests keep passing; existing accounts behave exactly as today (they become pro).

## Left to the builder
Exact wording, the lock icon, how the page retries the song after an ad, ad order (shuffle without repeating the last one), and the learnings doc number (11).
