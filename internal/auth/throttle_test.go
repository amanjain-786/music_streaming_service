package auth

import (
	"testing"
	"time"
)

// fakeClock lets a test move time forward by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newTestThrottle() (*LoginThrottle, *fakeClock) {
	clock := &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	th := NewLoginThrottle()
	th.now = clock.now
	return th, clock
}

func TestThrottleSchedule(t *testing.T) {
	th, _ := newTestThrottle()
	for i := 1; i <= 5; i++ {
		if got := th.Failed("alice"); got != 0 {
			t.Fatalf("failure %d: wait %v, want 0 (free)", i, got)
		}
		if got := th.Wait("alice"); got != 0 {
			t.Fatalf("after failure %d: Wait %v, want 0", i, got)
		}
	}
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second,
		160 * time.Second, 320 * time.Second, 640 * time.Second, 1280 * time.Second, 2560 * time.Second,
		time.Hour, time.Hour}
	for i, w := range want {
		if got := th.Failed("alice"); got != w {
			t.Fatalf("failure %d: wait %v, want %v", i+6, got, w)
		}
	}

	// The wait counts down as time passes.
	th2, clock2 := newTestThrottle()
	for range 6 {
		th2.Failed("bob")
	}
	if got := th2.Wait("bob"); got != 10*time.Second {
		t.Fatalf("Wait right after failure 6 = %v, want 10s", got)
	}
	clock2.advance(6 * time.Second)
	if got := th2.Wait("bob"); got != 4*time.Second {
		t.Fatalf("Wait 6s later = %v, want 4s", got)
	}
	clock2.advance(5 * time.Second)
	if got := th2.Wait("bob"); got != 0 {
		t.Fatalf("Wait after it ran out = %v, want 0", got)
	}
}

func TestThrottleSuccessResets(t *testing.T) {
	th, _ := newTestThrottle()
	for range 7 {
		th.Failed("alice")
	}
	th.Succeeded("alice")
	if got := th.Wait("alice"); got != 0 {
		t.Fatalf("Wait after success = %v, want 0", got)
	}
	if got := th.Failed("alice"); got != 0 {
		t.Fatalf("first failure after success: wait %v, want 0", got)
	}
}

func TestThrottleNormalizesUsername(t *testing.T) {
	th, _ := newTestThrottle()
	for _, name := range []string{"Alice", " alice ", "ALICE", "alice", "aLiCe"} {
		th.Failed(name)
	}
	if got := th.Failed("alice"); got != 10*time.Second {
		t.Fatalf("6th failure across spellings: wait %v, want 10s", got)
	}
}

func TestThrottleForgetsAfterADay(t *testing.T) {
	th, clock := newTestThrottle()
	for range 8 {
		th.Failed("alice")
	}
	clock.advance(24*time.Hour + time.Second)
	if got := th.Wait("alice"); got != 0 {
		t.Fatalf("Wait a day later = %v, want 0", got)
	}
	if got := th.Failed("alice"); got != 0 {
		t.Fatalf("failure a day later: wait %v, want 0 (counting starts over)", got)
	}
}

// Guesses sent at the same moment must not all slip past the check before
// any of them is recorded: attempts still being checked count as possible
// failures, so past the free tries only one runs at a time.
func TestThrottleParallelAttemptsCountAsPending(t *testing.T) {
	th, _ := newTestThrottle()
	for i := 1; i <= 5; i++ {
		if wait := th.Begin("alice"); wait != 0 {
			t.Fatalf("parallel attempt %d: wait %v, want 0 (still within the free tries)", i, wait)
		}
	}
	if wait := th.Begin("alice"); wait == 0 {
		t.Fatal("6th parallel attempt got through; it could be the 6th failure")
	}
	// One finishes as a failure: still 4 pending + 1 failure = 5, so the next waits.
	th.Failed("alice")
	if wait := th.Begin("alice"); wait == 0 {
		t.Fatal("attempt got through while 4 are pending and 1 failed")
	}
	// A server error (not a wrong password) gives its slot back.
	th.Cancel("alice")
	th.Cancel("alice")
	th.Cancel("alice")
	th.Cancel("alice")
	if wait := th.Begin("alice"); wait != 0 {
		t.Fatalf("after the pending attempts ended: wait %v, want 0 (1 failure so far)", wait)
	}
}

func TestThrottleOneAtATimeAfterFreeTries(t *testing.T) {
	th, clock := newTestThrottle()
	for range 6 {
		th.Begin("alice")
		th.Failed("alice")
	}
	clock.advance(11 * time.Second) // the 10 s wait is over
	if wait := th.Begin("alice"); wait != 0 {
		t.Fatalf("first try after the wait: %v, want 0", wait)
	}
	if wait := th.Begin("alice"); wait == 0 {
		t.Fatal("a second try ran in parallel after the free tries")
	}
}
