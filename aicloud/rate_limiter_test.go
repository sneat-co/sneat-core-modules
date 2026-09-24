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
