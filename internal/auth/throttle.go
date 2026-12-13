package auth

import (
	"strings"
	"sync"
	"time"
)

// LoginThrottle slows down password guessing on one account, however many
// addresses the guesses come from (password-spraying botnets use thousands).
//
// The first throttleFreeFailures wrong passwords cost nothing: people make
// typos. After that every failure makes the next try wait twice as long as
// the last one, from 10 seconds up to an hour:
//
//	failure:  1-5   6    7    8    9    10    11    ...  15+
//	wait:     0     10s  20s  40s  80s  160s  320s  ...  1h
//
// A correct password resets the count. While an account is waiting, the
// server refuses the login without checking the password, so a correct
// guess during the wait reveals nothing.
//
// Attempts still being checked count as possible failures (Begin ... Failed,
// Succeeded or Cancel). Without that, guesses sent at the same moment would
// all pass the check before any of them was recorded; past the free tries,
// only one attempt at a time gets through.
//
// It counts by the username that was typed, whether or not that account
// exists, so the answers never reveal which usernames are real. It lives in
// memory: a restart clears it, which an attacker can't trigger.
type LoginThrottle struct {
	mu          sync.Mutex
	users       map[string]throttleRecord
	lastCleanup time.Time
	now         func() time.Time
}

type throttleRecord struct {
	failures    int
	pending     int // attempts started with Begin and not finished yet
	lockedUntil time.Time
	lastFailure time.Time
}

const (
	throttleFreeFailures = 5
	throttleFirstWait    = 10 * time.Second
	throttleMaxWait      = time.Hour
	throttleForget       = 24 * time.Hour // a quiet day wipes the slate
)

// NewLoginThrottle returns an empty throttle.
func NewLoginThrottle() *LoginThrottle {
	return &LoginThrottle{users: map[string]throttleRecord{}, now: time.Now}
}

// normalizeUsername makes "Alice", " alice " and "ALICE" one account.
func normalizeUsername(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Wait is how long the account must wait before the next try (0: try now).
func (t *LoginThrottle) Wait(username string) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.users[normalizeUsername(username)]
	if !ok {
		return 0
	}
	return max(0, rec.lockedUntil.Sub(t.now()))
}

// pendingRetry is the wait while other attempts on the account are still
// being checked (a bcrypt check takes a fraction of a second).
const pendingRetry = time.Second

// Begin starts a login attempt. It returns 0 when the attempt may go ahead,
// and then the caller must end it with Failed, Succeeded or Cancel.
// Otherwise it returns how long to wait, and nothing was started.
func (t *LoginThrottle) Begin(username string) time.Duration {
	key := normalizeUsername(username)
	now := t.now()

	t.mu.Lock()
	defer t.mu.Unlock()
	rec := t.users[key]
	if !rec.lastFailure.IsZero() && now.Sub(rec.lastFailure) >= throttleForget && rec.pending == 0 {
		rec = throttleRecord{} // a day since the last failure: start over
	}
	if wait := rec.lockedUntil.Sub(now); wait > 0 {
		return wait
	}
	// Each pending attempt might turn out to be a failure.
	if rec.pending > 0 && rec.failures+rec.pending >= throttleFreeFailures {
		return pendingRetry
	}
	rec.pending++
	t.users[key] = rec
	return 0
}

// Cancel ends an attempt that was neither a right nor a wrong password
// (a server error), giving its place back.
func (t *LoginThrottle) Cancel(username string) {
	key := normalizeUsername(username)
	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.users[key]
	if !ok {
		return
	}
	rec.pending = max(0, rec.pending-1)
	if rec.pending == 0 && rec.failures == 0 {
		delete(t.users, key)
		return
	}
	t.users[key] = rec
}

// Failed records a wrong password (ending an attempt from Begin, if there
// is one) and returns the wait it starts.
func (t *LoginThrottle) Failed(username string) time.Duration {
	key := normalizeUsername(username)
	now := t.now()

	t.mu.Lock()
	defer t.mu.Unlock()
	t.cleanup(now)

	rec := t.users[key]
	if !rec.lastFailure.IsZero() && now.Sub(rec.lastFailure) >= throttleForget {
		rec = throttleRecord{pending: rec.pending} // a day since the last failure: start over
	}
	rec.pending = max(0, rec.pending-1)
	rec.failures++
	rec.lastFailure = now
	wait := backoff(rec.failures)
	rec.lockedUntil = now.Add(wait)
	t.users[key] = rec
	return wait
}

// Succeeded forgets the account's failures.
func (t *LoginThrottle) Succeeded(username string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.users, normalizeUsername(username))
}

// backoff is the wait after the n-th failure in a row.
func backoff(failures int) time.Duration {
	over := failures - throttleFreeFailures // 1 for the 6th failure
	if over <= 0 {
		return 0
	}
	wait := throttleFirstWait
	for i := 1; i < over && wait < throttleMaxWait; i++ {
		wait *= 2
	}
	return min(wait, throttleMaxWait)
}

// cleanup drops records nobody has failed on for a day, at most once an
// hour, so usernames an attacker made up don't pile up forever. The caller
// holds the lock.
func (t *LoginThrottle) cleanup(now time.Time) {
	if now.Sub(t.lastCleanup) < time.Hour {
		return
	}
	for name, rec := range t.users {
		if rec.pending == 0 && now.Sub(rec.lastFailure) >= throttleForget {
			delete(t.users, name)
		}
	}
	t.lastCleanup = now
}
