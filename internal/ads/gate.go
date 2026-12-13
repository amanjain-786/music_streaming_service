package ads

import (
	"errors"
	"sync"
	"time"
)

// SongsPerAd is how many new songs a free listener hears between ads.
const SongsPerAd = 3

// doneSlack forgives small timing differences: the browser's clock, the
// request taking a moment, the ad's real length being a bit shorter than
// ffprobe's estimate.
const doneSlack = 2 * time.Second

var (
	// ErrNoAdPending: "done" without an ad handed out (or a second "done").
	ErrNoAdPending = errors.New("no ad is playing")
	// ErrTooSoon: "done" before the ad could have finished.
	ErrTooSoon = errors.New("the ad hasn't finished yet")
)

// Gate counts the songs each free listener starts and holds back the next
// new one until an ad has been heard.
//
// A song counts once, when it starts: fetching it again (a seek, a quality
// change, a fresh link after an hour) is the same song. "Heard" means the
// server handed out an ad (Issue) and at least its length has passed before
// the page reports it finished (Done). A script can still call Done, but it
// has to wait the ad's full length first, which is the point.
//
// The counts live in memory: a restart forgets them (a few free songs).
type Gate struct {
	mu         sync.Mutex
	songsPerAd int
	users      map[int64]*listener
	now        func() time.Time
}

type listener struct {
	songs   map[int64]bool // distinct songs started since the last ad
	pending *Ad            // the ad handed out, waiting for Done
	issued  time.Time
	lastAd  int64
}

// SetClock replaces the gate's clock (tests move time by hand).
func (g *Gate) SetClock(now func() time.Time) { g.now = now }

// NewGate makes a gate that wants an ad every songsPerAd songs.
func NewGate(songsPerAd int) *Gate {
	return &Gate{songsPerAd: songsPerAd, users: map[int64]*listener{}, now: time.Now}
}

func (g *Gate) user(id int64) *listener {
	l := g.users[id]
	if l == nil {
		l = &listener{songs: map[int64]bool{}}
		g.users[id] = l
	}
	return l
}

// Started records that the user is starting a song. It returns false, and
// records nothing, when the song is new and an ad is due first.
func (g *Gate) Started(userID, songID int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.user(userID)
	if l.songs[songID] {
		return true
	}
	if len(l.songs) >= g.songsPerAd {
		return false
	}
	l.songs[songID] = true
	return true
}

// Due reports whether the user's next new song needs an ad first.
func (g *Gate) Due(userID int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.user(userID).songs) >= g.songsPerAd
}

// LastAd is the ID of the ad the user heard or was given last (0: none).
func (g *Gate) LastAd(userID int64) int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.user(userID).lastAd
}

// Issue records that the user was given an ad, starting its clock.
func (g *Gate) Issue(userID int64, ad Ad) {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.user(userID)
	l.pending = &ad
	l.issued = g.now()
	l.lastAd = ad.ID
}

// Done marks the user's ad as heard, if it could have finished, and starts
// counting songs again.
func (g *Gate) Done(userID int64) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	l := g.user(userID)
	if l.pending == nil {
		return ErrNoAdPending
	}
	if g.now().Sub(l.issued) < l.pending.Duration-doneSlack {
		return ErrTooSoon
	}
	l.pending = nil
	l.songs = map[int64]bool{}
	return nil
}
