// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"fmt"
	"iter"

	"github.com/strongo/aichat/ai"
)

// Router implements ai.LLMProvider: it resolves ai.ModelAuto/"" to a
// configured default model, allows an explicit allowlist of concrete models,
// and rejects anything else with ai.ErrCodeInvalid — without calling
// Upstream. When Upstream is nil, Stream reports ai.ErrCodeUpstream
// immediately (the "no key configured" case: the route stays registered and
// answers 503-shaped errors instead of failing to start).
type Router struct {
	Upstream     ai.LLMProvider
	DefaultModel string
	// AllowedModels is the set of concrete model IDs callers may request
	// explicitly, in addition to DefaultModel (always allowed).
	AllowedModels map[string]bool
}

// NewRouter builds a Router. allowedModels need not include defaultModel.
func NewRouter(upstream ai.LLMProvider, defaultModel string, allowedModels ...string) *Router {
	allowed := make(map[string]bool, len(allowedModels))
	for _, m := range allowedModels {
		allowed[m] = true
	}
	return &Router{Upstream: upstream, DefaultModel: defaultModel, AllowedModels: allowed}
}

// Name implements ai.LLMProvider.
func (r *Router) Name() string { return "sneat-cloud-router" }

// Stream implements ai.LLMProvider.
func (r *Router) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	model := req.Model
	switch {
	case model == "" || model == ai.ModelAuto:
		req.Model = r.DefaultModel
	case model == r.DefaultModel || r.AllowedModels[model]:
		// explicit and allowed
	default:
		return errorStream(&ai.Error{Code: ai.ErrCodeInvalid, Message: fmt.Sprintf("model %q is not available", model)})
	}
	if r.Upstream == nil {
		return errorStream(&ai.Error{Code: ai.ErrCodeUpstream, Message: "no AI upstream is configured"})
	}
	return r.Upstream.Stream(ctx, req)
}

// errorStream yields the fatal (ev, err) pair the aichat contract defines —
// ai.Event{Type: EventError, Error: e} alongside e itself as the Go error,
// never (ev, nil) — followed by nothing else. Callers (see api4aicloud)
// translate the first item of a stream that never started into an HTTP
// error response.
func errorStream(e *ai.Error) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		yield(ai.Event{Type: ai.EventError, Error: e}, e)
	}
}
