# Phase 3a: A real account system

**Goal:** replace "a text file of passwords + an in-memory session map" with accounts in the database, hashed passwords, an admin role, JWT access tokens with rotating refresh tokens, and pause/remove actions that take effect immediately.

What was wrong before:

| Before | Problem |
|---|---|
| `users.txt` held passwords **in plain text** | Anyone who saw the file, a backup or a screenshot had every password. |
| Sessions in a Go `map` | A restart logged everyone out. No way to revoke a session other than waiting 24h. |
| No roles | Adding a user meant editing a file on the server. |
| One cookie, valid 24h | If it leaked, it worked for a full day. |

---

## 1. Passwords: bcrypt

```go
bcrypt.GenerateFromPassword([]byte(password), 12)   // "$2a$12$Jx5...": salt + hash in one string
bcrypt.CompareHashAndPassword(hash, []byte(attempt))
```

Why not just SHA-256 the password?
- **Speed is the enemy.** A GPU computes billions of SHA-256 hashes a second, so a leaked table of SHA-256 password hashes falls to brute force quickly. bcrypt is *deliberately slow*: cost 12 takes about 250 ms. Logging in once doesn't notice that, but an attacker making a billion guesses does.
- **Salt.** bcrypt mixes random bytes into every hash, so two users with the same password get different hashes, and precomputed "rainbow tables" are useless.
- **The cost is tunable.** As hardware gets faster, raise the cost; old hashes still verify, because the cost is stored inside the hash string.

Details:
- **The password policy** is at least 8 characters and at most 72 bytes. bcrypt silently ignores bytes past 72, so we reject longer passwords rather than pretend they count.
- **Imported short passwords** from `users.txt` are hashed anyway, with a warning, so nobody is locked out by the migration.
- **No username enumeration through timing.** For an unknown username, `Login` still runs a bcrypt check against a dummy hash. Otherwise "user doesn't exist" would answer in 1 ms and "wrong password" in 250 ms, and an attacker could list valid usernames. The error message is also identical in both cases: "Invalid username or password."

## 2. Two tokens: access and refresh

```
login ──► access_token   JWT, 15 min,  Path=/          sent with every request
      └─► refresh_token  random, 30 d, Path=/api/auth  sent only to refresh/logout
```

**Why two tokens?** It's a trade-off between security and convenience:
- A token sent with *every* request is the one most likely to leak: in logs, proxies, browser extensions or a debugging screenshot. So it should expire fast.
- Nobody wants to type a password every 15 minutes, so a second token, sent rarely and to one path only, renews the first.

**Both live in HttpOnly cookies, not localStorage.** JavaScript can't read HttpOnly cookies. If the site ever had an XSS bug, injected script could not steal the tokens. localStorage tokens are readable by any script on the page.

**SameSite=Strict** means the browser doesn't attach the cookies to requests started by another site, which blocks CSRF. Phase 2's JSON-only `Content-Type` rule is the second layer.

**`Path=/api/auth` on the refresh cookie.** The browser only sends it to the refresh and logout endpoints, so the long-lived token never travels with ordinary requests.

## 3. The JWT, built by hand (`internal/auth/jwt.go`)

A JWT is three base64url parts:

```
eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9 . eyJzdWIiOiI0MiIsIm5hbWUiOiJhbWFuIiwidmVyIjozLCJleHAiOjE3...} . 3q8f...
   {"alg":"HS256","typ":"JWT"}            {"sub":"42","name":"aman","role":"admin","ver":3,"exp":...}    HMAC-SHA256(secret, part1.part2)
```

- The payload is **readable by anyone** (it's only encoded), so it holds nothing secret: an ID, a name, a role and a version.
- The payload **can't be changed** without the server's secret, because changing it would require a new signature. That's why the server can trust `sub=42` without a database lookup. This property is what "stateless" means.
- The secret is 32 random bytes, created on first run and stored in the `app_secrets` table, so tokens stay valid across restarts.

**The classic JWT vulnerabilities, and why they don't apply:**
- **`"alg": "none"`:** some libraries accepted unsigned tokens when the header said `none`. Our verifier compares the header to *our one fixed header* before anything else; any other header is rejected.
- **Algorithm confusion** (RS256 → HS256): this is the same idea, and is impossible because we never read the algorithm from the token.
- **Timing attacks on the signature:** `hmac.Equal` compares in constant time.

`TestJWTRoundTripAndTampering` tries each of these: a changed payload, alg=none, a wrong secret, an expired token.

**Why write it by hand?** It's about 80 lines, has no configuration to get wrong, and shows exactly what a JWT is. In a larger team you'd use a well-reviewed library (`golang-jwt/jwt`) and configure it to pin the algorithm in exactly this way.

## 4. Making a "stateless" JWT revocable

This is the most interesting design problem in the phase. **A pure JWT can't be revoked.** It's valid until `exp`, because the server keeps no record of it. That's the trade-off of stateless tokens. But we need:
- *remove a user* → signed out **immediately**
- *pause a user* → can't play **immediately**
- *change password* → other devices signed out **immediately**

**The fix: a small in-memory table of live users** (`Service.users`, a `map[userID]liveUser`):

```go
type liveUser struct { username, role, status string; version int64 }
```

Each request does `VerifyJWT` (CPU only) and then **one map lookup**:

| Check | Effect |
|---|---|
| user not in the map | removed → 401 |
| `token.ver != map.version` | password changed or "sign out everywhere" → 401 |
| role and status taken **from the map, not the token** | pausing or promoting applies on the next request |

**`token_version`** is a counter on each user. Every access token carries the value from when it was issued. Bumping it (a password change, an admin reset, "sign out everywhere") invalidates **all** of that user's tokens at once, without listing them anywhere.

So we keep the main benefit of JWTs (no database query per request) and still get instant revocation. A map read costs nanoseconds.

**How this scales:** this works because there's **one server process**. With several servers behind a load balancer, each would have its own map, and an admin action on server A wouldn't reach server B. The standard fix is a shared fast store, such as Redis, holding the user versions, or a pub/sub message telling every server to update. Saying this in an interview shows you know where the design stops working.

**What the token's `role` claim is for:** it's informational only, for display and logs. Authorization always uses the live role. Otherwise a demoted admin would keep admin powers until their token expired.

## 5. Refresh token rotation and theft detection

Refresh tokens are opaque random values (256 bits). The database stores only their **SHA-256 hash**, so a leaked database contains no usable tokens. A fast hash is fine here, unlike for passwords: 256 random bits can't be guessed, so slowing down guesses buys nothing.

**Rotation:** each refresh *uses up* the token and issues a new one in the same **family** (the family is one login).

```
login        → R1 (family F)
refresh(R1)  → R2, R1 marked used
refresh(R2)  → R3, R2 marked used
refresh(R1)  → ??? R1 was already used
```

**Reuse = theft.** If a used token comes back, two parties hold copies of it: the real user and a thief. We can't tell which is which, so the **whole family is revoked** and both must log in again. The real user loses a little convenience, but the thief loses access. This is the scheme described in the OAuth 2.0 Security Best Current Practice.

**The race condition this creates:** two tabs refresh at the same moment and both send R1. The first rotates it; the second arrives 50 ms later with a "used" token, which looks exactly like theft and would log the user out of everything. Fix: a **30-second grace window**. A token reused within 30 s of rotation is treated as a race, and that request gets a new *access* token only. The browser already received the new refresh cookie from the first response. After 30 s, reuse means theft. `MarkRefreshTokenUsed` uses `UPDATE ... WHERE used_at IS NULL` and checks the affected rows, so even two requests racing *inside the database* can't both rotate.

## 6. Pause and remove

| | Can log in | Can browse | Can play / edit playlists | Data kept |
|---|---|---|---|---|
| **active** | ✓ | ✓ | ✓ | ✓ |
| **paused** | ✓ | ✓ | ✗ 403 + banner | ✓ |
| **removed** | ✗ | ✗ | ✗ | deleted |

- **Pause:** `requireActive()` guards streaming, plays, resume saving and playlist changes. Listing playlists and the library uses `requireUser()`, so browsing still works.
- **Remove:** one transaction deletes the user, their playlists (songs follow by `ON DELETE CASCADE`), play history and resume point; refresh tokens cascade too. Global play counts stay, because they describe songs, not people. Then the user leaves the in-memory map, so their next request is 401.
- **Lockout protection:** an admin can't pause, demote or delete **themselves**. That one rule guarantees at least one admin always exists, without counting admins. A paused admin also loses admin powers (`IsAdmin()` requires active). For a total lockout there's `musicstream reset-password` on the server's command line.
- **Admin endpoints answer 404 to non-admins, not 403,** so the admin area isn't even discoverable.

## 7. How the page learns about changes (your design)

The server can't push to the browser without a connection such as WebSockets or SSE, so we use the requests the page already makes:

1. **Every authenticated response carries `X-Account-Status: active|paused`.** The page remembers the status it was rendered with (`<body data-account-status>`). If a response ever carries a different value, the page reloads: a just-paused user sees the banner, and a just-resumed user gets their play buttons back.
2. **A removed user's requests get 401.** `authFetch` tries one silent refresh, which fails because their refresh tokens were deleted, and then sends them to `/login`.
3. **`<audio>` loads the stream itself,** so `authFetch` can't see its response. When the media element fires `error`, the page calls `/api/me`, which goes through `authFetch` and triggers the steps above. If the session turns out fine (the token had just expired and was refreshed), the song is retried once from where it stopped.

**The trade-off:** if the paused or removed user's tab sends no requests at all (paused music, nobody clicking), it doesn't learn until it does. While music plays, progress is saved every 5 seconds, so a playing user finds out within about 5 seconds. Real-time push (SSE) would be the next step if that ever mattered.

**Token lifetime on the client:** the page refreshes on load and then every 10 minutes, well inside the 15-minute life, and again when a hidden tab becomes visible. The login page also tries a silent refresh before showing the form. So returning after an hour lands you back in the app, not on a password prompt.

## 8. The CLI

```
musicstream add-user --admin aman      create the first admin (hidden password input via x/term)
musicstream import-users --admin-user aman   one-time: hash users.txt into the database
musicstream reset-password aman        recovery if the admin forgets
```

`import-users` is **idempotent**: existing names are skipped, so running it twice is harmless.

---

## Interview questions

**Q: Why use both an access token and a refresh token?**
A: The access token travels with every request, so it's short-lived (15 min) to limit damage if it leaks. The refresh token is long-lived but sent only to one endpoint, scoped by cookie Path, and rotated on every use. You get security and you don't have to log in every 15 minutes.

**Q: JWTs can't be revoked. How did you handle removing a user?**
A: The JWT carries the user's `token_version`. The server keeps an in-memory map of each user's live version, role and status, and checks it on every request; it's a map read, not a DB query. Removing a user deletes them from the map, and changing a password bumps the version. Both invalidate every outstanding token immediately. With several servers I'd move that map to Redis or broadcast invalidations.

**Q: What is refresh token rotation and why does it detect theft?**
A: Each refresh token works once; using it yields a new one. If an already-used token shows up again, two parties had it, so I revoke that whole login family. I added a 30-second grace window because two browser tabs refreshing at the same moment look identical to theft.

**Q: Where do you store tokens on the client, and why?**
A: In HttpOnly, SameSite=Strict cookies, never in localStorage. JavaScript can't read HttpOnly cookies, so XSS can't exfiltrate them, and SameSite plus the JSON-only API blocks CSRF.

**Q: Why bcrypt and not SHA-256 for passwords?**
A: SHA-256 is designed to be fast, which helps attackers brute-force leaked hashes. bcrypt is deliberately slow, salted and has a tunable cost. For refresh tokens I do use SHA-256: they're 256 random bits, so there's nothing to brute-force and speed doesn't matter.

**Q: How do you prevent username enumeration?**
A: The same error message for an unknown user and a wrong password, and a dummy bcrypt comparison for unknown users so the response time is the same.

**Q: What are the known JWT pitfalls?**
A: `alg: none`, algorithm confusion, missing expiry checks and non-constant-time signature comparison. My verifier pins one algorithm and header, rejects anything else before checking the signature, always checks `exp`, and uses `hmac.Equal`.

**Q: How do you avoid locking every admin out?**
A: An admin can't pause, demote or delete themselves, so there's always at least one admin. For total lockout there's a CLI `reset-password` that runs on the server itself.
