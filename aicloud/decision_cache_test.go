// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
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

// validCacheConfig is a minimal valid configuration around inner.
func validCacheConfig(inner decision.Provider) DecisionCacheConfig {
	return DecisionCacheConfig{Inner: inner, Store: newMemCacheStore(), Model: "jev-1.13.0", Products: []string{"datatug-demo"}}
}

func newCacheRig(t *testing.T, mutate func(*stubEngine, *DecisionCacheConfig)) *cacheRig {
	t.Helper()
	r := &cacheRig{engine: &stubEngine{name: ProviderJev, d: jevDecision(), ok: true}, store: newMemCacheStore(), clock: &fakeClock{t: cacheT0}}
	cfg := DecisionCacheConfig{Store: r.store, Engine: ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}, Now: r.clock.now}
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
	c.async = func(f func()) { f() } // record hits inline: tests assert on the store right after the call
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
		{"no inner", DecisionCacheConfig{Store: newMemCacheStore(), Model: "m", Products: []string{"p"}}},
		{"no store", DecisionCacheConfig{Inner: inner, Model: "m", Products: []string{"p"}}},
		{"no model: it is part of the key", DecisionCacheConfig{Inner: inner, Store: newMemCacheStore(), Products: []string{"p"}}},
		{"no products: caching is opt-in per product", DecisionCacheConfig{Inner: inner, Store: newMemCacheStore(), Model: "m"}},
		{"invalid policy", DecisionCacheConfig{Inner: inner, Store: newMemCacheStore(), Model: "m", Products: []string{"p"}, Policy: bad}},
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
	c, err := NewCachingProvider(validCacheConfig(inner))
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
	if len(c.products) != 1 || !c.products["datatug-demo"] {
		t.Errorf("products = %v", c.products)
	}
	if c.maxAge != DefaultDecisionCacheMaxAge || DefaultDecisionCacheMaxAge != 90*24*time.Hour {
		t.Errorf("maxAge = %v", c.maxAge)
	}
	if c.gain != DefaultDecisionCacheTTL/2 {
		t.Errorf("refresh gain defaults to half the TTL, got %v", c.gain)
	}
	if !c.ReservesSpend() {
		t.Error("the cache reserves spend before it asks the engine")
	}
	if _, ok := c.traced.(*compose.Engine); !ok {
		t.Errorf("a plain provider is wrapped in compose.Single, got %T", c.traced)
	}
}

func TestNewCachingProvider_tracedInnerIsUsedAsIs(t *testing.T) {
	inner := tracedEngine{stubEngine: &stubEngine{name: "jev"}}
	c, err := NewCachingProvider(validCacheConfig(inner))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.traced.(tracedEngine); !ok {
		t.Errorf("a traced provider is not wrapped again, got %T", c.traced)
	}
}

func TestCachingProvider_DecisionTimeoutIsForwarded(t *testing.T) {
	plain := &stubEngine{name: "jev"}
	c, _ := NewCachingProvider(validCacheConfig(plain))
	if got := c.DecisionTimeout(); got != 0 {
		t.Errorf("a wrapped provider with no timeout leaves the chain default, got %v", got)
	}
	withTimeout := timeoutEngine{&stubEngine{name: "jev", timeout: 2700 * time.Millisecond}}
	c, _ = NewCachingProvider(validCacheConfig(withTimeout))
	if got := c.DecisionTimeout(); got != 2700*time.Millisecond {
		t.Errorf("DecisionTimeout = %v, want the wrapped provider's 2.7s", got)
	}
	hedged := compose.Hedged(withTimeout, &stubEngine{name: "llm-decider"}, 600*time.Millisecond)
	c, _ = NewCachingProvider(validCacheConfig(hedged))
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
	// A hit an hour later extends the entry by an hour only: not worth a write.
	e := r.store.entries[r.store.onlyKey(t)]
	if r.store.touches != 0 || e.HitCount != 0 || !e.ExpiresAt.Equal(cacheT0.Add(DefaultDecisionCacheTTL)) {
		t.Errorf("a hit that extends the entry by less than the refresh gain is not recorded: touches=%d %+v", r.store.touches, e)
	}

	// A hit 20 days later would extend it by 20 days: recorded, and the TTL slides.
	clock.t = cacheT0.Add(20 * 24 * time.Hour)
	if _, ok, _ := chain.Decide(context.Background(), req); !ok {
		t.Fatal("second hit")
	}
	e = r.store.entries[r.store.onlyKey(t)]
	if e.HitCount != 1 || !e.LastHitAt.Equal(clock.t) || !e.ExpiresAt.Equal(clock.t.Add(DefaultDecisionCacheTTL)) || !e.CreatedAt.Equal(cacheT0) {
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
	c2, err := NewCachingProvider(DecisionCacheConfig{Inner: r.engine, Store: r.store, Policy: strict, Engine: ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}, Now: r.clock.now})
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
	for _, p := range []string{"datatug", "ab", "a"} {
		r.cache.products[p] = true // so these products reach the key
	}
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

// ---- review r1: max age, single-flight, spend reservation, stored scores ----

// An entry is not kept alive indefinitely by hits: it dies MaxAge after it was
// stored, however often it is hit.
func TestCachingProvider_maxAgeCapsTheSlidingTTL(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	chain := chainOver(r.cache)
	chain.Decide(context.Background(), req)
	created := r.clock.t
	for i := 0; i < 200 && r.engine.calls == 1; i++ { // one hit every 29 days
		r.clock.t = r.clock.t.Add(29 * 24 * time.Hour)
		if _, ok, _ := chain.Decide(context.Background(), req); !ok {
			t.Fatalf("lost at iteration %d", i)
		}
	}
	if r.engine.calls != 2 {
		t.Fatalf("the engine must be asked again once the entry is past its maximum age, calls=%d", r.engine.calls)
	}
	if age := r.clock.t.Sub(created); age < DefaultDecisionCacheMaxAge || age > DefaultDecisionCacheMaxAge+29*24*time.Hour {
		t.Errorf("entry died after %v, want within one hit-interval of %v", age, DefaultDecisionCacheMaxAge)
	}
	// The refreshed expiry never passes the maximum age.
	e := r.store.entries[r.store.onlyKey(t)]
	if e.ExpiresAt.After(e.CreatedAt.Add(DefaultDecisionCacheMaxAge)) {
		t.Errorf("expiry %v passes created+maxAge %v", e.ExpiresAt, e.CreatedAt.Add(DefaultDecisionCacheMaxAge))
	}
}

func TestCachingProvider_expiryNeverPassesMaxAge(t *testing.T) {
	r := newCacheRig(t, nil)
	created := cacheT0
	if got := r.cache.expiry(created, created); !got.Equal(created.Add(DefaultDecisionCacheTTL)) {
		t.Errorf("fresh entry: %v", got)
	}
	late := created.Add(80 * 24 * time.Hour)
	if got := r.cache.expiry(created, late); !got.Equal(created.Add(DefaultDecisionCacheMaxAge)) {
		t.Errorf("an entry hit late in life is capped at created+maxAge, got %v", got)
	}
	if got := minTime(late, created); !got.Equal(created) {
		t.Errorf("minTime = %v", got)
	}
}

func TestCachingProvider_aHitNearMaxAgeIsNotRewritten(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	_, _, _ = r.cache.Decide(context.Background(), req)
	// Day 80: the next expiry is capped at day 90, a gain of 10 days (< 15).
	r.clock.t = cacheT0.Add(80 * 24 * time.Hour)
	key := r.store.onlyKey(t)
	e := r.store.entries[key]
	e.ExpiresAt = cacheT0.Add(89 * 24 * time.Hour) // as if refreshed on day 59
	r.store.entries[key] = e
	if _, ok, _ := r.cache.Decide(context.Background(), req); !ok {
		t.Fatal("hit")
	}
	if r.store.touches != 0 {
		t.Errorf("a refresh that gains almost nothing must not be written (touches=%d)", r.store.touches)
	}
}

// The hit does not wait for the write that records it: the default runner is a
// goroutine.
func TestCachingProvider_hitIsRecordedInTheBackground(t *testing.T) {
	r := newCacheRig(t, nil)
	released := make(chan struct{})
	touched := make(chan struct{})
	cfg := validCacheConfig(r.engine)
	cfg.Store = slowTouchStore{memCacheStore: r.store, release: released, touched: touched}
	cfg.Engine, cfg.Now = ProviderJev, r.clock.now
	c, err := NewCachingProvider(cfg) // the production async runner: a goroutine
	if err != nil {
		t.Fatal(err)
	}
	r.cache = c
	req := cacheRequest("measure")
	_, _, _ = r.cache.Decide(context.Background(), req)
	r.clock.t = cacheT0.Add(20 * 24 * time.Hour)
	done := make(chan struct{})
	go func() {
		_, ok, _ := r.cache.Decide(context.Background(), req)
		if !ok {
			t.Error("hit")
		}
		close(done)
	}()
	select {
	case <-done: // answered while the Touch is still blocked
	case <-time.After(5 * time.Second):
		t.Fatal("the hit waited for the write that records it")
	}
	close(released)
	select {
	case <-touched:
	case <-time.After(5 * time.Second):
		t.Fatal("the hit was never recorded")
	}
}

// slowTouchStore blocks Touch until released.
type slowTouchStore struct {
	*memCacheStore
	release <-chan struct{}
	touched chan struct{}
}

func (s slowTouchStore) Touch(ctx context.Context, key string, now, exp time.Time) error {
	<-s.release
	err := s.memCacheStore.Touch(ctx, key, now, exp)
	close(s.touched)
	return err
}

func TestCachingProvider_failedHitRecordIsOnlyLogged(t *testing.T) {
	r := newCacheRig(t, nil)
	req := cacheRequest("measure")
	_, _, _ = r.cache.Decide(context.Background(), req)
	r.clock.t = cacheT0.Add(20 * 24 * time.Hour)
	r.store.touchErr = errors.New("write failed")
	if _, ok, _ := r.cache.Decide(context.Background(), req); !ok || r.store.touches != 1 {
		t.Fatalf("ok=%v touches=%d", ok, r.store.touches)
	}
}

// spendProbe is a SpendReserver that counts and can refuse.
type spendProbe struct {
	n      atomic.Int32
	refuse error
}

func (s *spendProbe) Reserve(context.Context) error { s.n.Add(1); return s.refuse }

func TestCachingProvider_reservesSpendOnlyWhenItAsksTheEngine(t *testing.T) {
	r := newCacheRig(t, nil)
	probe := &spendProbe{}
	ctx := WithSpendReserver(context.Background(), probe)
	req := cacheRequest("measure")

	if _, ok, _, err := r.cache.DecideTraced(ctx, req); !ok || err != nil {
		t.Fatalf("miss: ok=%v err=%v", ok, err)
	}
	if probe.n.Load() != 1 || r.engine.calls != 1 {
		t.Fatalf("a miss reserves once before the engine: reserve=%d engine=%d", probe.n.Load(), r.engine.calls)
	}
	// A hit costs nothing: no reservation, even when the reserver would refuse.
	probe.refuse = ErrSpendRefused
	if _, ok, _, err := r.cache.DecideTraced(ctx, req); !ok || err != nil {
		t.Fatalf("hit: ok=%v err=%v", ok, err)
	}
	if probe.n.Load() != 1 {
		t.Errorf("a hit must not reserve, reserve=%d", probe.n.Load())
	}
}

func TestCachingProvider_aRefusedReservationNeverReachesTheEngine(t *testing.T) {
	r := newCacheRig(t, nil)
	ctx := WithSpendReserver(context.Background(), &spendProbe{refuse: ErrSpendRefused})
	_, ok, _, err := r.cache.DecideTraced(ctx, cacheRequest("measure"))
	if ok || !errors.Is(err, ErrSpendRefused) || !errors.Is(err, decision.ErrBudget) {
		t.Fatalf("ok=%v err=%v, want a refusal that stops a decision.Chain", ok, err)
	}
	if r.engine.calls != 0 || r.store.puts != 0 {
		t.Errorf("a refused request must not run or store anything: engine=%d puts=%d", r.engine.calls, r.store.puts)
	}
	// The chain stops at it rather than hand the call to a paid provider behind.
	paid := &stubEngine{name: "llm-decider", d: jevDecision(), ok: true}
	pol := decision.NarrowingPolicy()
	_, ok, tr := decision.Chain{Providers: []decision.Provider{r.cache, paid}, Policy: &pol}.Decide(ctx, cacheRequest("measure"))
	if ok || tr.StoppedBy != decision.AttemptBudget || paid.calls != 0 {
		t.Errorf("ok=%v stoppedBy=%q paidCalls=%d", ok, tr.StoppedBy, paid.calls)
	}
}

func TestCachingProvider_uncacheablePathsReserveToo(t *testing.T) {
	r := newCacheRig(t, nil)
	probe := &spendProbe{}
	ctx := WithSpendReserver(context.Background(), probe)
	q := cacheRequest("measure")
	q.Product = "sneat" // not a cached product: straight to the engine, still reserved
	if _, ok, _, _ := r.cache.DecideTraced(ctx, q); !ok || probe.n.Load() != 1 || r.engine.calls != 1 {
		t.Fatalf("ok=%v reserve=%d engine=%d", ok, probe.n.Load(), r.engine.calls)
	}
}

// Concurrent identical misses ask the engine once.
func TestCachingProvider_singleFlight(t *testing.T) {
	r := newCacheRig(t, nil)
	gate := make(chan struct{})
	eng := &gatedEngine{gate: gate}
	c, err := NewCachingProvider(DecisionCacheConfig{Inner: eng, Store: r.store, Engine: ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}, Now: r.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	c.async = func(f func()) { f() }
	probe := &spendProbe{}
	ctx := WithSpendReserver(context.Background(), probe)
	const n = 100
	var wg sync.WaitGroup
	var served atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if d, ok, _, err := c.DecideTraced(ctx, cacheRequest("the canonical demo question")); ok && err == nil && d.Intent.Value == "Invoice.Total" {
				served.Add(1)
			}
		}()
	}
	for eng.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	close(gate)
	wg.Wait()
	if eng.calls.Load() != 1 || probe.n.Load() != 1 {
		t.Errorf("engine calls=%d reservations=%d, want 1 and 1 for %d identical cold requests", eng.calls.Load(), probe.n.Load(), n)
	}
	if served.Load() != n {
		t.Errorf("served %d of %d", served.Load(), n)
	}
}

type gatedEngine struct {
	calls  atomic.Int32
	gate   chan struct{}
	custom bool // answer with d and ok instead of a clear calibrated decision
	d      decision.Decision
	ok     bool
}

func (g *gatedEngine) Name() string { return ProviderJev }
func (g *gatedEngine) Decide(context.Context, decision.Request) (decision.Decision, bool, error) {
	g.calls.Add(1)
	<-g.gate
	if g.custom {
		return g.d, g.ok, nil
	}
	return jevDecision(), true, nil
}

func TestCachingProvider_aWaiterIsServedTheLeadersAnswerOrAsksItself(t *testing.T) {
	req := cacheRequest("measure")

	t.Run("leader's answer is shared", func(t *testing.T) {
		r := newCacheRig(t, nil)
		key, _ := r.cache.key(req)
		f, leader := r.cache.join(key)
		if !leader {
			t.Fatal("first join leads")
		}
		if _, second := r.cache.join(key); second {
			t.Fatal("a second join waits")
		}
		f.d, f.ok = jevDecision(), true
		r.cache.leave(key, f)
		// Simulate the waiter: the flight is already finished with an answer.
		f2 := &flight{done: make(chan struct{}), d: jevDecision(), ok: true, shared: true}
		close(f2.done)
		r.cache.mu.Lock()
		r.cache.flights[key] = f2
		r.cache.mu.Unlock()
		d, ok, rep, err := r.cache.DecideTraced(context.Background(), req)
		if err != nil || !ok || d.Intent.Value != "Invoice.Total" || r.engine.calls != 0 || rep.Engine != DecisionCacheName {
			t.Fatalf("ok=%v err=%v engine=%d rep=%+v", ok, err, r.engine.calls, rep)
		}
	})

	t.Run("leader failed: the waiter asks the engine itself", func(t *testing.T) {
		r := newCacheRig(t, nil)
		key, _ := r.cache.key(req)
		f2 := &flight{done: make(chan struct{})} // shared == false: the leader ended in an error
		close(f2.done)
		r.cache.mu.Lock()
		r.cache.flights[key] = f2
		r.cache.mu.Unlock()
		if _, ok, _, err := r.cache.DecideTraced(context.Background(), req); err != nil || !ok || r.engine.calls != 1 {
			t.Fatalf("ok=%v err=%v engine=%d", ok, err, r.engine.calls)
		}
	})

	t.Run("a waiter that gives up returns its context error", func(t *testing.T) {
		r := newCacheRig(t, nil)
		key, _ := r.cache.key(req)
		r.cache.join(key) // a leader that never finishes
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, ok, _, err := r.cache.DecideTraced(ctx, req)
		if ok || !errors.Is(err, context.Canceled) || r.engine.calls != 0 {
			t.Fatalf("ok=%v err=%v engine=%d", ok, err, r.engine.calls)
		}
	})
}

func TestCachingProvider_storedScoresMustNameTheRequestsOptions(t *testing.T) {
	good := func(scores string) string {
		return `{"module":{"value":"choose:measure","confidence":0.95},"intent":{"value":"Invoice.Total","confidence":0.95},"interaction":"question","scores":` + scores + `,"calibrated":true,"model":"jev-1.13.0"}`
	}
	tests := []struct {
		name   string
		doc    string
		served bool
	}{
		{"options of the taxonomy", good(`{"Invoice.Total":0.9,"Invoice.Tax":0.1}`), true},
		{"with the engine's other", good(`{"Invoice.Total":0.9,"other":0.1}`), true},
		{"module/intent keys", good(`{"Invoice.Total":0.9,"choose:measure/Invoice.Tax":0.1}`), true},
		{"an unknown key", good(`{"Invoice.Total":0.9,"<script>alert(1)</script>":0.1}`), false},
		{"an option from another taxonomy", good(`{"Invoice.Total":0.9,"Customer.Email":0.1}`), false},
		{"a forged option not in the taxonomy", `{"module":{"value":"choose:measure","confidence":1},"intent":{"value":"DROP TABLE","confidence":1},"interaction":"question","scores":{"DROP TABLE":1},"calibrated":true}`, false},
		{"a confidence out of range", `{"module":{"value":"choose:measure","confidence":7},"intent":{"value":"Invoice.Tax","confidence":7},"interaction":"question","scores":{"Invoice.Tax":7},"calibrated":true}`, false},
		{"json null", `null`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newCacheRig(t, nil)
			req := cacheRequest("measure")
			chain := chainOver(r.cache)
			chain.Decide(context.Background(), req)
			key := r.store.onlyKey(t)
			e := r.store.entries[key]
			e.Decision = tt.doc
			r.store.entries[key] = e
			_, ok, tr := chain.Decide(context.Background(), req)
			fromCache := tr.Engine == DecisionCacheName
			if !ok {
				t.Fatal("the engine must answer when the entry is refused")
			}
			if fromCache != tt.served {
				t.Errorf("served from cache = %v, want %v (engine calls %d)", fromCache, tt.served, r.engine.calls)
			}
		})
	}
}

// An answer that is not worth storing (uncertain, or an abstention) is still shared
// with the requests already waiting on the same flight: it is not stored.
func TestCachingProvider_nonStorableAnswersAreSharedWithWaitersButNotStored(t *testing.T) {
	uncertain := jevDecision()
	uncertain.Scores = map[string]float64{"Invoice.Total": 0.55, "Invoice.Tax": 0.45}
	uncertain.Intent.Confidence = 0.55
	for _, tc := range []struct {
		name string
		d    decision.Decision
		ok   bool
	}{{"uncertain", uncertain, true}, {"abstained", decision.Decision{}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCacheRig(t, nil)
			gate := make(chan struct{})
			eng := &gatedEngine{gate: gate, custom: true, d: tc.d, ok: tc.ok}
			c, err := NewCachingProvider(DecisionCacheConfig{Inner: eng, Store: r.store, Engine: ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}, Now: r.clock.now})
			if err != nil {
				t.Fatal(err)
			}
			const n = 100
			var wg sync.WaitGroup
			var answered atomic.Int32
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					d, ok, rep, err := c.DecideTraced(context.Background(), cacheRequest("the canonical demo question"))
					if err == nil && ok == tc.ok && d.Module.Value == tc.d.Module.Value {
						answered.Add(1)
					}
					if tc.ok == false && ok == false && len(rep.Attempts) == 1 && rep.Attempts[0].Outcome != decision.AttemptAbstained && rep.Engine == DecisionCacheName {
						t.Errorf("a shared abstention reports as one: %+v", rep.Attempts)
					}
				}()
			}
			for eng.calls.Load() == 0 {
				time.Sleep(time.Millisecond)
			}
			time.Sleep(200 * time.Millisecond) // let the waiters join the flight
			close(gate)
			wg.Wait()
			// A caller that arrives after the leader left asks again (nothing was
			// stored), so the bound is the leader plus whoever missed the flight: far
			// fewer than n, where without sharing it would be n.
			if calls := eng.calls.Load(); calls > n/2 {
				t.Errorf("engine calls = %d for %d identical cold requests that ended without a storable answer", calls, n)
			}
			if answered.Load() != n {
				t.Errorf("answered %d of %d", answered.Load(), n)
			}
			if r.store.puts != 0 {
				t.Errorf("a non-storable answer must not be stored (puts=%d)", r.store.puts)
			}
		})
	}
}

func TestCachingProvider_sharedReportOfAnAbstention(t *testing.T) {
	r := newCacheRig(t, nil)
	rep := r.cache.sharedReport(cacheT0, false)
	if rep.Engine != DecisionCacheName || len(rep.Attempts) != 1 || rep.Attempts[0].Outcome != decision.AttemptAbstained {
		t.Errorf("report = %+v", rep)
	}
	if rep := r.cache.sharedReport(cacheT0, true); rep.Attempts[0].Outcome != decision.AttemptDecided {
		t.Errorf("report = %+v", rep)
	}
}

// One background write per key at a time: a burst of hits past TTL/2 on a hot entry
// does not start a write per hit.
func TestCachingProvider_oneInFlightHitRecordPerKey(t *testing.T) {
	r := newCacheRig(t, nil)
	var started atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	r.cache.async = func(f func()) {
		started.Add(1)
		wg.Add(1)
		go func() { defer wg.Done(); <-release; f() }()
	}
	req := cacheRequest("measure")
	_, _, _ = r.cache.Decide(context.Background(), req)
	r.clock.t = cacheT0.Add(20 * 24 * time.Hour)
	for i := 0; i < 50; i++ {
		if _, ok, _, err := r.cache.DecideTraced(context.Background(), req); !ok || err != nil {
			t.Fatalf("hit %d: ok=%v err=%v", i, ok, err)
		}
	}
	if started.Load() != 1 {
		t.Errorf("background writes started = %d, want 1 for one key", started.Load())
	}
	close(release)
	wg.Wait()
	if r.store.touches != 1 {
		t.Errorf("touches = %d", r.store.touches)
	}
	// Once it is done the key can be recorded again.
	if !r.cache.beginTouch("k") || r.cache.beginTouch("k") {
		t.Error("beginTouch claims a key once")
	}
	r.cache.endTouch("k")
	if !r.cache.beginTouch("k") {
		t.Error("a finished write releases the key")
	}
}
