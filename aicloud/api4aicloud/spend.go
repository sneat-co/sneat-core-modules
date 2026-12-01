// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/aichat/ai/decision/rules"
)

// Defaults of the meter breaker (Config.MeterFailureThreshold, MeterFailureWindow,
// MeterFailureCooldown).
const (
	defaultMeterFailureThreshold = 3
	defaultMeterFailureWindow    = time.Minute
	defaultMeterFailureCooldown  = 30 * time.Second
)

// spendRefusal says why a request may not spend on an engine.
type spendRefusal int

const (
	spendAllowed     spendRefusal = iota
	spendQuota                    // a ceiling is reached, or the principal's own limit: 429 quota
	spendUnavailable              // the spend could not be checked: 503, fail closed
)

// spendGate is one request's admission to spend on a decision engine. It is the
// aicloud.SpendReserver in the request context: a provider that is about to run a
// paid engine (CachingProvider, on a miss) reserves through it, and for a chain
// with no such provider the handler reserves before the chain runs.
//
// Reserving does, once per request and in this order: refuse if the meter breaker
// is open; reserve the per-call estimate against the product's global ceiling,
// atomically (aicloud.ReservingUsageStore); then call Principal.Admit (the host's
// per-interaction charge), releasing the reservation if Admit refuses. The ceiling
// is checked first so that at the ceiling no session is charged for a call that
// never reaches an engine. The reservation is settled to the real usage after the
// call, so what is counted is the real usage while what is admitted is bounded by
// cap plus top-ups of calls that cost more than the estimate.
type spendGate struct {
	usage         aicloud.UsageStore
	principal     *Principal
	interactionID string
	question      string
	product       string
	now           time.Time
	estimate      int64
	globalLimit   int64
	// breakerOpen, when set (for a non-account principal), reports that the meter
	// breaker is open: nothing that would spend is admitted.
	breakerOpen func() bool
	logf        func(format string, args ...any)

	mu       sync.Mutex
	done     bool
	refusal  spendRefusal
	reserved int64 // tokens reserved on the global document
	byEngine bool  // reserved at an engine (a provider asked), not up front
}

// Reserve implements aicloud.SpendReserver. It is idempotent: only the first call
// admits or refuses; later calls repeat the answer.
func (g *spendGate) Reserve(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.done {
		g.done = true
		g.refusal = g.admit(ctx)
	}
	if g.refusal != spendAllowed {
		return aicloud.ErrSpendRefused
	}
	return nil
}

// engineAsked reports whether a provider reserved at the moment it was about to
// run an engine (see engineReserver), which the usage estimate relies on.
func (g *spendGate) engineAsked() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.byEngine
}

func (g *spendGate) admit(ctx context.Context) spendRefusal {
	if g.breakerOpen != nil && g.breakerOpen() {
		return spendUnavailable
	}
	if why := g.reserveGlobal(ctx); why != spendAllowed {
		return why
	}
	if g.principal != nil && g.principal.Admit != nil {
		if err := g.principal.Admit(ctx, g.interactionID, g.question); err != nil {
			g.release(ctx)
			if errors.Is(err, ErrPrincipalLimit) {
				return spendQuota
			}
			g.logf("aicloud: decision principal admission failed for product=%s: %v", g.product, err)
			return spendUnavailable
		}
	}
	return spendAllowed
}

// reserveGlobal reserves the estimate against the product's global ceiling.
func (g *spendGate) reserveGlobal(ctx context.Context) spendRefusal {
	if g.globalLimit <= 0 || g.usage == nil {
		return spendAllowed
	}
	if rs, ok := g.usage.(aicloud.ReservingUsageStore); ok {
		_, reserved, err := rs.Reserve(ctx, aicloud.GlobalAllowanceUserID, g.product, g.estimate, g.globalLimit, g.now)
		switch {
		case err != nil:
			g.logf("aicloud: decision global reservation failed for product=%s: %v", g.product, err)
			return spendUnavailable
		case !reserved:
			return spendQuota
		}
		g.reserved = g.estimate
		return spendAllowed
	}
	// A store that cannot reserve atomically: check now, meter after. The overshoot
	// under concurrency is then not bounded; the production store reserves.
	global, err := g.usage.Allowance(ctx, aicloud.GlobalAllowanceUserID, g.product, g.globalLimit, g.now)
	switch {
	case err != nil:
		g.logf("aicloud: decision global allowance read failed for product=%s: %v", g.product, err)
		return spendUnavailable
	case global.Used >= g.globalLimit:
		return spendQuota
	}
	return spendAllowed
}

// release gives back a reservation of a request that was then refused. If the
// refund cannot be written the reservation stays counted (conservative).
func (g *spendGate) release(ctx context.Context) {
	reserved := g.reserved
	g.reserved = 0
	if reserved == 0 {
		return
	}
	if err := g.usage.(aicloud.ReservingUsageStore).Settle(ctx, aicloud.GlobalAllowanceUserID, g.product, -reserved, g.now); err != nil {
		g.logf("aicloud: decision reservation release failed for product=%s: %v", g.product, err)
	}
}

// engineReserver is the aicloud.SpendReserver put in the request context: the
// gate, noting that the reservation was asked for by a provider about to run an
// engine, not made up front by the handler.
type engineReserver struct{ g *spendGate }

// Reserve implements aicloud.SpendReserver.
func (e engineReserver) Reserve(ctx context.Context) error {
	err := e.g.Reserve(ctx)
	if err == nil {
		e.g.mu.Lock()
		e.g.byEngine = true // the engine is about to run; a refused one never does
		e.g.mu.Unlock()
	}
	return err
}

// refusalOf is why the gate refused, spendAllowed if it did not.
func (g *spendGate) refusalOf() spendRefusal {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.refusal
}

func (g *spendGate) reservedTokens() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.reserved
}

// chainReservesSpend reports whether some provider of the chain reserves spend
// itself, at the moment it runs an engine (so a cache hit is free and is served
// when a ceiling is reached). Otherwise the handler reserves before the chain
// runs, because it cannot tell when the chain's engines start. Place the cache so
// that every paid engine is behind it: an engine placed beside it in the chain is
// not reserved before it runs.
func chainReservesSpend(c decision.Chain) bool {
	for _, p := range c.Providers {
		if sr, ok := p.(aicloud.SpendReserving); ok && sr.ReservesSpend() {
			return true
		}
	}
	return false
}

// meterBreaker refuses spending by non-account callers for a cool-down after
// the meter failed several times in a row, so an outage of the allowance store
// cannot turn into unmetered, uncapped spending, while one transient failure (a
// contended write) does not shut anonymous callers out. Only calls that would
// spend are refused: a cache hit costs nothing and is still served. A success
// closes it at once. State is per instance and in memory, like the rate limiter.
type meterBreaker struct {
	mu       sync.Mutex
	fails    int       // consecutive failures, each within the window of the last
	lastFail time.Time // when the latest failure happened
	until    time.Time // open until
}

func (b *meterBreaker) isOpen(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return now.Before(b.until)
}

// failure records one failed request. After threshold consecutive failures, none
// further apart than window, the breaker opens for cooldown. After the cool-down
// the next call is let through as a probe: it fails again (re-opening at once, as
// the failures are still consecutive) or succeeds (closing it).
func (b *meterBreaker) failure(now time.Time, threshold int, window, cooldown time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.fails > 0 && now.Sub(b.lastFail) > window {
		b.fails = 0
	}
	b.fails++
	b.lastFail = now
	if b.fails >= threshold {
		if until := now.Add(cooldown); until.After(b.until) {
			b.until = until
		}
	}
}

// success records a request whose meter writes all landed: the failures were not
// consecutive after all, and the breaker closes.
func (b *meterBreaker) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.fails, b.until = 0, time.Time{}
}

// billedAttempt reports whether an attempt with this outcome may have cost the
// engine's operator money: the call was made. A refused, unavailable or
// unconfigured engine was not called.
func billedAttempt(outcome string) bool {
	switch outcome {
	case decision.AttemptDecided, decision.AttemptAbstained, decision.AttemptUncertain, decision.AttemptLowConfidence,
		decision.AttemptInvalid, decision.AttemptError, decision.AttemptTimeout, decision.AttemptCancelled:
		return true
	}
	return false
}

// engineSpend is what one decision call consumed, to meter it. usage is what the
// engines reported (for the response); tokens is what to charge: the reported
// tokens, plus the per-call estimate for every engine that ran and reported none,
// so a silent engine can never bypass a cap, whatever it is called.
//
//   - Usage reported on a trace attempt is added (the real Jev reports it on every
//     attempt it made, since aichat v0.8.0), and an LLM inference observed through
//     the metering provider (captured) is added too, so a hedged call that used
//     both meters both. An llm-decider attempt that also carries usage is skipped
//     when an inference was observed: it is the same call.
//   - An attempt that was made (billedAttempt) and carries no usage is silent, unless
//     free says its provider costs nothing (the cache, a deterministic provider).
//     Each observed LLM inference accounts for one silent attempt (it is that call);
//     every other silent attempt is charged the estimate. This is how a cancelled
//     hedge or race loser, or a call that timed out, which report no usage, are
//     charged.
//   - If a provider reserved spend (an engine was about to run) and nothing at all
//     was reported or observed, one estimate is charged.
func engineSpend(captured *capturedDecisionInference, trace decision.Trace, engineAsked bool, estimate int64, free func(provider string) bool) (usage *ai.Usage, tokens int64) {
	tokens = captured.tokens()
	llmCalls := len(captured.calls)
	if captured.usage != nil {
		u := *captured.usage
		usage = &u
	}
	silent := 0
	for _, a := range trace.Attempts {
		switch {
		case a.Usage != nil:
			if llmCalls > 0 && a.Provider == aicloud.ProviderLLMDecider {
				continue // already counted from the metering provider
			}
			if usage == nil {
				usage = &ai.Usage{}
			}
			usage.InputTokens += int64(a.Usage.InputTokens)
			usage.OutputTokens += int64(a.Usage.OutputTokens)
			tokens += int64(a.Usage.InputTokens) + int64(a.Usage.OutputTokens)
		case billedAttempt(a.Outcome) && !free(a.Provider):
			silent++
		}
	}
	estimated := int64(max(silent-llmCalls, 0)) * estimate
	if usage == nil && estimated == 0 && engineAsked && llmCalls == 0 {
		estimated = estimate
	}
	return usage, tokens + estimated
}

// freeProviders returns the test of whether a trace attempt's provider costs
// nothing to run: the decision cache, and any deterministic provider of the chain
// (a rule table declares itself with decision.DeterministicProvider).
func freeProviders(c decision.Chain) func(string) bool {
	free := map[string]bool{aicloud.DecisionCacheName: true}
	for _, p := range c.Providers {
		if dp, ok := p.(decision.DeterministicProvider); ok && dp.IsDeterministic() {
			free[p.Name()] = true
		}
	}
	return func(provider string) bool { return free[provider] }
}

// questionDigest identifies a question for Principal.Admit: a hex SHA-256 of the
// product, the normalised text and the taxonomy. The same question gives the same
// digest for every caller and every interaction ID.
func questionDigest(req decision.Request) string {
	taxonomy, _ := json.Marshal(req.Taxonomy, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	h := sha256.New()
	for _, part := range []string{req.Product, rules.Normalize(req.Text), string(taxonomy)} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// httpRefusal answers a refused spend: 429 quota, or 503 when it could not be checked.
func httpRefusal(w http.ResponseWriter, why spendRefusal) {
	if why == spendQuota {
		writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, clientMessageForCode(ai.ErrCodeQuota))
		return
	}
	writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
}
