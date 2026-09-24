// Copyright 2026 Sneat.app

package aicloud

import (
	"testing"
	"time"
)

func TestRateLimiter_nilIsUnlimited(t *testing.T) {
	var rl *RateLimiter
	release, ok := rl.Acquire("u1", time.Now())
	if !ok {
		t.Fatal("a nil RateLimiter must never refuse")
	}
	release() // must not panic
}

func TestRateLimiter_concurrencyLimit(t *testing.T) {
	rl := NewRateLimiter(1, 0)
	now := time.Now()
	release1, ok := rl.Acquire("u1", now)
	if !ok {
		t.Fatal("first Acquire should succeed")
	}
	if _, ok := rl.Acquire("u1", now); ok {
		t.Fatal("second concurrent Acquire should be refused at MaxConcurrent=1")
	}
	// A different user is unaffected.
	if _, ok := rl.Acquire("u2", now); !ok {
		t.Error("a different user must not be blocked by u1's limit")
	}
	release1()
	if _, ok := rl.Acquire("u1", now); !ok {
		t.Error("Acquire should succeed again after release")
	}
}

func TestRateLimiter_perMinuteLimit(t *testing.T) {
	rl := NewRateLimiter(0, 2)
	now := time.Now()
	for i := 0; i < 2; i++ {
		release, ok := rl.Acquire("u1", now)
		if !ok {
			t.Fatalf("Acquire %d should succeed", i)
		}
		release()
	}
	if _, ok := rl.Acquire("u1", now); ok {
		t.Fatal("third Acquire within the same minute should be refused")
	}
	// A minute later the window has rolled.
	if _, ok := rl.Acquire("u1", now.Add(61*time.Second)); !ok {
		t.Error("Acquire should succeed once the trailing window has rolled past")
	}
}

// TestRateLimiter_evictsIdleUsers pins m1: a per-instance limiter that only
// grows would leak one map entry per distinct caller forever. The sweep
// (evictIdleLocked, gated every sweepEvery Acquire calls) must drop entries
// that have no open stream, no recent starts, and have not been seen for
// idleEvictionTTL.
func TestRateLimiter_evictsIdleUsers(t *testing.T) {
	rl := NewRateLimiter(1, 0)
	start := time.Now()

	// One user, long idle, must be evicted by the sweep.
	release, ok := rl.Acquire("idle-user", start)
	if !ok {
		t.Fatal("setup Acquire should succeed")
	}
	release()

	longAfter := start.Add(idleEvictionTTL + time.Minute)
	// Drive sweepEvery-1 Acquire/release cycles for a DIFFERENT, still-active
	// user so the idle user is never touched (and so lastSeen isn't bumped
	// for it), then one more to land exactly on the sweep boundary.
	for i := 0; i < sweepEvery; i++ {
		r, ok := rl.Acquire("active-user", longAfter)
		if !ok {
			t.Fatalf("active-user Acquire %d should succeed", i)
		}
		r()
	}

	rl.mu.Lock()
	_, stillThere := rl.state["idle-user"]
	_, activeThere := rl.state["active-user"]
	rl.mu.Unlock()
	if stillThere {
		t.Error("idle-user should have been evicted by the sweep")
	}
	if !activeThere {
		t.Error("active-user (just seen) must not be evicted")
	}
}

// TestRateLimiter_doesNotEvictOpenOrRecentUsers guards against an
// over-eager sweep: a user with an open stream must survive no matter how
// long ago it started, and a user seen inside idleEvictionTTL must survive
// too.
func TestRateLimiter_doesNotEvictOpenOrRecentUsers(t *testing.T) {
	rl := NewRateLimiter(0, 0)
	now := time.Now()

	// Held open — must never be evicted regardless of elapsed time.
	releaseOpen, ok := rl.Acquire("open-user", now)
	if !ok {
		t.Fatal("setup Acquire should succeed")
	}
	defer releaseOpen()

	// Seen just inside the TTL relative to the sweep instant below.
	if _, ok := rl.Acquire("recent-user", now); !ok {
		t.Fatal("setup Acquire should succeed")
	}

	sweepAt := now.Add(idleEvictionTTL - time.Second)
	rl.mu.Lock()
	rl.evictIdleLocked(sweepAt)
	_, openThere := rl.state["open-user"]
	_, recentThere := rl.state["recent-user"]
	rl.mu.Unlock()
	if !openThere {
		t.Error("a user with an open stream must never be evicted")
	}
	if !recentThere {
		t.Error("a user seen inside idleEvictionTTL must not be evicted")
	}
}

// TestRateLimiter_doesNotEvictRecentStartWithStaleLastSeen pins the
// starts-window branch of evictIdleLocked specifically: a user with no open
// stream and a stale lastSeen must still survive if one of its recorded
// starts falls inside the trailing idleEvictionTTL window. Acquire always
// bumps lastSeen to "now" on every call, so this state (recent start, but
// stale lastSeen) can't be produced by driving Acquire alone — it is built
// directly against the unexported userState seam (same package).
func TestRateLimiter_doesNotEvictRecentStartWithStaleLastSeen(t *testing.T) {
	rl := NewRateLimiter(0, 0)
	sweepAt := time.Now()

	rl.mu.Lock()
	rl.state["stale-lastseen-recent-start"] = &userState{
		concurrent: 0,
		starts:     []time.Time{sweepAt.Add(-time.Second)}, // inside the TTL window
		lastSeen:   sweepAt.Add(-idleEvictionTTL - time.Hour),
	}
	rl.evictIdleLocked(sweepAt)
	_, stillThere := rl.state["stale-lastseen-recent-start"]
	rl.mu.Unlock()

	if !stillThere {
		t.Error("a user with a recent start inside idleEvictionTTL must not be evicted, even with a stale lastSeen")
	}
}

func TestRateLimiter_releaseIsIdempotent(t *testing.T) {
	rl := NewRateLimiter(1, 0)
	release, ok := rl.Acquire("u1", time.Now())
	if !ok {
		t.Fatal("Acquire should succeed")
	}
	release()
	release() // must not double-decrement or panic
	if _, ok := rl.Acquire("u1", time.Now()); !ok {
		t.Error("Acquire should still succeed after idempotent releases")
	}
}
