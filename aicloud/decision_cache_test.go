// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/aichat/ai/decision/compose"
	"github.com/strongo/aichat/ai/session"
)

// ---- fakes ----

// memCacheStore is an in-memory DecisionCacheStore with call counters and
// error injection. It is a fake of the interface, not of the database: the
// Firestore-backed implementation is tested against the in-memory dalgo
// database in facade4aicloud.
type memCacheStore struct {
	mu                         sync.Mutex
	entries                    map[string]DecisionCacheEntry
	gets, puts, touches        int
	getErr, putErr, touchErr   error
	lastTouchNow, lastTouchExp time.Time
}

func newMemCacheStore() *memCacheStore {
	return &memCacheStore{entries: map[string]DecisionCacheEntry{}}
}

func (s *memCacheStore) Get(_ context.Context, key string) (DecisionCacheEntry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	if s.getErr != nil {
		return DecisionCacheEntry{}, false, s.getErr
	}
	e, ok := s.entries[key]
	return e, ok, nil
}

func (s *memCacheStore) Put(_ context.Context, key string, e DecisionCacheEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.puts++
	if s.putErr != nil {
		return s.putErr
	}
	s.entries[key] = e
	return nil
}

func (s *memCacheStore) Touch(_ context.Context, key string, now, exp time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touches++
	s.lastTouchNow, s.lastTouchExp = now, exp
	if s.touchErr != nil {
		return s.touchErr
	}
	if e, ok := s.entries[key]; ok {
		e.HitCount++
		e.LastHitAt, e.ExpiresAt = now, exp
		s.entries[key] = e
	}
	return nil
}

// onlyKey returns the single stored key.
func (s *memCacheStore) onlyKey(t *testing.T) string {
	t.Helper()
	if len(s.entries) != 1 {
		t.Fatalf("store has %d entries, want 1", len(s.entries))
	}
	for k := range s.entries {
		return k
	}
	return ""
}

// stubEngine is a plain (not traced) provider.
type stubEngine struct {
	name    string
	d       decision.Decision
	ok      bool
	err     error
	timeout time.Duration
	calls   int
	last    decision.Request
}

func (s *stubEngine) Name() string { return s.name }
func (s *stubEngine) Decide(_ context.Context, req decision.Request) (decision.Decision, bool, error) {
	s.calls++
	s.last = req
	return s.d, s.ok, s.err
}

// timeoutEngine adds DecisionTimeout to stubEngine.
type timeoutEngine struct{ *stubEngine }

func (t timeoutEngine) DecisionTimeout() time.Duration { return t.timeout }

// tracedEngine is a stub that reports its own Report.
type tracedEngine struct {
	*stubEngine
	rep decision.Report
}

func (t tracedEngine) DecideTraced(ctx context.Context, req decision.Request) (decision.Decision, bool, decision.Report, error) {
	d, ok, err := t.Decide(ctx, req)
	return d, ok, t.rep, err
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

var cacheT0 = time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)

// ---- fixtures ----

func cacheTaxonomy() decision.Taxonomy {
	return decision.Taxonomy{Modules: []decision.ModuleSpec{{Name: "choose:measure", Intents: []string{"Invoice.Total", "Invoice.Tax"}}}}
}

func cacheRequest(text string) decision.Request {
	return decision.Request{Product: "datatug-demo", Text: text, Taxonomy: cacheTaxonomy(), Now: cacheT0}
}

// jevDecision is a clear calibrated answer: 0.9 against 0.1.
func jevDecision() decision.Decision {
	return decision.Decision{
		Module:      decision.Scored{Value: "choose:measure", Confidence: 0.95},
		Intent:      decision.Scored{Value: "Invoice.Total", Confidence: 0.95},
		Interaction: decision.InteractionQuestion,
		Scores:      map[string]float64{"Invoice.Total": 0.9, "Invoice.Tax": 0.1},
		Calibrated:  true,
		Model:       "jev-1.13.0",
	}
}

type cacheRig struct {
	engine *stubEngine
	store  *memCacheStore
	clock  *fakeClock
	cache  *CachingProvider
}

func newCacheRig(t *testing.T, mutate func(*stubEngine, *DecisionCacheConfig)) *cacheRig {
	t.Helper()
	r := &cacheRig{engine: &stubEngine{name: ProviderJev, d: jevDecision(), ok: true}, store: newMemCacheStore(), clock: &fakeClock{t: cacheT0}}
	cfg := DecisionCacheConfig{Store: r.store, Engine: ProviderJev, Model: "jev-1.13.0", Now: r.clock.now}
	if mutate != nil {
		mutate(r.engine, &cfg)
	}
	if cfg.Inner == nil {
		cfg.Inner = r.engine
	}
	c, err := NewCachingProvider(cfg)
	if err != nil {
		t.Fatalf("NewCachingProvider: %v", err)
	}
	r.cache = c
	return r
}

// chainOver wraps the cache in a decision.Chain with the narrowing policy, as
// the host does.
func chainOver(p decision.Provider) decision.Chain {
	pol := decision.NarrowingPolicy()
	return decision.Chain{Providers: []decision.Provider{p}, Policy: &pol}
}

// ---- construction ----

func TestNewCachingProvider_validation(t *testing.T) {
	inner := &stubEngine{name: "jev"}
	bad := decision.NarrowingPolicy()
	bad.MinConfidence = 0
	tests := []struct {
		name string
		cfg  DecisionCacheConfig
	}{
		{"no inner", DecisionCacheConfig{Store: newMemCacheStore()}},
		{"no store", DecisionCacheConfig{Inner: inner}},
		{"invalid policy", DecisionCacheConfig{Inner: inner, Store: newMemCacheStore(), Policy: bad}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewCachingProvider(tt.cfg); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestNewCachingProvider_defaults(t *testing.T) {
	inner := &stubEngine{name: "jev"}
	c, err := NewCachingProvider(DecisionCacheConfig{Inner: inner, Store: newMemCacheStore()})
	if err != nil {
		t.Fatal(err)
	}
	if c.Name() != DecisionCacheName || c.Name() != "decision-cache" {
		t.Errorf("Name = %q", c.Name())
	}
	if c.engine != "jev" {
		t.Errorf("engine defaults to the inner provider's name, got %q", c.engine)
	}
	if c.ttl != DefaultDecisionCacheTTL || DefaultDecisionCacheTTL != 30*24*time.Hour {
		t.Errorf("ttl = %v", c.ttl)
	}
	if c.now == nil {
		t.Error("now must default")
	}
	if c.judge.Policy == nil || c.judge.Policy.Name != "narrowing" {
		t.Errorf("policy defaults to the narrowing policy, got %+v", c.judge.Policy)
	}
	if len(c.products) != 0 {
		t.Errorf("products = %v, want every product", c.products)
	}
	if _, ok := c.traced.(*compose.Engine); !ok {
		t.Errorf("a plain provider is wrapped in compose.Single, got %T", c.traced)
	}
}

func TestNewCachingProvider_tracedInnerIsUsedAsIs(t *testing.T) {
	inner := tracedEngine{stubEngine: &stubEngine{name: "jev"}}
	c, err := NewCachingProvider(DecisionCacheConfig{Inner: inner, Store: newMemCacheStore()})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.traced.(tracedEngine); !ok {
		t.Errorf("a traced provider is not wrapped again, got %T", c.traced)
	}
}

func TestCachingProvider_DecisionTimeoutIsForwarded(t *testing.T) {
	plain := &stubEngine{name: "jev"}
	c, _ := NewCachingProvider(DecisionCacheConfig{Inner: plain, Store: newMemCacheStore()})
	if got := c.DecisionTimeout(); got != 0 {
		t.Errorf("a wrapped provider with no timeout leaves the chain default, got %v", got)
	}
	withTimeout := timeoutEngine{&stubEngine{name: "jev", timeout: 2700 * time.Millisecond}}
	c, _ = NewCachingProvider(DecisionCacheConfig{Inner: withTimeout, Store: newMemCacheStore()})
	if got := c.DecisionTimeout(); got != 2700*time.Millisecond {
		t.Errorf("DecisionTimeout = %v, want the wrapped provider's 2.7s", got)
	}
	hedged := compose.Hedged(withTimeout, &stubEngine{name: "llm-decider"}, 600*time.Millisecond)
	c, _ = NewCachingProvider(DecisionCacheConfig{Inner: hedged, Store: newMemCacheStore()})
	if got, want := c.DecisionTimeout(), hedged.DecisionTimeout(); got != want || got <= 0 {
		t.Errorf("DecisionTimeout = %v, want the hedged engine's %v", got, want)
	}
}

// ---- miss, store, hit ----

func TestCachingProvider_missStoresAndHitServes(t *testing.T) {
	r := newCacheRig(t, nil)
	chain := chainOver(r.cache)
	req := cacheRequest("Which measure is the total?")

	// Miss: the engine answers, the cache stores.
	d, ok, tr := chain.Decide(context.Background(), req)
	if !ok || !d.Actionable() || d.Intent.Value != "Invoice.Total" {
		t.Fatalf("miss: ok=%v actionable=%v d=%+v", ok, d.Actionable(), d)
	}
	if r.engine.calls != 1 || r.store.puts != 1 {
		t.Fatalf("miss: engine calls=%d puts=%d, want 1 and 1", r.engine.calls, r.store.puts)
	}
	if tr.DecidedBy != DecisionCacheName || tr.Engine != ProviderJev {
		t.Errorf("miss trace: DecidedBy=%q Engine=%q, want the cache deciding and jev answering", tr.DecidedBy, tr.Engine)
	}
	if len(tr.Attempts) != 1 || tr.Attempts[0].Provider != ProviderJev {
		t.Errorf("miss trace lists the engine that ran: %+v", tr.Attempts)
	}

	// Hit: a second visitor with the same wording and a different spelling.
	clock := r.clock
	clock.t = cacheT0.Add(time.Hour)
	d2, ok, tr2 := chain.Decide(context.Background(), cacheRequest("  which MEASURE is the   total?! "))
	if !ok || !d2.Actionable() || d2.Intent.Value != "Invoice.Total" {
		t.Fatalf("hit: ok=%v actionable=%v d=%+v", ok, d2.Actionable(), d2)
	}
	if r.engine.calls != 1 {
		t.Errorf("hit: the engine ran again (%d calls)", r.engine.calls)
	}
	if tr2.DecidedBy != DecisionCacheName || tr2.Engine != DecisionCacheName {
		t.Errorf("hit trace: DecidedBy=%q Engine=%q", tr2.DecidedBy, tr2.Engine)
	}
	if len(tr2.Attempts) != 1 || tr2.Attempts[0].Provider != DecisionCacheName || tr2.Attempts[0].Outcome != decision.AttemptDecided || tr2.Attempts[0].Usage != nil {
		t.Errorf("hit attempts = %+v", tr2.Attempts)
	}
	e := r.store.entries[r.store.onlyKey(t)]
	if e.HitCount != 1 || !e.LastHitAt.Equal(clock.t) || !e.ExpiresAt.Equal(clock.t.Add(DefaultDecisionCacheTTL)) {
		t.Errorf("the hit must slide the TTL and count: %+v", e)
	}
}

func TestCachingProvider_hitIsRejudgedNotTrusted(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	if _, ok, err := r.cache.Decide(context.Background(), req); !ok || err != nil {
		t.Fatalf("seed: ok=%v err=%v", ok, err)
	}
	e := r.store.entries[r.store.onlyKey(t)]

	// What storage holds, decoded, is not actionable (aichat v0.7.0).
	var stored decision.Decision
	if err := json.Unmarshal([]byte(e.Decision), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Actionable() {
		t.Fatal("a decoded stored decision must not be actionable by itself")
	}

	// A hit is served already re-judged, by the cache's own policy.
	got, ok, err := r.cache.Decide(context.Background(), req)
	if err != nil || !ok || !got.Actionable() || got.Outcome != decision.OutcomeSelected {
		t.Fatalf("hit: ok=%v err=%v actionable=%v outcome=%q", ok, err, got.Actionable(), got.Outcome)
	}
	if r.engine.calls != 1 {
		t.Fatalf("hit must not call the engine, calls=%d", r.engine.calls)
	}
}

// A policy that no longer accepts a stored decision makes it a miss: the
// stored Outcome ("selected") is a record, not a verdict.
func TestCachingProvider_storedDecisionTheCurrentPolicyRefusesIsAMiss(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	if _, ok, _ := r.cache.Decide(context.Background(), req); !ok {
		t.Fatal("seed failed")
	}
	// The same entry, read by a cache whose policy demands a bigger gap.
	strict := decision.NarrowingPolicy()
	strict.MinGap = 0.95
	c2, err := NewCachingProvider(DecisionCacheConfig{Inner: r.engine, Store: r.store, Policy: strict, Engine: ProviderJev, Model: "jev-1.13.0", Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := c2.Decide(context.Background(), req); !ok {
		t.Fatal("the engine's answer still returns on a miss")
	}
	if r.engine.calls != 2 {
		t.Errorf("the refused hit must fall through to the engine, calls=%d", r.engine.calls)
	}
	// Under the strict policy the engine's own answer is not storable either: the
	// entry the first cache wrote is untouched (still one put).
	if r.store.puts != 1 {
		t.Errorf("puts = %d, want 1 (a refused answer is not stored)", r.store.puts)
	}
}

func TestCachingProvider_storedEntryProblemsAreMisses(t *testing.T) {
	seed := func(t *testing.T) (*cacheRig, decision.Request, string) {
		r := newCacheRig(t, nil)
		req := cacheRequest("measure")
		if _, ok, _ := r.cache.Decide(context.Background(), req); !ok {
			t.Fatal("seed failed")
		}
		return r, req, r.store.onlyKey(t)
	}
	tests := []struct {
		name   string
		damage func(r *cacheRig, key string)
	}{
		{"expired", func(r *cacheRig, _ string) { r.clock.t = cacheT0.Add(DefaultDecisionCacheTTL) }},
		{"no expiry", func(r *cacheRig, key string) {
			e := r.store.entries[key]
			e.ExpiresAt = time.Time{}
			r.store.entries[key] = e
		}},
		{"not a decision", func(r *cacheRig, key string) {
			e := r.store.entries[key]
			e.Decision = "{not json"
			r.store.entries[key] = e
		}},
		{"read error", func(r *cacheRig, _ string) { r.store.getErr = errors.New("firestore down") }},
		{"stored as uncalibrated", func(r *cacheRig, key string) {
			e := r.store.entries[key]
			e.Decision = strings.Replace(e.Decision, `"calibrated":true`, `"calibrated":false`, 1)
			r.store.entries[key] = e
		}},
		{"stored taxonomy no longer matches", func(r *cacheRig, key string) {
			e := r.store.entries[key]
			e.Decision = strings.Replace(e.Decision, `"choose:measure"`, `"choose:gone"`, 1)
			r.store.entries[key] = e
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, req, key := seed(t)
			tt.damage(r, key)
			d, ok, err := r.cache.Decide(context.Background(), req)
			if err != nil || !ok || d.Intent.Value != "Invoice.Total" {
				t.Fatalf("the engine must answer: ok=%v err=%v d=%+v", ok, err, d)
			}
			if r.engine.calls != 2 {
				t.Errorf("engine calls = %d, want 2 (the damaged entry is a miss)", r.engine.calls)
			}
		})
	}
}

func TestCachingProvider_touchFailureStillServesTheHit(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	_, _, _ = r.cache.Decide(context.Background(), req)
	r.store.touchErr = errors.New("write failed")
	d, ok, err := r.cache.Decide(context.Background(), req)
	if err != nil || !ok || d.Intent.Value != "Invoice.Total" || r.engine.calls != 1 {
		t.Fatalf("ok=%v err=%v calls=%d", ok, err, r.engine.calls)
	}
}

func TestCachingProvider_putFailureStillAnswers(t *testing.T) {
	r := newCacheRig(t, nil)
	r.store.putErr = errors.New("write failed")
	d, ok, err := r.cache.Decide(context.Background(), cacheRequest("measure"))
	if err != nil || !ok || d.Intent.Value != "Invoice.Total" {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

// ---- what is stored ----

func TestCachingProvider_storesNoQuestionText(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("Which MEASURE is the total sold per customer in Norway?")
	if _, ok, _ := r.cache.Decide(context.Background(), req); !ok {
		t.Fatal("seed failed")
	}
	key := r.store.onlyKey(t)
	e := r.store.entries[key]
	blob := strings.ToLower(key + "|" + e.Product + "|" + e.Engine + "|" + e.Model + "|" + e.Decision)
	for _, word := range []string{"norway", "customer", "sold", "per customer"} {
		if strings.Contains(blob, word) {
			t.Errorf("stored entry contains question text %q: %s", word, blob)
		}
	}
	if len(key) != 64 {
		t.Errorf("key %q is not a hex SHA-256", key)
	}
	if e.Engine != ProviderJev || e.Model != "jev-1.13.0" || e.Product != "datatug-demo" {
		t.Errorf("entry = %+v", e)
	}
	if !e.CreatedAt.Equal(cacheT0) || !e.ExpiresAt.Equal(cacheT0.Add(DefaultDecisionCacheTTL)) || e.HitCount != 0 {
		t.Errorf("entry times = %+v", e)
	}
}

func TestCachingProvider_onlyAPassingCalibratedDecisionIsStored(t *testing.T) {
	uncertain := jevDecision()
	uncertain.Scores = map[string]float64{"Invoice.Total": 0.55, "Invoice.Tax": 0.45}
	uncertain.Intent.Confidence = 0.55
	selfReported := jevDecision()
	selfReported.Calibrated = false
	selfReported.Scores = nil
	calibratedNoScores := jevDecision()
	calibratedNoScores.Scores = nil // the policy would ACCEPT it as an uncalibrated one
	invalid := jevDecision()
	invalid.Module.Value = "choose:unknown"
	withSlots := jevDecision()
	withSlots.Slots = map[string]string{"title": "my own words"}
	withExpr := jevDecision()
	withExpr.Reference = &decision.Reference{Kind: "x", Expression: "my dentist appointment"}
	withKindOnly := jevDecision()
	withKindOnly.Reference = &decision.Reference{Kind: "x"}
	contradicting := jevDecision()
	contradicting.Scores = map[string]float64{"Invoice.Total": 0.2, "Invoice.Tax": 0.8}

	tests := []struct {
		name      string
		d         decision.Decision
		ok        bool
		err       error
		wantErr   bool // the wrapped engine's own validation turns the answer into an error
		wantStore bool
	}{
		{"clear calibrated answer", jevDecision(), true, nil, false, true},
		{"reference with a kind only", withKindOnly, true, nil, false, true},
		{"uncertain answer", uncertain, true, nil, false, false},
		{"self-reported answer", selfReported, true, nil, false, false},
		{"calibrated without scores", calibratedNoScores, true, nil, false, false},
		{"fails validation", invalid, true, nil, true, false},
		{"carries slots", withSlots, true, nil, false, false},
		{"carries a reference expression", withExpr, true, nil, false, false},
		{"contradicts its own scores", contradicting, true, nil, false, false},
		{"abstained", decision.Decision{}, false, nil, false, false},
		{"engine failed", decision.Decision{}, false, errors.New("boom"), true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newCacheRig(t, func(e *stubEngine, _ *DecisionCacheConfig) { e.d, e.ok, e.err = tt.d, tt.ok, tt.err })
			d, ok, err := r.cache.Decide(context.Background(), cacheRequest("measure"))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want an error: %v", err, tt.wantErr)
			}
			if !tt.wantErr && ok != tt.ok {
				t.Fatalf("ok = %v, want %v (the cache returns the engine's answer untouched)", ok, tt.ok)
			}
			if tt.ok && !tt.wantErr && d.Module.Value != tt.d.Module.Value {
				t.Errorf("the engine's answer must be returned as is, got %+v", d)
			}
			if stored := r.store.puts > 0; stored != tt.wantStore {
				t.Errorf("stored = %v, want %v", stored, tt.wantStore)
			}
		})
	}
}

// A decision from an engine built with compose.WithPolicy carries its own
// refusal in Outcome; the cache keeps a refusal rather than upgrade it.
func TestCachingProvider_anEnginesRecordedRefusalIsNotStored(t *testing.T) {
	r := newCacheRig(t, func(e *stubEngine, cfg *DecisionCacheConfig) {
		e.d.Scores = map[string]float64{"Invoice.Total": 0.55, "Invoice.Tax": 0.45}
		e.d.Intent.Confidence = 0.55
		cfg.Inner = compose.Single(e, compose.WithName(ProviderJev), compose.WithPolicy(decision.NarrowingPolicy()))
	})
	d, ok, err := r.cache.Decide(context.Background(), cacheRequest("measure"))
	if err != nil || !ok || d.Actionable() {
		t.Fatalf("ok=%v err=%v actionable=%v: an uncertain answer is returned but not actionable", ok, err, d.Actionable())
	}
	if r.store.puts != 0 {
		t.Errorf("a refused answer must not be stored")
	}
}

// ---- the key ----

func TestCachingProvider_keyIdentity(t *testing.T) {
	r := newCacheRig(t, nil)
	base := cacheRequest("Which measure?")
	baseKey, ok := r.cache.key(base)
	if !ok {
		t.Fatal("not cacheable")
	}

	sameKey := map[string]func(*decision.Request){
		"normalised text":    func(q *decision.Request) { q.Text = "  which   MEASURE?!. " },
		"request time":       func(q *decision.Request) { q.Now = q.Now.Add(48 * time.Hour) },
		"time zone":          func(q *decision.Request) { q.TZ = "Europe/Oslo" },
		"interaction id":     func(q *decision.Request) { q.InteractionID = "9b2c7d1e-0000-4000-8000-000000000001" },
		"client context":     func(q *decision.Request) { q.ClientContext = &ai.ClientContext{SessionID: "s1"} },
		"empty recent":       func(q *decision.Request) { q.Recent = []string{} },
		"empty context":      func(q *decision.Request) { q.Context = map[string]any{} },
		"nil vs empty state": func(q *decision.Request) { q.State = session.State{} },
	}
	for name, mut := range sameKey {
		t.Run("same/"+name, func(t *testing.T) {
			q := base
			mut(&q)
			if got, _ := r.cache.key(q); got != baseKey {
				t.Errorf("key changed for %s", name)
			}
		})
	}

	diffKey := map[string]func(*decision.Request){
		"product":  func(q *decision.Request) { q.Product = "datatug" },
		"text":     func(q *decision.Request) { q.Text = "Which other measure?" },
		"taxonomy": func(q *decision.Request) { q.Taxonomy.Modules[0].Intents = []string{"Invoice.Total"} },
		"taxonomy descriptions": func(q *decision.Request) {
			q.Taxonomy.Descriptions = map[string]string{"choose:measure": "pick the measure"}
		},
		"state": func(q *decision.Request) {
			q.State.Focused = &session.EntityRef{Type: "plan", Keys: map[string]string{"id": "p1"}}
		},
		"recent":  func(q *decision.Request) { q.Recent = []string{"previous question"} },
		"context": func(q *decision.Request) { q.Context = map[string]any{"plan": "Invoice by Country"} },
	}
	for name, mut := range diffKey {
		t.Run("different/"+name, func(t *testing.T) {
			q := base
			q.Taxonomy = cacheTaxonomy() // do not share the slice with base
			mut(&q)
			got, ok := r.cache.key(q)
			if !ok || got == baseKey {
				t.Errorf("key must change for %s", name)
			}
		})
	}

	t.Run("different/engine", func(t *testing.T) {
		other := newCacheRig(t, func(_ *stubEngine, cfg *DecisionCacheConfig) { cfg.Engine = "other" })
		if got, _ := other.cache.key(base); got == baseKey {
			t.Error("the engine is part of the key")
		}
	})
	t.Run("different/model version", func(t *testing.T) {
		other := newCacheRig(t, func(_ *stubEngine, cfg *DecisionCacheConfig) { cfg.Model = "jev-1.14.0" })
		if got, _ := other.cache.key(base); got == baseKey {
			t.Error("the model version is part of the key")
		}
	})
	t.Run("fields are not concatenated ambiguously", func(t *testing.T) {
		a := base
		a.Product, a.Text = "ab", "c"
		b := base
		b.Product, b.Text = "a", "bc"
		ka, _ := r.cache.key(a)
		kb, _ := r.cache.key(b)
		if ka == kb {
			t.Error("(ab, c) and (a, bc) must not collide")
		}
	})
}

func TestCachingProvider_bypass(t *testing.T) {
	t.Run("product not enabled", func(t *testing.T) {
		r := newCacheRig(t, func(_ *stubEngine, cfg *DecisionCacheConfig) { cfg.Products = []string{"datatug-demo"} })
		q := cacheRequest("measure")
		q.Product = "sneat"
		if _, ok, _ := r.cache.Decide(context.Background(), q); !ok {
			t.Fatal("the engine still answers")
		}
		if r.store.gets+r.store.puts != 0 {
			t.Error("a product outside the list must not touch the store")
		}
		q.Product = "datatug-demo"
		_, _, _ = r.cache.Decide(context.Background(), q)
		if r.store.puts != 1 {
			t.Error("a listed product is cached")
		}
	})
	t.Run("empty text", func(t *testing.T) {
		r := newCacheRig(t, nil)
		if _, ok, _ := r.cache.Decide(context.Background(), cacheRequest("  ?!  ")); !ok {
			t.Fatal("the engine still answers")
		}
		if r.store.gets+r.store.puts != 0 {
			t.Error("a request with no text must not touch the store")
		}
	})
}

// A request whose parts cannot be encoded is passed through uncached, whichever
// part it is; and a decision that cannot be encoded is not stored.
func TestCachingProvider_encodingFailures(t *testing.T) {
	req := cacheRequest("measure")
	req.Recent = []string{"previous"}
	req.Context = map[string]any{"k": "v"}
	for failAt := 1; failAt <= 4; failAt++ {
		r := newCacheRig(t, nil)
		n := 0
		r.cache.marshal = func(v any) ([]byte, error) {
			n++
			if n == failAt {
				return nil, errors.New("cannot encode")
			}
			return json.Marshal(v)
		}
		if _, ok, err := r.cache.Decide(context.Background(), req); !ok || err != nil {
			t.Fatalf("failAt=%d: the engine must still answer: ok=%v err=%v", failAt, ok, err)
		}
		if r.store.gets+r.store.puts != 0 {
			t.Errorf("failAt=%d: an unencodable request must not touch the store", failAt)
		}
	}

	r := newCacheRig(t, nil)
	n := 0
	r.cache.marshal = func(v any) ([]byte, error) {
		n++
		if _, isDecision := v.(decision.Decision); isDecision {
			return nil, errors.New("cannot encode")
		}
		return json.Marshal(v)
	}
	if _, ok, err := r.cache.Decide(context.Background(), req); !ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if r.store.puts != 0 || n == 0 {
		t.Errorf("a decision that cannot be encoded is not stored (puts=%d, marshal calls=%d)", r.store.puts, n)
	}
}

// ---- reports ----

func TestCachingProvider_missReportsTheInnerEnginesAttempts(t *testing.T) {
	rep := decision.Report{
		Strategy: "hedged", Engine: ProviderJev, HedgeFired: true,
		Attempts: []decision.Attempt{
			{Provider: ProviderJev, Outcome: decision.AttemptDecided, Role: "primary", Usage: &decision.Usage{InputTokens: 120, OutputTokens: 4}},
		},
	}
	r := newCacheRig(t, func(e *stubEngine, cfg *DecisionCacheConfig) { cfg.Inner = tracedEngine{stubEngine: e, rep: rep} })
	_, ok, got, err := r.cache.DecideTraced(context.Background(), cacheRequest("measure"))
	if err != nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if got.Strategy != "hedged" || !got.HedgeFired || len(got.Attempts) != 1 || got.Attempts[0].Usage == nil {
		t.Errorf("report = %+v, want the inner engine's untouched", got)
	}
	// The entry records the leaf engine that answered.
	if e := r.store.entries[r.store.onlyKey(t)]; e.Engine != ProviderJev {
		t.Errorf("entry engine = %q", e.Engine)
	}
}

func TestCachingProvider_entryEngineFallsBackToTheConfiguredOne(t *testing.T) {
	// A report with no engine (an inner that does not say) still yields an entry
	// naming the configured engine.
	r := newCacheRig(t, func(e *stubEngine, cfg *DecisionCacheConfig) {
		cfg.Inner = tracedEngine{stubEngine: e, rep: decision.Report{}}
		cfg.Engine = "configured"
	})
	_, _, _ = r.cache.Decide(context.Background(), cacheRequest("measure"))
	if e := r.store.entries[r.store.onlyKey(t)]; e.Engine != "configured" {
		t.Errorf("entry engine = %q", e.Engine)
	}
}

func TestCachingProvider_hitLatencyUsesTheInjectedClock(t *testing.T) {
	r := newCacheRig(t, nil)
	_, _, _ = r.cache.Decide(context.Background(), cacheRequest("measure"))
	step := 7 * time.Millisecond
	ticks := 0
	r.cache.now = func() time.Time { ticks++; return cacheT0.Add(time.Duration(ticks) * step) }
	_, ok, rep, _ := r.cache.DecideTraced(context.Background(), cacheRequest("measure"))
	if !ok || len(rep.Attempts) != 1 || rep.Attempts[0].Latency != step {
		t.Fatalf("ok=%v attempts=%+v, want latency %v", ok, rep.Attempts, step)
	}
}
