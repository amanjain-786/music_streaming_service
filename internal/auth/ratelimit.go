package auth

import (
	"net"
	"sync"
	"time"
)

// RateLimiter is a token bucket per client IP. Each IP starts with `limit`
// tokens; every attempt spends one, and tokens refill steadily at
// limit-per-window. When the bucket is empty the attempt is refused and the
// caller is told how long until the next token arrives.
type RateLimiter struct {
	mu          sync.Mutex
	limit       float64
	window      time.Duration
	clients     map[string]bucket
	lastCleanup time.Time
	now         func() time.Time
}

type bucket struct {
	tokens    float64
	updatedAt time.Time
}

// NewRateLimiter allows `limit` attempts per `window` for each client IP.
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	return &RateLimiter{
		limit:   float64(limit),
		window:  window,
		clients: map[string]bucket{},
		now:     time.Now,
	}
}

// Allow spends one token for the client at remoteAddr ("ip:port").
// It returns false and the wait time when the client is over the limit.
func (l *RateLimiter) Allow(remoteAddr string) (bool, time.Duration) {
	clientIP, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		clientIP = remoteAddr
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	// Forget clients that have been quiet for a full window (their bucket is full again anyway).
	if now.Sub(l.lastCleanup) >= l.window {
		for ip, b := range l.clients {
			if now.Sub(b.updatedAt) >= l.window {
				delete(l.clients, ip)
			}
		}
		l.lastCleanup = now
	}

	b, ok := l.clients[clientIP]
	if !ok {
		b = bucket{tokens: l.limit}
	} else {
		elapsed := now.Sub(b.updatedAt).Seconds()
		b.tokens = min(l.limit, b.tokens+elapsed*l.limit/l.window.Seconds())
	}
	b.updatedAt = now

	if b.tokens < 1 {
		l.clients[clientIP] = b
		waitSeconds := (1 - b.tokens) * l.window.Seconds() / l.limit
		return false, time.Duration(waitSeconds * float64(time.Second))
	}
	b.tokens--
	l.clients[clientIP] = b
	return true, 0
}
