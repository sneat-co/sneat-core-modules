// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/strongo/aichat/ai"
)

// namedUpstream is a fake provider that counts and remembers its calls under a
// lock, so tests can also run it from several goroutines.
type namedUpstream struct {
	name   string
	mu     sync.Mutex
	models []string
	reqs   []ai.ChatRequest
	fail   error
}

func (u *namedUpstream) Name() string { return u.name }

func (u *namedUpstream) Stream(_ context.Context, req ai.ChatRequest) iter.Seq2[ai.Event, error] {
	u.mu.Lock()
	u.models = append(u.models, req.Model)
	u.reqs = append(u.reqs, req)
	u.mu.Unlock()
	return func(yield func(ai.Event, error) bool) {
		if u.fail != nil {
			yield(ai.Event{Type: ai.EventError}, u.fail)
			return
		}
		yield(ai.Event{Type: ai.EventStarted, Provider: u.name}, nil)
		yield(ai.Event{Type: ai.EventCompleted}, nil)
	}
}

func (u *namedUpstream) calls() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.models...)
}

// threeProviders is the launch shape: three providers, one model each.
type threeProviders struct {
	deepseek, openai, anthropic *namedUpstream
}

func newThree() threeProviders {
	return threeProviders{&namedUpstream{name: "deepseek"}, &namedUpstream{name: "openai"}, &namedUpstream{name: "anthropic"}}
}

func (p threeProviders) config() TableConfig {
	return TableConfig{
		Providers: map[string]ai.LLMProvider{"deepseek": p.deepseek, "openai": p.openai, "anthropic": p.anthropic},
		Models: []ModelSpec{
			{ID: "ds-fast", Provider: "deepseek", Class: ClassFast},
			{ID: "oa-fast", Provider: "openai", Class: ClassFast},
			{ID: "an-cheap", Provider: "anthropic", Class: ClassStandard},
		},
		DefaultModel: "ds-fast",
		Products: map[string]ProductPolicy{
			"datatug": {
				DefaultModel:    "oa-fast",
				AllowedModels:   []string{"ds-fast", "oa-fast"},
				MaxInputTokens:  100,
				MaxOutputTokens: 2000,
			},
		},
	}
}

func mustTable(t *testing.T, cfg TableConfig) *Router {
	t.Helper()
	r, err := NewTableRouter(cfg)
	if err != nil {
		t.Fatalf("NewTableRouter: %v", err)
	}
	return r
}

func firstError(r *Router, req ai.ChatRequest) *ai.Error {
	var got *ai.Error
	for ev, err := range r.Stream(context.Background(), req) {
		if err != nil {
			var e *ai.Error
			if errors.As(err, &e) {
				got = e
			}
			_ = ev
			break
		}
	}
	return got
}

func TestTableRouter_eachModelReachesOwnProviderOnly(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())
	for _, tc := range []struct {
		model string
		want  *namedUpstream
	}{{"ds-fast", p.deepseek}, {"oa-fast", p.openai}, {"an-cheap", p.anthropic}} {
		before := map[string]int{"deepseek": len(p.deepseek.calls()), "openai": len(p.openai.calls()), "anthropic": len(p.anthropic.calls())}
		events := drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat", Model: tc.model}))
		if len(events) != 2 || events[0].Provider != tc.want.name {
			t.Fatalf("model %s: events %+v, want the stream of %s", tc.model, events, tc.want.name)
		}
		for _, u := range []*namedUpstream{p.deepseek, p.openai, p.anthropic} {
			want := before[u.name]
			if u == tc.want {
				want++
			}
			if got := len(u.calls()); got != want {
				t.Errorf("model %s: %s was called %d times, want %d", tc.model, u.name, got, want)
			}
		}
		if got := tc.want.calls(); got[len(got)-1] != tc.model {
			t.Errorf("provider saw model %q, want %q", got[len(got)-1], tc.model)
		}
	}
}

func TestTableRouter_noModelGetsTheProductsDefault(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat"}))
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat", Model: ai.ModelAuto}))
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "datatug"}))
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "datatug", Model: ai.ModelAuto}))
	if got := p.deepseek.calls(); len(got) != 2 || got[0] != "ds-fast" {
		t.Errorf("sneat (router default): deepseek calls = %v", got)
	}
	if got := p.openai.calls(); len(got) != 2 || got[0] != "oa-fast" {
		t.Errorf("datatug (product default): openai calls = %v", got)
	}
	if got := p.anthropic.calls(); len(got) != 0 {
		t.Errorf("anthropic called with no model named: %v", got)
	}
}

func TestTableRouter_modelOutsideProductListIsRefusedAndNothingIsSent(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())
	e := firstError(r, ai.ChatRequest{Product: "datatug", Model: "an-cheap"})
	if e == nil || e.Code != ai.ErrCodeInvalid {
		t.Fatalf("error = %+v, want code %q", e, ai.ErrCodeInvalid)
	}
	e = firstError(r, ai.ChatRequest{Product: "datatug", Model: "not-in-the-table"})
	if e == nil || e.Code != ai.ErrCodeInvalid {
		t.Fatalf("unknown model: error = %+v, want code %q", e, ai.ErrCodeInvalid)
	}
	for _, u := range []*namedUpstream{p.deepseek, p.openai, p.anthropic} {
		if c := u.calls(); len(c) != 0 {
			t.Errorf("%s was called: %v", u.name, c)
		}
	}
	// the same model is fine for a product that names no list
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat", Model: "an-cheap"}))
	if c := p.anthropic.calls(); len(c) != 1 {
		t.Errorf("sneat has no list: anthropic calls = %v, want 1", c)
	}
}

func TestTableRouter_providerWithoutKeyIsNotListedAndNeverReplaced(t *testing.T) {
	p := newThree()
	cfg := p.config()
	delete(cfg.Providers, "anthropic")
	cfg.Providers["openai"] = nil // a nil entry is "no key" as well
	r := mustTable(t, cfg)

	for _, product := range []string{"sneat", "datatug", "unknown-product"} {
		for _, m := range r.Models(product) {
			if m.ID == "an-cheap" || m.ID == "oa-fast" {
				t.Errorf("%s: %q is listed although its provider has no key", product, m.ID)
			}
		}
	}
	for _, m := range []string{"an-cheap", "oa-fast"} {
		e := firstError(r, ai.ChatRequest{Product: "sneat", Model: m})
		if e == nil || e.Code != ai.ErrCodeInvalid {
			t.Errorf("model %s: error = %+v, want code %q", m, e, ai.ErrCodeInvalid)
		}
	}
	// datatug's default is oa-fast, whose provider has no key: the answer is the
	// upstream error, and no other provider is tried
	e := firstError(r, ai.ChatRequest{Product: "datatug"})
	if e == nil || e.Code != ai.ErrCodeUpstream {
		t.Errorf("default without a key: error = %+v, want code %q", e, ai.ErrCodeUpstream)
	}
	for _, u := range []*namedUpstream{p.deepseek, p.openai, p.anthropic} {
		if c := u.calls(); len(c) != 0 {
			t.Errorf("%s was called: %v", u.name, c)
		}
	}
}

func TestTableRouter_noFallbackWhenTheChosenProviderFails(t *testing.T) {
	p := newThree()
	boom := &ai.Error{Code: ai.ErrCodeUpstream, Message: "provider down"}
	p.openai.fail = boom
	r := mustTable(t, p.config())
	for _, req := range []ai.ChatRequest{
		{Product: "sneat", Model: "oa-fast"}, // named
		{Product: "datatug"},                 // not named: the product's default
	} {
		var got error
		for _, err := range r.Stream(context.Background(), req) {
			got = err
		}
		if !errors.Is(got, boom) {
			t.Errorf("%+v: err = %v, want the provider's own error", req, got)
		}
	}
	if c := p.deepseek.calls(); len(c) != 0 {
		t.Errorf("deepseek was tried after openai failed: %v", c)
	}
	if c := p.anthropic.calls(); len(c) != 0 {
		t.Errorf("anthropic was tried after openai failed: %v", c)
	}
}

func TestTableRouter_requestsForTwoProvidersAtOnceShareNothing(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())
	const n = 200
	var wg sync.WaitGroup
	for _, model := range []string{"ds-fast", "oa-fast"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range n {
				drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat", Model: model}))
			}
		}()
	}
	wg.Wait()
	for u, model := range map[*namedUpstream]string{p.deepseek: "ds-fast", p.openai: "oa-fast"} {
		got := u.calls()
		if len(got) != n {
			t.Fatalf("%s: %d calls, want %d", u.name, len(got), n)
		}
		for _, m := range got {
			if m != model {
				t.Fatalf("%s saw model %q, want only %q", u.name, m, model)
			}
		}
	}
	if c := p.anthropic.calls(); len(c) != 0 {
		t.Errorf("anthropic was called: %v", c)
	}
}

func TestTableRouter_ceilings(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())
	last := func() ai.ChatRequest { c := p.openai.reqs; return c[len(c)-1] }

	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "datatug"}))
	if got := last().MaxTokens; got != 2000 {
		t.Errorf("unset MaxTokens = %d, want the product's output ceiling 2000", got)
	}
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "datatug", MaxTokens: 20480}))
	if got := last().MaxTokens; got != 2000 {
		t.Errorf("MaxTokens = %d, want it lowered to 2000", got)
	}
	drain(r.Stream(context.Background(), ai.ChatRequest{Product: "datatug", MaxTokens: 500}))
	if got := last().MaxTokens; got != 500 {
		t.Errorf("MaxTokens = %d, want 500 left as asked", got)
	}

	// input ceiling: 100 tokens is 400 characters, counted over every part
	at := ai.ChatRequest{Product: "datatug", Messages: []ai.Message{{Role: "user", Text: strings.Repeat("x", 400)}}}
	calls := len(p.openai.calls())
	if e := firstError(r, at); e != nil {
		t.Fatalf("a request at the ceiling was refused: %+v", e)
	}
	if got := len(p.openai.calls()); got != calls+1 {
		t.Errorf("a request exactly at the ceiling did not reach the provider (%d calls, want %d)", got, calls+1)
	}
	over := ai.ChatRequest{
		Product:  "datatug",
		System:   "ss",
		Context:  []ai.ContextBlock{{Text: "cc"}},
		Tools:    []ai.Tool{{Name: "n", Description: "d", Schema: []byte("{}")}},
		Messages: []ai.Message{{Role: "assistant", Text: strings.Repeat("x", 410), ProviderState: []byte("p"), ToolCalls: []ai.ToolCall{{Name: "t", Arguments: []byte("a")}}, ToolResults: []ai.ToolResult{{Content: "r"}}}},
	}
	calls = len(p.openai.calls())
	e := firstError(r, over)
	if e == nil || e.Code != ai.ErrCodeInvalid {
		t.Fatalf("a request over the input ceiling: error = %+v, want code %q", e, ai.ErrCodeInvalid)
	}
	if got := len(p.openai.calls()); got != calls {
		t.Errorf("a refused request reached the provider")
	}

	// a product with no policy has neither ceiling
	big := ai.ChatRequest{Product: "sneat", MaxTokens: 99999, Messages: []ai.Message{{Role: "user", Text: strings.Repeat("x", 100000)}}}
	drain(r.Stream(context.Background(), big))
	if got := p.deepseek.reqs[len(p.deepseek.reqs)-1].MaxTokens; got != 99999 {
		t.Errorf("sneat MaxTokens = %d, want unchanged", got)
	}
}

func TestTableRouter_modelsAndResolve(t *testing.T) {
	p := newThree()
	r := mustTable(t, p.config())

	want := map[string][]ModelInfo{
		"sneat": {{ID: "ds-fast", Class: ClassFast, Default: true}, {ID: "oa-fast", Class: ClassFast}, {ID: "an-cheap", Class: ClassStandard}},
		// datatug: its own default and its own list; an-cheap is outside it
		"datatug": {{ID: "ds-fast", Class: ClassFast}, {ID: "oa-fast", Class: ClassFast, Default: true}},
	}
	for product, w := range want {
		got := r.Models(product)
		if len(got) != len(w) {
			t.Fatalf("%s: models = %+v, want %+v", product, got, w)
		}
		for i := range w {
			if got[i] != w[i] {
				t.Errorf("%s: models[%d] = %+v, want %+v", product, i, got[i], w[i])
			}
		}
	}

	info, e := r.Resolve("datatug", "")
	if e != nil || info.ID != "oa-fast" || info.Class != ClassFast || !info.Default {
		t.Errorf("Resolve(datatug, none) = %+v, %v", info, e)
	}
	info, e = r.Resolve("sneat", "an-cheap")
	if e != nil || info.ID != "an-cheap" || info.Class != ClassStandard || info.Default {
		t.Errorf("Resolve(sneat, an-cheap) = %+v, %v", info, e)
	}
	if _, e = r.Resolve("datatug", "an-cheap"); e == nil || e.Code != ai.ErrCodeInvalid {
		t.Errorf("Resolve(datatug, an-cheap) error = %+v", e)
	}
	if n := len(p.deepseek.calls()) + len(p.openai.calls()) + len(p.anthropic.calls()); n != 0 {
		t.Errorf("Resolve sent %d requests upstream", n)
	}
}

func TestRouter_modelsOfASingleUpstreamRouter(t *testing.T) {
	r := NewRouter(&stubUpstream{}, "d", "z", "a", "d")
	got := r.Models("any")
	want := []ModelInfo{{ID: "d", Default: true}, {ID: "a"}, {ID: "z"}}
	if len(got) != len(want) {
		t.Fatalf("models = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("models[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	r.AllowedModels["off"] = false
	if len(r.Models("any")) != 3 {
		t.Error("an allowlist entry set to false must not be listed")
	}
	if got := NewRouter(nil, "").Models("any"); len(got) != 0 {
		t.Errorf("a router with no default lists %+v", got)
	}
	info, e := r.Resolve("any", "z")
	if e != nil || info.ID != "z" || info.Default {
		t.Errorf("Resolve = %+v, %v", info, e)
	}
}

func TestNewTableRouter_refusesATableThatCannotBeServedSafely(t *testing.T) {
	ok := func() TableConfig {
		return TableConfig{
			Models:       []ModelSpec{{ID: "a", Provider: "p", Class: ClassFast}, {ID: "b", Provider: "p", Class: ClassStandard}},
			DefaultModel: "a",
		}
	}
	cases := map[string]func(*TableConfig){
		"no model ID":              func(c *TableConfig) { c.Models[0].ID = "" },
		"no provider":              func(c *TableConfig) { c.Models[0].Provider = "" },
		"unknown class":            func(c *TableConfig) { c.Models[0].Class = "premium" },
		"no class":                 func(c *TableConfig) { c.Models[0].Class = "" },
		"duplicate model":          func(c *TableConfig) { c.Models[1].ID = "a" },
		"default not in the table": func(c *TableConfig) { c.DefaultModel = "zz" },
		"no default":               func(c *TableConfig) { c.DefaultModel = "" },
		"product default unknown": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {DefaultModel: "zz"}}
		},
		"product allowed unknown": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {AllowedModels: []string{"zz"}}}
		},
		"product list leaves out the inherited default": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {AllowedModels: []string{"b"}}}
		},
		"product list leaves out its own default": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {DefaultModel: "a", AllowedModels: []string{"b"}}}
		},
		"negative input ceiling": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {MaxInputTokens: -1}}
		},
		"negative output ceiling": func(c *TableConfig) {
			c.Products = map[string]ProductPolicy{"x": {MaxOutputTokens: -1}}
		},
	}
	if _, err := NewTableRouter(ok()); err != nil {
		t.Fatalf("the base config must be valid: %v", err)
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := ok()
			mutate(&cfg)
			if r, err := NewTableRouter(cfg); err == nil || r != nil {
				t.Errorf("got (%v, %v), want an error", r, err)
			}
		})
	}
}

func TestNewTableRouter_copiesItsConfiguration(t *testing.T) {
	p := newThree()
	cfg := p.config()
	r := mustTable(t, cfg)
	cfg.Models[0].ID = "changed"
	delete(cfg.Providers, "openai")
	if got := r.Models("sneat"); len(got) != 3 || got[0].ID != "ds-fast" {
		t.Errorf("a change to the caller's config reached the router: %+v", got)
	}
}
