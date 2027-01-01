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
	// WrongPerCaller is for one account in CallerWindow.
	WrongPerCaller = 10
	// WrongPerNetwork is for the visitors of one network who are not signed in,
	// in CallerWindow. It is higher, because many people can share an address.
	WrongPerNetwork = 30
	CallerWindow    = 10 * time.Minute
	// WrongOverall is for everybody together in OverallWindow.
	WrongOverall  = 120
	OverallWindow = time.Minute
	// WrongPINs is for one invite in PINWindow, whoever tries. Only a try with a
	// PIN counts and waits, so a preview of the invite always works.
	WrongPINs = 10
	PINWindow = time.Hour
	// maxCallers bounds the memory. When so many callers have a window, a further
	// one has only the limit for everybody until older windows end.
	maxCallers = 10_000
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
	now     func() time.Time
	mu      sync.Mutex
	counts  map[countKey]*count
	callers int                          // how many counts are of a caller
	swept   time.Time                    // when windows that are over were last forgotten
	full    func(context.Context, scope) // is told once for each window that fills
}

// New uses time.Now when now is nil.
func New(now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	return &Limiter{now: now, counts: map[countKey]*count{}, full: logFull}
}

type scope int

const (
	overall scope = iota
	byCaller
	byNetwork
	byCode
)

var limits = [...]struct {
	max    int
	window time.Duration
}{overall: {WrongOverall, OverallWindow}, byCaller: {WrongPerCaller, CallerWindow}, byNetwork: {WrongPerNetwork, CallerWindow}, byCode: {WrongPINs, PINWindow}}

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
		pending map[digest]int  // what is looked up now, and how often
	}
)

func (k countKey) ofCaller() bool { return k.scope == byCaller || k.scope == byNetwork }

// used is how many different tries count now. A group that opens one link at
// the same moment makes one try.
func (c *count) used() int {
	n := len(c.wrong)
	for what := range c.pending {
		if !c.wrong[what] {
			n++
		}
	}
	return n
}

// Try is one lookup that has begun. A nil Try is valid and counts nothing.
type Try struct {
	limiter *Limiter
	ctx     context.Context // for the log
	what    digest
	counts  map[countKey]*count
}

// Begin reserves a try of code, and of pin if the caller gives one. It returns a
// *LimitedError when the caller has to wait, and then nothing may be looked up.
// A try that counts already, or that is looked up now, needs no place.
// The caller is the signed-in user of ctx, or the one of WithCaller. Without
// either only the limits for everybody and for the code apply.
//
// A long ID (dbo4invitus.IsLongInviteID) has no limit, also while everybody else
// has to wait.
func (l *Limiter) Begin(ctx context.Context, code, pin string) (*Try, error) {
	if dbo4invitus.IsLongInviteID(code) {
		return nil, nil
	}
	keys := []countKey{{scope: overall}}
	if pin != "" { // An empty PIN is never right, so it is no guess.
		keys = append(keys, countKey{byCode, sha256.Sum256([]byte(code))})
	}
	if who := callerOf(ctx); who.name != "" {
		keys = append(keys, who.key())
	}
	return l.begin(ctx, keys, code+"\n"+pin)
}

// BeginOfCaller is Begin with only the limit for the caller of ctx, who must be
// known. It is for a lookup that tells the caller nothing, so it neither waits for
// other people nor makes them wait.
func (l *Limiter) BeginOfCaller(ctx context.Context, code string) (*Try, error) {
	if dbo4invitus.IsLongInviteID(code) {
		return nil, nil
	}
	return l.begin(ctx, []countKey{callerOf(ctx).key()}, code+"\n")
}

func (l *Limiter) begin(ctx context.Context, keys []countKey, what string) (*Try, error) {
	try, limited := l.reserve(keys, sha256.Sum256([]byte(what)))
	if limited != nil {
		return nil, limited
	}
	try.ctx = ctx
	return try, nil
}

func (l *Limiter) reserve(keys []countKey, what digest) (*Try, *LimitedError) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.swept) >= OverallWindow {
		l.swept = now
		for key, c := range l.counts {
			if !now.Before(c.until) {
				l.forget(key)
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
		if c.wrong[what] || c.pending[what] > 0 || c.used() < limit {
			continue
		}
		if len(c.wrong) < limit {
			wait = busyWait
		}
		if limited == nil || wait > limited.Wait {
			limited = &LimitedError{Wait: wait, scope: key.scope}
		}
	}
	if limited != nil {
		return nil, limited
	}
	try := &Try{limiter: l, what: what, counts: make(map[countKey]*count, len(keys))}
	for _, key := range keys {
		c := l.counts[key]
		if c != nil && !now.Before(c.until) {
			l.forget(key)
			c = nil
		}
		if c == nil {
			if key.ofCaller() {
				if l.callers >= maxCallers {
					continue
				}
				l.callers++
			}
			c = &count{until: now.Add(limits[key.scope].window), wrong: map[digest]bool{}, pending: map[digest]int{}}
			l.counts[key] = c
		}
		c.pending[what]++
		try.counts[key] = c
	}
	return try, nil
}

func (l *Limiter) forget(key countKey) {
	delete(l.counts, key)
	if key.ofCaller() {
		l.callers--
	}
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
		if c.pending[t.what]--; c.pending[t.what] == 0 {
			delete(c.pending, t.what)
		}
		// Many people can open one dead link, so only a wrong PIN counts for a code.
		if (outcome == WrongPIN || outcome == NoSuchCode && key.scope != byCode) && !c.wrong[t.what] {
			c.wrong[t.what] = true
			if len(c.wrong) == limits[key.scope].max {
				t.limiter.full(t.ctx, key.scope)
			}
		}
		if len(c.pending) == 0 && len(c.wrong) == 0 && t.limiter.counts[key] == c {
			t.limiter.forget(key)
		}
	}
	t.counts = nil // A second End changes nothing.
}

// logFull says that a limit was reached. It never names a code, a
// PIN or a caller.
func logFull(ctx context.Context, reached scope) {
	switch reached {
	case overall:
		logus.Errorf(ctx, "invitus: ALERT: %d wrong invite codes in %v on this server, new tries wait", WrongOverall, OverallWindow)
	case byCaller, byNetwork:
		logus.Warningf(ctx, "invitus: a caller had %d wrong invite codes in %v and has to wait", limits[reached].max, CallerWindow)
	default:
		logus.Warningf(ctx, "invitus: an invite had %d wrong PINs in %v, new tries wait", WrongPINs, PINWindow)
	}
}
