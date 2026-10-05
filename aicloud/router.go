// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/strongo/aichat/ai"
)

// Router implements ai.LLMProvider: it resolves ai.ModelAuto/"" to a
// configured default model, allows an explicit allowlist of concrete models,
// and rejects anything else with ai.ErrCodeInvalid — without calling
// Upstream. When Upstream is nil, Stream reports ai.ErrCodeUpstream
// immediately (the "no key configured" case: the route stays registered and
// answers 502-shaped errors instead of failing to start).
//
// A Router built by NewRouter has one upstream and one default for every
// product. A Router built by NewTableRouter (router_table.go) holds a table of
// models, each served by its own provider, with settings per product; it is the
// same type, so the handler and the host see no difference.
type Router struct {
	Upstream     ai.LLMProvider
	DefaultModel string
	// AllowedModels is the set of concrete model IDs callers may request
	// explicitly, in addition to DefaultModel (always allowed).
	AllowedModels map[string]bool

	// table is set by NewTableRouter; nil for a Router built by NewRouter.
	table *modelTable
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

// Stream implements ai.LLMProvider. A request that names no model gets the
// product's default; a request that names a model is sent to that model's
// provider, or refused. Nothing is ever sent to a different model or provider
// than the one the request resolved to: when the upstream fails, its error is
// what the caller gets.
func (r *Router) Stream(ctx context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	rt, e := r.route(req.Product, req.Model)
	if e != nil {
		return errorStream(e)
	}
	req.Model = rt.info.ID
	if e := rt.ceilings.apply(&req); e != nil {
		return errorStream(e)
	}
	return rt.upstream.Stream(ctx, req)
}

// routed is where a request goes: the model it runs on, the upstream that serves
// it and the product's ceilings (zero for a Router built by NewRouter).
type routed struct {
	info     ModelInfo
	upstream ai.LLMProvider
	ceilings ceilings
}

// route resolves a request's model. The error is the one Stream yields: the
// invalid code for a model that is not served (not in the product's list, or its
// provider has no key), the upstream code when the default's upstream is not
// configured.
func (r *Router) route(product, requested string) (routed, *ai.Error) {
	if r.table != nil {
		return r.table.route(product, requested)
	}
	explicit := requested != "" && requested != ai.ModelAuto
	model := requested
	switch {
	case !explicit:
		model = r.DefaultModel
	case model == r.DefaultModel || r.AllowedModels[model]:
		// explicit and allowed
	default:
		return routed{}, notServed(model)
	}
	if r.Upstream == nil {
		return routed{}, errNoUpstream()
	}
	return routed{info: ModelInfo{ID: model, Default: model == r.DefaultModel}, upstream: r.Upstream}, nil
}

// Resolve reports the model a request of product naming requested ("" or
// ai.ModelAuto for none) would run on, or the error Stream would yield for the
// choice of model (an *ai.Error, reachable with errors.As). It sends nothing and
// does not apply the product's token ceilings: Stream also refuses a request
// larger than the product's input ceiling, and Resolve cannot know the size. The
// question meter uses it to apply the weight of the model a question runs on.
func (r *Router) Resolve(product, requested string) (ModelInfo, error) {
	rt, e := r.route(product, requested)
	if e != nil {
		return ModelInfo{}, e
	}
	return rt.info, nil
}

// Models lists the models a caller of product may request, in a stable order:
// the product's default is flagged. A model whose provider has no key is not
// listed. For a Router built by NewRouter the list is the default and the
// allowlist, with no class, and it is empty when there is no upstream (every
// request is refused then).
func (r *Router) Models(product string) []ModelInfo {
	if r.table != nil {
		return r.table.models(product)
	}
	if r.Upstream == nil {
		return nil
	}
	var out []ModelInfo
	if r.DefaultModel != "" {
		out = append(out, ModelInfo{ID: r.DefaultModel, Default: true})
	}
	var rest []string
	for m, ok := range r.AllowedModels {
		if ok && m != r.DefaultModel {
			rest = append(rest, m)
		}
	}
	slices.Sort(rest)
	for _, m := range rest {
		out = append(out, ModelInfo{ID: m})
	}
	return out
}

// ModelCatalog is what a handler or a meter needs from the router: the models a
// product may request, and what a request would run on. *Router implements it.
type ModelCatalog interface {
	Models(product string) []ModelInfo
	Resolve(product, requested string) (ModelInfo, error)
}

var _ ModelCatalog = (*Router)(nil)

func notServed(model string) *ai.Error {
	return &ai.Error{Code: ai.ErrCodeInvalid, Message: fmt.Sprintf("model %q is not available", model)}
}

func errNoUpstream() *ai.Error {
	return &ai.Error{Code: ai.ErrCodeUpstream, Message: "no AI upstream is configured"}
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
