// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"fmt"

	"github.com/strongo/aichat/ai/decision"
)

// ErrSpendRefused is returned by ReserveSpend when the request may not spend on an
// engine: a ceiling is reached, the caller is over a limit, or the spend cannot be
// checked (fail closed). It wraps decision.ErrBudget, so a decision.Chain stops at
// it instead of handing the call to the next, possibly paid, provider. The reason
// is recorded by the reserver (the HTTP handler), which answers the caller.
var ErrSpendRefused = fmt.Errorf("aicloud: engine spend refused: %w", decision.ErrBudget)

// SpendReserver admits one request's spend on a decision engine. The decision
// endpoint attaches one to the request context (WithSpendReserver); a provider
// that is about to run a paid engine calls ReserveSpend first. Reserve is
// idempotent within a request: only the first call reserves.
type SpendReserver interface {
	Reserve(ctx context.Context) error
}

type spendReserverKey struct{}

// WithSpendReserver attaches r to ctx.
func WithSpendReserver(ctx context.Context, r SpendReserver) context.Context {
	return context.WithValue(ctx, spendReserverKey{}, r)
}

// ReserveSpend asks the request's SpendReserver to admit spend on an engine. With
// none attached (a caller that is not the decision endpoint) it admits everything.
// A refusal is ErrSpendRefused.
func ReserveSpend(ctx context.Context) error {
	if r, ok := ctx.Value(spendReserverKey{}).(SpendReserver); ok {
		return r.Reserve(ctx)
	}
	return nil
}

// SpendReserving is implemented by a decision.Provider that calls ReserveSpend
// before it runs a paid engine (CachingProvider does, on a miss, so that a cache
// hit costs nothing and is served even when a ceiling is reached). A chain with such
// a provider is reserved at the engine; one without is reserved before the chain
// runs, because the handler cannot tell when its engines start.
type SpendReserving interface {
	ReservesSpend() bool
}
