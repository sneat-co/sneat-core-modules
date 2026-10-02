// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"time"

	"github.com/strongo/aichat/ai"
)

// GlobalAllowanceUserID is the reserved user ID of the allowance document that
// counts everything one product's callers consumed together in a day (see
// Limits.PerProductGlobalDailyTokens). It is never a caller: the decision
// endpoint refuses a caller whose ID is this value.
const GlobalAllowanceUserID = "_all"

// UsageStore reads and records the caller's daily token allowance, keyed by
// user and product. Implementations must be safe under concurrent calls for
// the same key (see facade4aicloud for the Firestore-backed implementation).
type UsageStore interface {
	// Allowance returns the current allowance for (userID, product) as of
	// now, against limit, without recording any usage.
	Allowance(ctx context.Context, userID, product string, limit int64, now time.Time) (ai.Allowance, error)
	// Consume adds tokens to today's usage for (userID, product) and returns
	// the updated allowance. tokens may be 0 (e.g. a decision call that
	// reported no usage) — Consume still returns the current allowance.
	Consume(ctx context.Context, userID, product string, tokens int64, limit int64, now time.Time) (ai.Allowance, error)
}

// dayKey formats now (UTC) as the calendar day the allowance resets on.
func dayKey(now time.Time) string {
	return now.UTC().Format("2006-01-02")
}

// resetsAt returns the start of the next UTC day after now — the instant the
// daily allowance next resets.
func resetsAt(now time.Time) time.Time {
	y, m, d := now.UTC().Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, time.UTC)
}
