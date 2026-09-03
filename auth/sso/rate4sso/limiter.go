// Copyright 2026 Sneat.app

package rate4sso

import (
	"sync"
	"time"
)

type Limiter interface {
	Allow(scope, key string, limit int, window time.Duration) (allowed bool, retryAfter time.Duration)
}

type entry struct {
	windowStarted time.Time
	count         int
}

// MemoryLimiter is an application-level abuse guard. Deployments should also
// retain an edge/distributed limiter because each process owns its own window.
type MemoryLimiter struct {
	mu      sync.Mutex
	entries map[string]entry
	now     func() time.Time
	calls   int
}

func NewMemoryLimiter(now func() time.Time) *MemoryLimiter {
	if now == nil {
		now = time.Now
	}
	return &MemoryLimiter{entries: map[string]entry{}, now: now}
}

func (l *MemoryLimiter) Allow(scope, key string, limit int, window time.Duration) (bool, time.Duration) {
	if l == nil || limit < 1 || window <= 0 {
		return false, window
	}
	now := l.now()
	mapKey := scope + "\x00" + key
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.entries[mapKey]
	if current.windowStarted.IsZero() || !now.Before(current.windowStarted.Add(window)) {
		current = entry{windowStarted: now}
	}
	if current.count >= limit {
		return false, current.windowStarted.Add(window).Sub(now)
	}
	current.count++
	l.entries[mapKey] = current
	l.calls++
	if l.calls%1024 == 0 {
		for candidate, value := range l.entries {
			if !now.Before(value.windowStarted.Add(10 * window)) {
				delete(l.entries, candidate)
			}
		}
	}
	return true, 0
}
