# Phase 9: Account plans (free, pro, ultra) and ads

**Goal:** learn how products like Spotify decide "who can do what": a free plan without playlists that hears ads, a pro plan with everything, an ultra plan ready for later, all enforced by the server.

| | Free | Pro | Ultra | Admin |
|---|---|---|---|---|
| Listen, search, queue | ✓ | ✓ | ✓ | ✓ |
| Playlists | 🔒 | ✓ | ✓ | ✓ |
| No ads | ✗ (an ad every 3 songs) | ✓ | ✓ | ✓ |
| Future ultra features | | | ✓ | ✓ |

Files: `internal/auth/features.go` (new), `internal/ads/` (new), `internal/server/handlers_ads.go` (new), migration 6→7, `handlers_playlists.go`, `handlers_hls.go`, `handlers_media.go`, `handlers_admin.go`, admin page, `app.js` section 7d.

---

## 1. Plan and role are different things

The existing **role** (admin/user) answers "does this person manage others?". The new **plan** (free/pro/ultra) answers "what has this account got?". Mixing them, like `if role == "admin" || role == "pro"`, falls apart as soon as an admin is also a listener, or a fourth plan appears. So they're separate columns, and one rule joins them: **an admin gets every feature, whatever their plan.**

## 2. One feature table, asked in one place

```go
var featurePlans = map[string][]string{
	FeaturePlaylists: {PlanPro, PlanUltra},
	FeatureNoAds:     {PlanPro, PlanUltra},
}
func (i Identity) Can(feature string) bool
```
- The server asks `me.Can("playlists")` (through `requireFeature`) on every playlist route. A free account calling the API directly gets **403** `{"error":"Playlists are a Pro feature"}`.
- The page gets the same answer through `<body data-features="no_ads playlists">` (and `/api/me`), and uses it only to **show** things: locks, dimmed buttons, an explanation instead of a failed request.
- **Adding an ultra-only feature** later is one line in the table plus the `Can` check where the feature lives. Nothing else changes.

This is called **entitlements** (or feature flags tied to billing). Checking features, not plan names, is the key idea: code never says `if plan == "pro"`, so plans can be reshuffled without touching it.

**Applies instantly:** the plan sits in the same in-memory "live user" table as role and status, so an admin's change takes effect on the user's very next request, without logging them out. (The page's locks catch up on the next reload; the server is already right.)

**Nobody loses anything:** the migration makes every existing account **pro**, and new accounts start **free**. A downgrade hides playlists but never deletes them; upgrading brings them back.

## 3. Ads, enforced by the server

### The three ways considered
| Approach | How | Weakness |
|---|---|---|
| Page-only | the player inserts an ad every 3 songs | one line of JavaScript removes it |
| **Server gate (chosen)** | the server refuses the next song until an ad was heard | a script can still "listen" to the ad, but it has to wait the full length |
| Server-side ad insertion (SSAI) | splice the ad into the song's HLS playlist (what YouTube does) | ads must be transcoded for every quality level; seeking and the progress bar get complicated |

### How the gate works
1. Every time a free listener **starts** a song, the server counts it. Starting means fetching the song's AES key (HLS) or its file. Fetching the same song again (seeking, changing quality, a fresh link after an hour) doesn't count: the gate keeps a **set** of song IDs, not a number.
2. After 3 distinct songs, the 4th song's key or file is refused: **403** `{"error":"ad_due"}`.
3. The page asks `/api/ads/status` before each song. If an ad is due, it calls `POST /api/ads/next`, which picks an ad (never the same one twice in a row), **records when it was handed out**, and returns a signed, expiring URL for it.
4. The ad plays in its own `<audio>`. No seeking, no Next, no Previous. The song elements are even paused automatically if anything tries to play them. The title shows "Ad · 0:12" counting down.
5. When it ends, the page calls `POST /api/ads/done`. The server accepts that only if **at least the ad's length minus 2 seconds** has passed since step 3. Then the count starts again, and the song plays.

**Why the timing check matters:** without it, a script could call `next` then `done` instantly and never hear anything. With it, skipping the ad means waiting as long as the ad, and at that point you've lost nothing by just listening.

**Backstop:** if the page misses the check (a song restored paused at page load and then played), the song request fails with `ad_due`. The existing "media error" path asks the server, plays the ad, then reloads the song where it was.

### Choices and trade-offs
- **The counter lives in memory.** A server restart gives free listeners a few free songs. That's acceptable, and it avoids writing to the database on every song.
- **No ad files means no ads.** The folder is optional, and the server logs "free accounts listen without ads".
- **Ad length comes from ffprobe** at startup, the same tool the transcoder uses. A file it can't read is skipped with a warning; it never stops the server.
- **Admins are never gated**, and neither are paused accounts' checks (they can't play anyway).

## 4. Bugs found while building
- **An admin couldn't change their own plan.** The admin API refused *any* change to yourself, to stop admins pausing or demoting themselves. Changing your own plan is harmless (admins get everything anyway), so only status and role changes are refused now.
- **`Can` and pausing.** The first version made a paused account "have" no features, which would have turned a paused pro user's playlist list into a 403. Pausing was already handled by `requireActive`, so `Can` now only answers "what does this plan include".
- **The title said "Ad · 0:04" after the ad.** Clearing the ad's `<audio>` fires a late `timeupdate`, which repainted the ad label over the next song's title. The ad's painters now ignore events once the ad is over. The browser check caught it, and now checks the title too.
- **Next during an ad would have lost a queued song.** `playFromQueue` removes the song from the queue before `playTrack` refuses it. Next and Previous now stop at the top during an ad.

## 5. Testing
- `store`: an existing account becomes pro on migration; `SetUserPlan`; the database refuses an unknown plan.
- `auth`: the feature table for every plan, admin and paused combinations; a plan change shows up on an access token issued before it; unknown plans refused.
- `ads`: loading (audio only, file-name order, a missing folder, an unreadable file); the gate (3 songs, the same song again, too soon, done twice, users separate); no ad twice in a row.
- `server`: free users get 403 on every playlist route without logging in again, and playlists return after an upgrade; admin on free keeps everything; `/api/me`; admin create and PATCH with plans; the whole ad cycle (3 songs, 403 ad_due, next, the ad file, done too soon 409, done 204, song plays); pro never gated; admin on free never gated; ads off without files; another user can't use your ad link.
- CLI: `--plan`, the default free, imported users become pro.
- Browser (free user `fan`, a 4-second ad): playlists locked, and clicking them explains without any request; 3 songs play, the 4th starts with an ad; Next and play can't skip it; the song plays afterwards with its title back; no CSP violations, no JS errors. The 33 existing checks still pass for the pro user.

---

## Interview questions

**Q: How would you add paid plans to an app?**
A: Keep plan and role separate. Map features to plans in one table and ask `can(user, feature)` everywhere, never `plan == "pro"`. Enforce on the server and use the same answer in the UI only for display. Put the plan in the cached user identity so a change applies on the next request.

**Q: Why check features instead of plan names?**
A: Plans change for business reasons: a new tier, a promotion, moving a feature from pro to free. With a feature table, that's a data change in one place, not a hunt through every `if`.

**Q: How do you make sure a free user actually hears the ad?**
A: The server gates the next song, not the page. It counts distinct songs started, refuses the 4th until an ad is "done", and only accepts "done" once the ad's real length has passed since it was handed out. Removing the ad from the page just stops the music.

**Q: What can a determined user still do?**
A: Script the same calls with real waits: they still spend the ad's length waiting, so nothing is gained. Restarting the server would reset the counter, but users can't do that. A stronger version is server-side ad insertion into the HLS stream, at the cost of transcoding the ads and complicating seeking.

**Q: Why count distinct songs and not requests?**
A: A single song makes many requests: playlist refreshes, quality switches, seeks, a fresh link after an hour. Counting requests would charge an ad for a seek. A per-user set of song IDs since the last ad counts what the user actually experiences.

**Q: What happens to a pro user's playlists when they downgrade?**
A: Nothing is deleted. The routes answer 403 while they're free, and everything comes back on upgrade, which is what you'd want before asking someone to pay again.
