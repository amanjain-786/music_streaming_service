# Phase 8: Login and transport hardening

**Goal:** make the app harder to attack now that it's reachable from the internet through a Cloudflare tunnel, before adding paid plans.

| Before | After |
|---|---|
| Wrong passwords limited only per address (and behind the tunnel every visitor has the same address) | Also limited **per username**: 5 free tries, then a wait that doubles from **10 s up to 1 hour** |
| The server accepted connections from any device on the Wi-Fi, over plain HTTP | It listens on **127.0.0.1** only by default; the tunnel still works |
| No browser security headers | A strict **Content-Security-Policy**, plus anti-framing, `nosniff`, Referrer-Policy, Permissions-Policy and COOP on every response |

Files: `internal/auth/throttle.go` (new), `internal/server/headers.go` (new), `handlers_auth.go`, `config.go`, `web/static/404.css` and `404.js` (moved out of the template).

---

## 1. Backoff per username

### Why per username
The existing limiter allows 40 login attempts per minute **per address**. That stops one machine hammering the login, but it misses two things:
- **Password spraying.** Botnets try a few passwords from each of thousands of addresses, so no single address hits the limit.
- **The tunnel.** cloudflared connects to the server from `127.0.0.1`, so every visitor shares one bucket. (Using Cloudflare's `CF-Connecting-IP` header would fix that; we decided not to for now.)

Counting per **username** catches both: however many addresses the guesses come from, they all hit the same account.

### The schedule
```
failure:  1-5   6    7    8    9    10    11    12    13     14     15+
wait:     0     10s  20s  40s  80s  160s  320s  640s  1280s  2560s  1h
```
- The first 5 are free: people make typos.
- `wait = min(10s × 2^(n−6), 1h)`. This is **exponential backoff**, the same idea as retrying a failing network call.
- A correct password resets the count. A day with no failures forgets the account.

**What it does to an attacker:** after the first 15 tries, one guess per hour is 24 a day. A password from the top 10,000 list would take more than a year to find; a decent password, never.

### Details that matter
- **The password isn't checked while the account waits.** The answer is 429 before bcrypt runs. If it were checked, a *correct* guess during the wait could still be detected (a different answer, or a different response time), and the wait would protect nothing.
- **Guesses sent at the same moment.** The first version checked "is this account waiting?" and only recorded the failure after the password check (bcrypt, a fraction of a second). 40 guesses fired in parallel all passed the check before any was recorded, so right after each 1-hour wait an attacker got 40 guesses, not 1. This is a classic **check-then-act race** (TOCTOU: time of check to time of use). The fix: `Begin` counts the attempt as **pending** under the same lock as the check, and pending attempts count as possible failures. Past the free tries, only one attempt at a time gets through; the others get a 1-second `Retry-After`. Every attempt ends with `Failed`, `Succeeded` or `Cancel` (a server error), and a `defer` makes sure it ends even if something panics, so an account can never get stuck as "pending". Found in the final review and fixed test-first.
- **Unknown usernames are treated exactly like real ones.** The throttle counts the *typed* name, whether the account exists or not, so the 401/429 pattern never reveals which usernames exist. Together with the existing `dummyHash` (a bcrypt check even for unknown users, so the timing matches), there is no way to probe for usernames. A test checks this.
- **One spelling, one account:** `Alice`, ` alice ` and `ALICE` count together.
- **`Retry-After`** tells the client how many seconds to wait. The page says "Try again in 10 seconds" or "in 60 minutes".
- **Memory, not the database.** A restart clears the waits, but an attacker can't restart the server. A cleanup at most once an hour drops records older than a day, and the per-address limit caps how fast made-up usernames can be added.

### The trade-off (accepted)
Anyone who knows a username can keep that account waiting: about one wrong try an hour keeps it at the 1-hour wait. This is the price of any per-account limit; the alternative, a **hard lock** until an admin unlocks it, is worse, because it hands attackers a lockout button. The real fixes come later:
- **2FA**, so a password alone isn't enough and waits can be gentler;
- **Cloudflare Access**, so bots never reach the login page;
- **per-address plus per-account together**, using the visitor's real address from `CF-Connecting-IP`.

### A test bug found on the way
Changing the old per-address test to use a new username on every try made it take 37 s and fail. The dummy bcrypt hash for unknown users was created at full cost (about 0.25 s) *before* the tests switched bcrypt to its fast setting. Each try was slow, the bucket refilled during the test, and it never ran out. `UseFastHashingForTests` now remakes the dummy hash too.

## 2. Listen on 127.0.0.1

`":8080"` means "every network interface": the Wi-Fi card included, so anyone on the same network (a hostel, an office, a café) could reach the server over **plain HTTP**, where passwords and cookies travel unencrypted. `127.0.0.1:8080` means only this computer. cloudflared runs on this computer, so the tunnel works the same, and the phone gets HTTPS from Cloudflare.

The default in `config.go`, `config.example.json`, the README and the local `config.json` all changed.

## 3. Security headers

One middleware, `securityHeaders`, sets these on **every** response, including redirects, 404s and errors, before any handler runs:

| Header | What it stops |
|---|---|
| `Content-Security-Policy` | Injected scripts. Only files from this server may run; **inline `<script>` and `<style>` are blocked**, so even if a song title or user name ever slipped through as HTML, its script wouldn't run. |
| `frame-ancestors 'none'` (in the CSP) + `X-Frame-Options: DENY` | **Clickjacking:** another site showing the app in an invisible frame and tricking you into clicking "delete". The second header is for old browsers. |
| `X-Content-Type-Options: nosniff` | The browser "guessing" that a file is HTML or JavaScript when the server said it isn't. |
| `Referrer-Policy: same-origin` | Page and song URLs leaking to other sites when you click a link. |
| `Permissions-Policy` | Pages using the camera, microphone, location or payments; the app needs none of them. |
| `Cross-Origin-Opener-Policy: same-origin` | A page that opened the app (or that the app opened) reaching into its window. |

The policy, piece by piece:
```
default-src 'self'                      anything not listed: this server only
script-src 'self'; style-src 'self'     files only, no inline code
img-src 'self' data:                    covers, icons
media-src 'self' blob:                  hls.js plays through Media Source, a blob: URL
worker-src 'self' blob:                 hls.js parses chunks in a blob: worker
connect-src 'self'                      fetch/XHR only to this server
object-src 'none'; base-uri 'none'      no plugins, no <base> tricks
form-action 'self'                      forms only post here (login, logout)
frame-ancestors 'none'                  nobody may frame the app
```

**What had to change:** the 404 page had an inline `<style>` and `<script>`. They moved into `static/404.css` and `static/404.js`. Setting styles from JavaScript (`element.style.x = …`) is still allowed; only inline `<style>` blocks and `style=""` attributes are blocked.

**How it was checked:** the browser test listens for `securitypolicyviolation` events while it plays an HLS song, opens the Now playing screen, plays a video and visits the 404 page. There were zero violations.

## 4. Testing
- `auth`: the schedule from failure 1 to 16, the countdown, reset on success, letter case and spaces, forgetting after a day (with a fake clock), parallel attempts counted as pending, and one-at-a-time after the free tries.
- `server`: 5×401 then 429 with `Retry-After: 10`; the correct password during the wait still gives 429 and no cookie; other users unaffected; an unknown username behaves identically; the per-address limit still works; every header on a page, a static file, a 404 and an API error; no inline code in the 404.
- `config`: the default address is `127.0.0.1:8080`.
- Browser: 33 checks, including no CSP violations.

---

## Interview questions

**Q: How do you stop password guessing?**
A: Two limits. One per address (40 a minute), which stops a single machine. One per username, which stops botnets spreading guesses over many addresses: 5 free tries, then a wait that doubles from 10 seconds to an hour. While an account waits, the password isn't even checked, so a correct guess reveals nothing.

**Q: Your limiter checks, then records. What's wrong with that?**
A: It's a check-then-act race. Requests sent at the same moment all pass the check before any failure is recorded. I made the check also reserve a "pending" slot under the same lock, and count pending attempts as possible failures, so past the free tries only one runs at a time. A `defer` guarantees every reserved slot is released.

**Q: Why not lock the account after 10 failures?**
A: Then anyone who knows a username can lock its owner out, including the admin. A growing delay makes guessing useless while the real user is only slowed down. The remaining risk, someone keeping an account waiting, is solved properly by 2FA or a gate like Cloudflare Access.

**Q: How do you avoid revealing which usernames exist?**
A: The same answers for real and fake usernames (the throttle counts typed names), and the same timing (a bcrypt check against a dummy hash when the user doesn't exist).

**Q: What does a Content-Security-Policy protect against, and what did it cost?**
A: It tells the browser which sources may run scripts, load styles, media and so on. With no inline scripts allowed, an XSS bug can't run injected code. The cost was moving the 404 page's inline CSS and JS into files, and allowing `blob:` for hls.js's Media Source and worker.

**Q: Why listen on 127.0.0.1?**
A: `:8080` binds every interface, so anyone on the same Wi-Fi could reach the server over plain HTTP. The tunnel runs on the same machine, so binding to loopback loses nothing and removes that whole path.

**Q: Why keep the throttle in memory?**
A: It only needs to survive as long as an attack, and an attacker can't restart the server. Memory is simpler and faster, with no table or cleanup job. If the app ran on several servers, it would move to a shared store like Redis.
