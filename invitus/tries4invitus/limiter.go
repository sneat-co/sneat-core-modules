// Package tries4invitus limits wrong tries of invite codes and PINs. It counts
// in the memory of one server and stores nothing.
//
// Whoever looks up a code that a person typed or opened calls Begin before the
// lookup and Try.End after it. A right code never counts, and the same wrong
// one counts once for a caller, so a dead link that somebody opens again, or
// that a whole group opens, uses up nobody's tries.
package tries4invitus

import (
	"context"
	"crypto/sha256"
	"sync"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/strongo/logus"
)

// The limits of one server.
const (
	// WrongPerCaller is for one account, or for one network when nobody is
	// signed in, in CallerWindow.
	WrongPerCaller = 10
	CallerWindow   = 10 * time.Minute
	// WrongOverall is for everybody together in OverallWindow.
	WrongOverall  = 60
	OverallWindow = time.Minute
	// WrongPINs is for one invite in PINWindow, whoever tries.
	WrongPINs = 10
	PINWindow = time.Hour
	// busyWait is the wait when tries that are still looked up fill a limit.
	busyWait = time.Second
)

// Outcome is what a lookup found out.
type Outcome int

const (
	// Right is a code that exists, with the right PIN if it has one. It is also
	// the outcome of a lookup that failed, because nobody learned anything.
	Right Outcome = iota
	// NoSuchCode is a code that leads to nothing for this caller.
	NoSuchCode
	// WrongPIN is a code that exists, with another PIN.
	WrongPIN
)

// Shared is the limiter of this server. All products use it, because their
// invites are in one collection.
var Shared = New(nil)

// Limiter counts wrong tries.
type Limiter struct {
	now    func() time.Time
	mu     sync.Mutex
	counts map[countKey]*count
}

// New uses time.Now when now is nil.
func New(now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{now: now, counts: map[countKey]*count{}}
}

type scope int

const (
	overall scope = iota
	byCaller
	byCode
)

var limits = [...]struct {
	max    int
	window time.Duration
}{overall: {WrongOverall, OverallWindow}, byCaller: {WrongPerCaller, CallerWindow}, byCode: {WrongPINs, PINWindow}}

type (
	digest   = [sha256.Size]byte
	countKey struct {
		scope scope
		who   digest
	}
	// count is one window. It begins with the first try.
	count struct {
		until   time.Time
		wrong   map[digest]bool // what was tried
		pending int             // tries that are looked up now
		logged  bool
	}
)

// Try is one lookup that has begun. A nil Try is valid and counts nothing.
type Try struct {
	limiter *Limiter
	what    digest
	counts  map[countKey]*count
}

// Begin reserves a try of code, and of pin if the code has one. It returns a
// *LimitedError when the caller has to wait, and then nothing may be looked up.
// The caller is the signed-in user of ctx, or the one of WithCaller. Without
// either only the limits for everybody and for the code apply.
//
// A long ID (dbo4invitus.IsLongInviteID) has no limit.
func (l *Limiter) Begin(ctx context.Context, code, pin string) (*Try, error) {
	if dbo4invitus.IsLongInviteID(code) {
		return nil, nil
	}
	keys := []countKey{{scope: overall}, {byCode, sha256.Sum256([]byte(code))}}
	if caller := callerOf(ctx); caller != "" {
		keys = append(keys, countKey{byCaller, sha256.Sum256([]byte(caller))})
	}
	try, limited := l.reserve(keys, sha256.Sum256([]byte(code+"\n"+pin)))
	if limited == nil {
		return try, nil
	}
	if limited.first {
		log(ctx, limited.scope)
	}
	return nil, limited
}

func (l *Limiter) reserve(keys []countKey, what digest) (*Try, *LimitedError) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if everybody := l.counts[countKey{}]; everybody == nil || !now.Before(everybody.until) {
		// Forget what is over. The limit for everybody also limits how many
		// windows there can be.
		for key, c := range l.counts {
			if !now.Before(c.until) {
				delete(l.counts, key)
			}
		}
	}
	var limited *LimitedError
	for _, key := range keys {
		c := l.counts[key]
		if c == nil || !now.Before(c.until) {
			continue
		}
		wait, limit := c.until.Sub(now), limits[key.scope].max
		if len(c.wrong)+c.pending < limit {
			continue
		}
		full := len(c.wrong) >= limit
		if !full {
			wait = busyWait
		}
		if limited == nil || wait > limited.Wait {
			limited = &LimitedError{Wait: wait, scope: key.scope, first: full && !c.logged}
			c.logged = c.logged || full
		}
	}
	if limited != nil {
		return nil, limited
	}
	try := &Try{limiter: l, what: what, counts: make(map[countKey]*count, len(keys))}
	for _, key := range keys {
		c := l.counts[key]
		if c == nil || !now.Before(c.until) {
			c = &count{until: now.Add(limits[key.scope].window), wrong: map[digest]bool{}}
			l.counts[key] = c
		}
		c.pending++
		try.counts[key] = c
	}
	return try, nil
}

// End settles the try. It belongs to the windows that counted it, so a slow
// lookup cannot change a later window.
func (t *Try) End(outcome Outcome) {
	if t == nil {
		return
	}
	t.limiter.mu.Lock()
	defer t.limiter.mu.Unlock()
	for key, c := range t.counts {
		c.pending--
		// Many people can open one dead link, so only a wrong PIN counts for a code.
		if outcome == WrongPIN || outcome == NoSuchCode && key.scope != byCode {
			c.wrong[t.what] = true
		}
		if c.pending == 0 && len(c.wrong) == 0 && t.limiter.counts[key] == c {
			delete(t.limiter.counts, key)
		}
	}
	t.counts = nil // A second End changes nothing.
}

// log says once in a window that a limit was reached. It never names a code, a
// PIN or a caller.
func log(ctx context.Context, reached scope) {
	switch reached {
	case overall:
		logus.Errorf(ctx, "invitus: ALERT: %d wrong invite codes in %v on this server, new tries wait", WrongOverall, OverallWindow)
	case byCaller:
		logus.Warningf(ctx, "invitus: a caller had %d wrong invite codes in %v and has to wait", WrongPerCaller, CallerWindow)
	default:
		logus.Warningf(ctx, "invitus: an invite had %d wrong PINs in %v, new tries wait", WrongPINs, PINWindow)
	}
}
