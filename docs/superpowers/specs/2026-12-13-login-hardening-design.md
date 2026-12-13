# Login and transport hardening: design

**Size:** a small change (one phase).

## Why
The app is reachable from the internet through a Cloudflare quick tunnel. The user wants it harder to attack before adding paid plans. It goes on their resume, so each choice should be easy to explain.

## Goals
1. **Login backoff per username.** Count failed logins for each username. The first 5 are free (typos). After that, each further failure makes the next try wait **10 s, 20 s, 40 s, 80 s…**, doubling up to **1 hour**. A correct password resets the count.
2. **Listen on this computer only.** `listen_address` defaults to `127.0.0.1:8080`, and the user's own `config.json` is changed too. The tunnel connects locally, so it keeps working.
3. **Security headers** on every response: a strict Content-Security-Policy, `frame-ancestors 'none'`, `nosniff`, Referrer-Policy, Permissions-Policy and Cross-Origin-Opener-Policy.

## Non-goals
- No use of Cloudflare's `CF-Connecting-IP` header (decided: not needed).
- No hard account lock, no 2FA, no Cloudflare Access (later ideas).
- The per-address limit (40 per minute) stays as it is (decided).

## Approaches considered (backoff)
- **(a) Growing delay (chosen):** guessing becomes useless, and a targeted user is delayed, not locked out until an admin acts.
- (b) Hard lock after N failures: stronger, but anyone who knows a username can lock it, including the admin's.

## Design
- **Where it lives:** `auth.LoginThrottle`, an in-memory map from the *submitted* username (lowercased) to `{failures, lockedUntil, lastFailure}`, guarded by a mutex. The time source is injectable for tests.
- **Every username is treated the same**, whether the account exists or not, so the responses don't reveal which usernames exist.
- **While a username is waiting,** the login answers **429** with `Retry-After` and "Too many failed sign-ins for this account. Try again in N minutes." The password is **not checked** (no bcrypt run), so a correct guess during the wait can't be detected and doesn't count.
- **Schedule:** the wait after failure *n* (n > 5) is `min(10 s × 2^(n−6), 1 h)`.
- **Forgetting:** a record is dropped 24 h after its last failure. The map is cleaned on use, like the existing `RateLimiter`.
- **Memory:** it is bounded in practice by the per-address limit (40 tries per minute means at most about 58,000 usernames a day).
- **Kept in memory, not the database:** a restart clears the waits. An attacker can't restart the server, and the 24-hour memory doesn't need to survive restarts.
- **Order in `handleLogin`:** the per-address limit, then parse the form, then the throttle check, then the password check, then record the failure or success.
- **Headers:** a middleware wraps the whole handler:
  ```
  Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:;
    media-src 'self' blob:; worker-src 'self' blob:; connect-src 'self'; object-src 'none';
    base-uri 'none'; form-action 'self'; frame-ancestors 'none'
  X-Content-Type-Options: nosniff
  Referrer-Policy: same-origin
  Permissions-Policy: camera=(), microphone=(), geolocation=(), payment=()
  Cross-Origin-Opener-Policy: same-origin
  X-Frame-Options: DENY
  ```
  `blob:` is for hls.js (Media Source and its worker). The inline `<style>` and `<script>` in `404.html` move to `static/404.css` and `static/404.js`. JavaScript that sets styles through `element.style` stays allowed under CSP.

## Known limitation (documented, accepted)
Someone who knows a username can keep it waiting (one wrong try per hour after the first 15). Fixes for later: 2FA, Cloudflare Access, or the `CF-Connecting-IP` header.

## Left to the builder
Exact wording of messages, and the learnings doc number (10).
