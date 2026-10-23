// Copyright 2026 Sneat.app

package api4aicloud

import (
	"strings"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// decisionResponse is the body of POST /v0/ai/decision: cloudproto's
// DecisionResponse plus the additive trace. A client that does not know the
// field ignores it.
type decisionResponse struct {
	cloudproto.DecisionResponse
	Trace *decisionTrace `json:"trace,omitempty"`
}

// decisionTrace says who answered and what the selection policy made of it, so a
// client (and a demo's "how did it decide" panel) shows what really decided
// without comparing a probability to a number of its own.
type decisionTrace struct {
	// DecidedBy is the chain provider that decided ("decision-cache", "jev"...);
	// Engine the leaf engine that produced the answer (it differs from DecidedBy
	// when a cache or a combinator wrapped it).
	DecidedBy string `json:"decidedBy,omitempty"`
	Engine    string `json:"engine,omitempty"`
	// Strategy is the combinator that answered ("single", "fallback", "hedged",
	// "race"), "" for a plain provider.
	Strategy      string `json:"strategy,omitempty"`
	FallbackFired bool   `json:"fallbackFired,omitempty"`
	HedgeFired    bool   `json:"hedgeFired,omitempty"`
	// Calibrated and Provenance say what stands behind the numbers: a real
	// decision model, an LLM's self-report, or exact logic.
	Calibrated bool   `json:"calibrated"`
	Provenance string `json:"provenance,omitempty"`
	// Outcome is the selection policy's verdict (selected, several, uncertain,
	// none, unscored, accepted, deterministic, floor, invalid). For an answer the
	// chain did not accept it is the verdict of the last attempt that was refused.
	Outcome string `json:"outcome,omitempty"`
	// CacheHit is true when the decision cache answered and no engine ran.
	CacheHit bool `json:"cacheHit"`
	// StoppedBy is set when the chain stopped early at an exhausted allowance or
	// budget, or a misconfigured engine, instead of trying its next provider.
	StoppedBy string `json:"stoppedBy,omitempty"`
	// Attempts lists each provider or engine tried, in start order, with its
	// outcome, latency and usage. A failure's detail is not carried (it can name
	// an upstream); the detail of a policy verdict is.
	Attempts []decision.Attempt `json:"attempts"`
}

// newDecisionTrace builds the response trace from the chain's own.
func newDecisionTrace(tr decision.Trace) *decisionTrace {
	out := &decisionTrace{
		DecidedBy: tr.DecidedBy, Engine: tr.Engine, Strategy: tr.Strategy,
		FallbackFired: tr.FallbackFired, HedgeFired: tr.HedgeFired,
		Calibrated: tr.Calibrated, Provenance: string(tr.Provenance),
		Outcome:   policyOutcome(tr),
		CacheHit:  tr.Engine == aicloud.DecisionCacheName,
		StoppedBy: tr.StoppedBy,
		Attempts:  make([]decision.Attempt, 0, len(tr.Attempts)),
	}
	for _, a := range tr.Attempts {
		if !policyVerdictAttempt(a.Outcome) {
			a.Detail = "" // an error's text can name an upstream: it stays in the logs
		}
		out.Attempts = append(out.Attempts, a)
	}
	return out
}

// policyVerdictAttempt reports an attempt outcome whose Detail is produced by the
// decision package from the selection policy (a verdict and a reason code), never
// from an engine's error text.
func policyVerdictAttempt(outcome string) bool {
	switch outcome {
	case decision.AttemptDecided, decision.AttemptUncertain, decision.AttemptLowConfidence, decision.AttemptInvalid:
		return true
	}
	return false
}

// policyOutcome is the selection policy's verdict on the answer. A chain that
// accepted an answer records it on the trace. One that did not (it returns
// ok=false) leaves the verdict only on the refused attempt's detail
// ("uncertain: narrow_gap", "none: none_of_these"): the last such attempt's
// verdict is reported, so a client sees "uncertain" or "none" and not just
// that nothing decided.
func policyOutcome(tr decision.Trace) string {
	if tr.Outcome != "" {
		return string(tr.Outcome)
	}
	for i := len(tr.Attempts) - 1; i >= 0; i-- {
		a := tr.Attempts[i]
		switch a.Outcome {
		case decision.AttemptInvalid:
			return string(decision.OutcomeInvalid)
		case decision.AttemptUncertain:
			verdict, _, _ := strings.Cut(a.Detail, ":")
			if knownOutcome(decision.Outcome(verdict)) {
				return verdict
			}
			return string(decision.OutcomeUncertain)
		}
	}
	return ""
}

func knownOutcome(o decision.Outcome) bool {
	switch o {
	case decision.OutcomeSelected, decision.OutcomeSeveral, decision.OutcomeUncertain, decision.OutcomeNone,
		decision.OutcomeUnscored, decision.OutcomeAccepted, decision.OutcomeDeterministic, decision.OutcomeFloor, decision.OutcomeInvalid:
		return true
	}
	return false
}

// candidatesBefore counts the options a request offers the engine: the
// taxonomy's module/intent pairs, a module with no intents counting once.
func candidatesBefore(t decision.Taxonomy) int {
	n := 0
	for _, m := range t.Modules {
		n += max(len(m.Intents), 1)
	}
	return n
}
