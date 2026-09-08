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
