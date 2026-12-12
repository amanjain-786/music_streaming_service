package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// Sessions keeps logged-in sessions in memory: a random token (stored in the
// browser cookie) maps to a username and an expiry time.
// Restarting the server logs everyone out.
type Sessions struct {
	mu       sync.Mutex
	items    map[string]session
	lifetime time.Duration
	now      func() time.Time // replaced in tests to simulate time passing
}

type session struct {
	username string
	expires  time.Time
}

// NewSessions makes an empty session store whose sessions last for lifetime.
func NewSessions(lifetime time.Duration) *Sessions {
	return &Sessions{items: map[string]session{}, lifetime: lifetime, now: time.Now}
}

// Create starts a session and returns its token and expiry time.
func (s *Sessions) Create(username string) (string, time.Time, error) {
	// 32 random bytes = 256 bits: impossible to guess.
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(raw)
	expires := s.now().Add(s.lifetime)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeExpiredLocked()
	s.items[token] = session{username: username, expires: expires}
	return token, expires, nil
}

// Lookup returns the username for a token if the session exists and has not expired.
func (s *Sessions) Lookup(token string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[token]
	if !ok {
		return "", false
	}
	if s.now().After(item.expires) {
		delete(s.items, token)
		return "", false
	}
	return item.username, true
}

// Delete ends a session (logout).
func (s *Sessions) Delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, token)
}

// removeExpiredLocked drops expired sessions so abandoned ones don't pile up
// in memory forever. Called on each login; the caller holds s.mu.
func (s *Sessions) removeExpiredLocked() {
	now := s.now()
	for token, item := range s.items {
		if now.After(item.expires) {
			delete(s.items, token)
		}
	}
}
