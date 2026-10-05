// Copyright 2026 Sneat.app

package aicloud

import (
	"fmt"
	"sort"
	"strings"

	"github.com/strongo/aichat/ai"
)

// Model classes. The class of a model is what a plan allows and what the
// question meter weighs; the router only carries it.
const (
	ClassFast     = "fast"
	ClassStandard = "standard"
)

// ModelSpec is one row of the model table: a model ID a caller may request, the
// provider that serves it (a key of TableConfig.Providers) and its class.
type ModelSpec struct {
	ID       string
	Provider string
	Class    string
}

// ModelInfo is what a client may be told about a model it can request (the
// ai.models[] entries of the plan endpoint, less the weight, which is the
// meter's).
type ModelInfo struct {
	ID      string `json:"id"`
	Class   string `json:"class,omitempty"`
	Default bool   `json:"default,omitempty"`
	// Provider is the name of the provider that serves the model (empty for a
	// router with one upstream). It is for the host's own labels and cost
	// records and is never sent to a client.
	Provider string `json:"-"`
}

// ProductPolicy is the per-product part of the router's configuration. Every
// field is optional: an unset one keeps the router-wide setting.
type ProductPolicy struct {
	// DefaultModel is what a request naming no model of this product runs on.
	// Must be a model of the table.
	DefaultModel string
	// AllowedModels is the list of table models a caller of this product may
	// name. Empty means the product's default only: a product that is not given
	// a list is never given the whole table. The product's default (its own, or
	// the router-wide one it inherits) must be in the list: the router refuses
	// to start on a list that leaves its own default out.
	AllowedModels []string
	// MaxInputTokens refuses a request whose estimated input is larger. Zero
	// means no ceiling here. A caller of the handler reads the refusal as the
	// "model is not available" 400 (see the README), so leave it unset until the
	// handler can tell the two apart.
	MaxInputTokens int
	// MaxOutputTokens lowers the output ceiling of a request (and sets it for a
	// request that left it unset). Zero means no ceiling here.
	MaxOutputTokens int
}

// TableConfig is the configuration of a Router with several upstreams.
type TableConfig struct {
	// Providers maps a provider name to its upstream. It has an entry for every
	// provider the host knows, in lower case. A nil entry means "known, but no
	// key configured": its models are not listed and a request for one is
	// refused, never sent to another provider. A model that names a provider with
	// no entry at all is an error at start (a typo, a name in the wrong case).
	Providers map[string]ai.LLMProvider
	// Models is the table, in the order clients are shown it.
	Models []ModelSpec
	// DefaultModel is the default of every product that names none. Required, and
	// a model of the table.
	DefaultModel string
	// Products holds the per-product settings. A product with no entry gets the
	// router-wide default as its only model, and no ceilings: it is never given a
	// model it was not named for.
	Products map[string]ProductPolicy
}

// modelTable is the validated, immutable form of a TableConfig. Nothing in it
// changes after construction, so concurrent requests share no state.
type modelTable struct {
	providers    map[string]ai.LLMProvider
	specs        []ModelSpec
	byID         map[string]ModelSpec
	defaultModel string
	products     map[string]productRules
}

type productRules struct {
	defaultModel string
	allowed      map[string]bool // never empty: it holds at least the default
	ceilings     ceilings
}

// NewTableRouter builds a Router that reaches several upstreams at the same time,
// one per model. It returns an error for a table that cannot be served safely
// (an unnamed, duplicated or misclassified model, a model of a provider the host
// does not know, a default or allowed model that is not in the table); a known
// provider with no key is not an error: its models are simply unavailable. A
// host should also call Resolve(product, "") for every product it serves and
// refuse to start, or say so loudly, on an error: a product whose default has no
// key answers every request that names no model with the upstream error.
func NewTableRouter(cfg TableConfig) (*Router, error) {
	t := &modelTable{
		providers: make(map[string]ai.LLMProvider, len(cfg.Providers)),
		specs:     append([]ModelSpec(nil), cfg.Models...),
		byID:      make(map[string]ModelSpec, len(cfg.Models)),
		products:  make(map[string]productRules, len(cfg.Products)),
	}
	for name, up := range cfg.Providers {
		if up != nil {
			t.providers[name] = up
		}
	}
	byFolded := make(map[string]bool, len(cfg.Models))
	for _, m := range cfg.Models {
		switch {
		case m.ID == "":
			return nil, fmt.Errorf("aicloud: a model of the table has no ID")
		case m.Provider == "":
			return nil, fmt.Errorf("aicloud: model %q has no provider", m.ID)
		case m.Class != ClassFast && m.Class != ClassStandard:
			return nil, fmt.Errorf("aicloud: model %q has class %q, want %q or %q", m.ID, m.Class, ClassFast, ClassStandard)
		case m.ID == ai.ModelAuto:
			// the adapters replace "auto" with their own configured model, so the
			// model that ran would not be the one the table and the meter name
			return nil, fmt.Errorf("aicloud: %q cannot be the ID of a model: it means \"no model named\"", ai.ModelAuto)
		}
		if _, known := cfg.Providers[m.Provider]; !known {
			return nil, fmt.Errorf("aicloud: model %q names provider %q, which is not one of this host's providers (%s)", m.ID, m.Provider, strings.Join(providerNames(cfg.Providers), ", "))
		}
		if byFolded[strings.ToLower(m.ID)] {
			return nil, fmt.Errorf("aicloud: model %q is in the table twice (IDs that differ only by case are the same model)", m.ID)
		}
		byFolded[strings.ToLower(m.ID)] = true
		t.byID[m.ID] = m
	}
	if _, ok := t.byID[cfg.DefaultModel]; !ok {
		return nil, fmt.Errorf("aicloud: the default model %q is not in the table", cfg.DefaultModel)
	}
	t.defaultModel = cfg.DefaultModel
	for product, p := range cfg.Products {
		rules, err := t.rulesFor(product, p)
		if err != nil {
			return nil, err
		}
		t.products[product] = rules
	}
	return &Router{table: t}, nil
}

// providerNames lists the names of providers, sorted.
func providerNames(providers map[string]ai.LLMProvider) []string {
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (t *modelTable) rulesFor(product string, p ProductPolicy) (productRules, error) {
	rules := productRules{defaultModel: t.defaultModel}
	if p.DefaultModel != "" {
		if _, ok := t.byID[p.DefaultModel]; !ok {
			return rules, fmt.Errorf("aicloud: product %q: the default model %q is not in the table", product, p.DefaultModel)
		}
		rules.defaultModel = p.DefaultModel
	}
	rules.allowed = map[string]bool{rules.defaultModel: true}
	if len(p.AllowedModels) > 0 {
		rules.allowed = make(map[string]bool, len(p.AllowedModels))
		for _, id := range p.AllowedModels {
			if _, ok := t.byID[id]; !ok {
				return rules, fmt.Errorf("aicloud: product %q: allowed model %q is not in the table", product, id)
			}
			rules.allowed[id] = true
		}
		if !rules.allowed[rules.defaultModel] {
			return rules, fmt.Errorf("aicloud: product %q: its default model %q is not in its list of allowed models", product, rules.defaultModel)
		}
	}
	if p.MaxInputTokens < 0 || p.MaxOutputTokens < 0 {
		return rules, fmt.Errorf("aicloud: product %q: a token ceiling is negative", product)
	}
	rules.ceilings = ceilings{maxInputTokens: p.MaxInputTokens, maxOutputTokens: p.MaxOutputTokens}
	return rules, nil
}

func (t *modelTable) rules(product string) productRules {
	if r, ok := t.products[product]; ok {
		return r
	}
	return productRules{defaultModel: t.defaultModel, allowed: map[string]bool{t.defaultModel: true}}
}

func (r productRules) allows(id string) bool { return r.allowed[id] }

// route resolves a request to its model, its provider and its ceilings. A
// request that names no model gets the product's default; if that model's
// provider has no key the answer is the upstream error, as for a router with no
// upstream. A request that names a model is refused, with the same answer as an
// unknown model, when the model is outside the product's list or its provider
// has no key: there is no other model it could be sent to.
func (t *modelTable) route(product, requested string) (routed, *ai.Error) {
	rules := t.rules(product)
	explicit := requested != "" && requested != ai.ModelAuto
	id := requested
	if !explicit {
		id = rules.defaultModel
	}
	spec, known := t.byID[id]
	if !known || !rules.allows(id) {
		return routed{}, notServed(requested)
	}
	up := t.providers[spec.Provider]
	if up == nil {
		if explicit {
			return routed{}, notServed(requested)
		}
		return routed{}, errNoUpstream()
	}
	return routed{
		info:     ModelInfo{ID: id, Class: spec.Class, Provider: spec.Provider, Default: id == rules.defaultModel},
		upstream: up,
		ceilings: rules.ceilings,
	}, nil
}

func (t *modelTable) models(product string) []ModelInfo {
	rules := t.rules(product)
	var out []ModelInfo
	for _, spec := range t.specs {
		if t.providers[spec.Provider] == nil || !rules.allows(spec.ID) {
			continue
		}
		out = append(out, ModelInfo{ID: spec.ID, Class: spec.Class, Provider: spec.Provider, Default: spec.ID == rules.defaultModel})
	}
	return out
}

// ceilings are a product's per-call input and output limits.
type ceilings struct {
	maxInputTokens  int
	maxOutputTokens int
}

// apply refuses a request larger than the input ceiling and lowers its output
// ceiling. Zero ceilings change nothing.
func (c ceilings) apply(req *ai.ChatRequest) *ai.Error {
	if c.maxInputTokens > 0 && EstimatedInputTokens(*req) > c.maxInputTokens {
		return &ai.Error{Code: ai.ErrCodeInvalid, Message: "the request is larger than this product accepts"}
	}
	if c.maxOutputTokens > 0 && (req.MaxTokens <= 0 || req.MaxTokens > c.maxOutputTokens) {
		req.MaxTokens = c.maxOutputTokens
	}
	return nil
}

// charsPerToken is the same rough estimate the handler uses for its allowance
// checks (api4aicloud.estimatedCharsPerToken): a ceiling only has to bound a
// request, not bill it.
const charsPerToken = 4

// EstimatedInputTokens estimates what a request sends upstream, counting the
// same parts the handler counts (api4aicloud.estimatedInputChars). A test in
// api4aicloud pins that the two agree.
func EstimatedInputTokens(req ai.ChatRequest) int {
	n := len(req.System)
	for _, c := range req.Context {
		n += len(c.Text)
	}
	for _, t := range req.Tools {
		n += len(t.Name) + len(t.Description) + len(t.Schema)
	}
	for _, m := range req.Messages {
		n += len(m.Text) + len(m.ProviderState)
		for _, tc := range m.ToolCalls {
			n += len(tc.Name) + len(tc.Arguments)
		}
		for _, tr := range m.ToolResults {
			n += len(tr.Content)
		}
	}
	return n / charsPerToken
}
