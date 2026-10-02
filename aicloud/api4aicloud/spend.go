// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
)

// defaultMeterFailureCooldown is how long non-account decisions are refused after
// a meter write failed (Config.MeterFailureCooldown).
const defaultMeterFailureCooldown = 30 * time.Second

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
// Reserving does, once per request and in this order: call Principal.Admit (the
// host's per-interaction charge), then reserve the per-call estimate against the
// product's global ceiling, atomically (aicloud.ReservingUsageStore). The
// reservation is settled to the real usage after the call, so what is counted is
// the real usage while what is admitted is bounded by cap plus top-ups of calls
// that cost more than the estimate.
type spendGate struct {
	usage         aicloud.UsageStore
	principal     *Principal
	interactionID string
	product       string
	now           time.Time
	estimate      int64
	globalLimit   int64
	logf          func(format string, args ...any)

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
	if g.principal != nil && g.principal.Admit != nil {
		if err := g.principal.Admit(ctx, g.interactionID); err != nil {
			if errors.Is(err, ErrPrincipalLimit) {
				return spendQuota
			}
			g.logf("aicloud: decision principal admission failed for product=%s: %v", g.product, err)
			return spendUnavailable
		}
	}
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

// engineReserver is the aicloud.SpendReserver put in the request context: the
// gate, noting that the reservation was asked for by a provider about to run an
// engine, not made up front by the handler.
type engineReserver struct{ g *spendGate }

// Reserve implements aicloud.SpendReserver.
func (e engineReserver) Reserve(ctx context.Context) error {
	err := e.g.Reserve(ctx)
	e.g.mu.Lock()
	e.g.byEngine = true
	e.g.mu.Unlock()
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

// meterBreaker refuses non-account decisions for a cool-down after a meter write
// failed, so an outage of the allowance store cannot turn into unmetered, uncapped
// spending. State is per instance and in memory, like the rate limiter.
type meterBreaker struct {
	mu    sync.Mutex
	until time.Time
}

func (b *meterBreaker) isOpen(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return now.Before(b.until)
}

func (b *meterBreaker) trip(now time.Time, cooldown time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if until := now.Add(cooldown); until.After(b.until) {
		b.until = until
	}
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
// so a silent engine can never bypass a cap.
//
//   - An LLM inference observed through the metering provider (captured) is counted
//     once; a trace attempt of the llm-decider that also carries usage is skipped.
//   - Usage reported on trace attempts (the real Jev) is added, so a hedged call
//     that used both engines meters both.
//   - An attempt of the real Jev (provider "jev") that was made and reported no
//     usage is charged the estimate, unless an LLM inference was observed in the
//     same call (then "jev" may be the LLM emulator that name used to stand for,
//     already counted).
//   - If a provider reserved spend (an engine was about to run) and nothing at all
//     was reported or observed, one estimate is charged.
func engineSpend(captured *capturedDecisionInference, trace decision.Trace, engineAsked bool, estimate int64) (usage *ai.Usage, tokens int64) {
	tokens = captured.tokens()
	llmObserved := len(captured.calls) > 0
	if captured.usage != nil {
		u := *captured.usage
		usage = &u
	}
	var estimated int64
	for _, a := range trace.Attempts {
		switch {
		case a.Usage != nil:
			if llmObserved && a.Provider == aicloud.ProviderLLMDecider {
				continue // already counted from the metering provider
			}
			if usage == nil {
				usage = &ai.Usage{}
			}
			usage.InputTokens += int64(a.Usage.InputTokens)
			usage.OutputTokens += int64(a.Usage.OutputTokens)
			tokens += int64(a.Usage.InputTokens) + int64(a.Usage.OutputTokens)
		case a.Provider == aicloud.ProviderJev && !llmObserved && billedAttempt(a.Outcome):
			estimated += estimate
		}
	}
	if usage == nil && estimated == 0 && engineAsked && !llmObserved {
		estimated = estimate
	}
	return usage, tokens + estimated
}

// httpRefusal answers a refused spend: 429 quota, or 503 when it could not be checked.
func httpRefusal(w http.ResponseWriter, why spendRefusal) {
	if why == spendQuota {
		writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, clientMessageForCode(ai.ErrCodeQuota))
		return
	}
	writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, clientMessageForCode(ai.ErrCodeUpstream))
}
