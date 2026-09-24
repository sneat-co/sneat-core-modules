// Copyright 2026 Sneat.app

package aicloud

import (
	"sync"
	"time"
)

// RateLimiter is a simple in-memory per-user limiter: at most MaxConcurrent
// streams open at once, and at most MaxPerMinute stream starts in any
// trailing 60s window. It is explicitly a per-instance MVP — state is not
// shared across Cloud Run instances and does not survive a restart; a
// multi-instance-accurate limiter is future work.
type RateLimiter struct {
	MaxConcurrent int
	MaxPerMinute  int

	mu    sync.Mutex
	state map[string]*userState
}

type userState struct {
	concurrent int
	starts     []time.Time // stream starts within the trailing window
}

// NewRateLimiter builds a RateLimiter. maxConcurrent <= 0 means unlimited
// concurrency; maxPerMinute <= 0 means unlimited starts per minute.
func NewRateLimiter(maxConcurrent, maxPerMinute int) *RateLimiter {
	return &RateLimiter{MaxConcurrent: maxConcurrent, MaxPerMinute: maxPerMinute, state: map[string]*userState{}}
}

// Acquire tries to start one stream for userID at now. On success it returns
// a release func the caller must call exactly once when the stream ends, and
// ok=true. On failure (limit exceeded) it returns ok=false and a nil release.
func (r *RateLimiter) Acquire(userID string, now time.Time) (release func(), ok bool) {
	if r == nil {
		return func() {}, true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.state[userID]
	if st == nil {
		st = &userState{}
		r.state[userID] = st
	}
	if r.MaxConcurrent > 0 && st.concurrent >= r.MaxConcurrent {
		return nil, false
	}
	if r.MaxPerMinute > 0 {
		cutoff := now.Add(-time.Minute)
		kept := st.starts[:0]
		for _, t := range st.starts {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		st.starts = kept
		if len(st.starts) >= r.MaxPerMinute {
			return nil, false
		}
		st.starts = append(st.starts, now)
	}
	st.concurrent++
	released := false
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if released {
			return
		}
		released = true
		if s := r.state[userID]; s != nil && s.concurrent > 0 {
			s.concurrent--
		}
	}, true
}
