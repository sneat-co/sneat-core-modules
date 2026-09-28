// Copyright 2026 Sneat.app

package rate4sso

import (
	"testing"
	"time"
)

func TestMemoryLimiterUsesIndependentFixedWindows(t *testing.T) {
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	limiter := NewMemoryLimiter(func() time.Time { return now })
	if ok, _ := limiter.Allow("discover", "client-a", 1, time.Minute); !ok {
		t.Fatal("first request was rejected")
	}
	if ok, retry := limiter.Allow("discover", "client-a", 1, time.Minute); ok || retry != time.Minute {
		t.Fatalf("second request = %v, retry %v", ok, retry)
	}
	if ok, _ := limiter.Allow("discover", "client-b", 1, time.Minute); !ok {
		t.Fatal("different client shared a limit")
	}
	now = now.Add(time.Minute)
	if ok, _ := limiter.Allow("discover", "client-a", 1, time.Minute); !ok {
		t.Fatal("new window was rejected")
	}
}

func TestMemoryLimiterEdgeCases(t *testing.T) {
	// nil now func
	lDefault := NewMemoryLimiter(nil)
	if ok, _ := lDefault.Allow("s", "k", 1, time.Second); !ok {
		t.Fatal("expected allow")
	}

	// nil limiter
	var nilLimiter *MemoryLimiter
	if ok, retry := nilLimiter.Allow("s", "k", 1, time.Second); ok || retry != time.Second {
		t.Fatalf("nil limiter: ok=%v, retry=%v", ok, retry)
	}

	// limit < 1
	if ok, _ := lDefault.Allow("s", "k", 0, time.Second); ok {
		t.Fatal("expected reject when limit < 1")
	}

	// window <= 0
	if ok, _ := lDefault.Allow("s", "k", 1, 0); ok {
		t.Fatal("expected reject when window <= 0")
	}

	// Cleanup at calls % 1024 == 0
	now := time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)
	l := NewMemoryLimiter(func() time.Time { return now })

	// Add an old entry that should be cleaned up
	l.Allow("scope", "old_key", 10000, time.Minute)

	// Advance time past 10 * window
	now = now.Add(15 * time.Minute)

	// Fire calls up to 1024 (1 already made, so 1023 more)
	for i := 0; i < 1023; i++ {
		l.Allow("scope", "new_key", 10000, time.Minute)
	}
}
