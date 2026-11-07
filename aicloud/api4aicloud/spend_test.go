// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/telemetry"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/aichat/ai/decision/compose"
	"github.com/strongo/aichat/ai/decision/typesafe"
)

// ---- fakes ----

// reservingStore is a fakeUsageStore that also reserves atomically (under the
// fake's mutex), and records the highest usage the global document ever reached.
// The production implementation is facade4aicloud.Store, whose check-and-add runs
// in one backend transaction; its logic is tested there against a transactional
// seam.
type reservingStore struct {
	*fakeUsageStore
	reserveErr, settleErr error
	reserves, settles     int
	refusedReserves       int
	peakGlobal            int64
	// the smallest and largest reservation made
	minReserved, maxReserved int64
}

func newReservingStore() *reservingStore { return &reservingStore{fakeUsageStore: newFakeUsageStore()} }

func (s *reservingStore) notePeak(userID, product string) {
	if userID == aicloud.GlobalAllowanceUserID {
		s.peakGlobal = max(s.peakGlobal, s.used[s.key(userID, product)])
	}
}

func (s *reservingStore) Reserve(_ context.Context, userID, product string, tokens, limit int64, _ time.Time) (ai.Allowance, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reserveErr != nil {
		return ai.Allowance{}, false, s.reserveErr
	}
	k := s.key(userID, product)
	if limit > 0 && s.used[k]+tokens > limit {
		s.refusedReserves++
		return ai.Allowance{Unit: "tokens", Used: s.used[k], Limit: limit}, false, nil
	}
	s.used[k] += tokens
	s.reserves++
	if s.reserves == 1 || tokens < s.minReserved {
		s.minReserved = tokens
	}
	s.maxReserved = max(s.maxReserved, tokens)
	s.notePeak(userID, product)
	return ai.Allowance{Unit: "tokens", Used: s.used[k], Limit: limit}, true, nil
}

func (s *reservingStore) Settle(_ context.Context, userID, product string, delta int64, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settleErr != nil {
		return s.settleErr
	}
	k := s.key(userID, product)
	s.used[k] = max(s.used[k]+delta, 0)
	s.settles++
	s.notePeak(userID, product)
	return nil
}

func (s *reservingStore) globalUsed(product string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used[s.key(aicloud.GlobalAllowanceUserID, product)]
}

// discardTelemetry is a telemetry sink safe for concurrent handlers.
type discardTelemetry struct{}

func (discardTelemetry) Publish(context.Context, telemetry.Event) error { return nil }

// idResolver reads the principal's ID from the demo header; admit may be nil.
func idResolver(product string, admit func(context.Context, string, string) error) PrincipalResolver {
	return PrincipalResolverFunc(func(r *http.Request) (Principal, bool, error) {
		v := r.Header.Get(demoHeader)
		if v == "" {
			return Principal{}, false, nil
		}
		return Principal{ID: v, Product: product, Admit: admit}, true, nil
	})
}

// spendConfig is a demo configuration: one non-account chain, a global ceiling.
func spendConfig(usage aicloud.UsageStore, chain decision.Chain, globalCap int64) Config {
	cfg := Config{
		Telemetry:           discardTelemetry{},
		Usage:               usage,
		Limits:              aicloud.Limits{DefaultDailyTokens: testDailyTokens, PerProductDailyTokens: map[string]int64{"datatug-demo": 1_000_000}, PerProductGlobalDailyTokens: map[string]int64{"datatug-demo": globalCap}},
		Products:            []string{"sneat", "datatug", "datatug-demo"},
		Now:                 func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
		DecisionPrincipal:   idResolver("datatug-demo", nil),
		NonAccountDecisions: map[string]decision.Chain{"datatug-demo": chain},
	}
	if len(chain.Providers) == 0 {
		cfg.NonAccountDecisions = nil // a test that only needs the account side
	}
	return cfg
}

func narrowChain(ps ...decision.Provider) decision.Chain {
	pol := decision.NarrowingPolicy()
	return decision.Chain{Providers: ps, Policy: &pol}
}

func jevWithUsage(calls *atomic.Int32, in, out int) usageDecider {
	return usageDecider{name: aicloud.ProviderJev, d: clearAnswer(), ok: true, usage: &decision.Usage{InputTokens: in, OutputTokens: out}, calls: calls}
}

func post(h *Handler, id, text string) *httptest.ResponseRecorder {
	return serve(h.Decision, decisionHTTPRequest(id, "datatug-demo", text))
}

// deterministicDecider declares itself exact logic (like rules.Provider): it
// costs nothing, so a call it answers is not charged an estimate.
type deterministicDecider struct{ fakeDecider }

func (deterministicDecider) IsDeterministic() bool { return true }

// ---- B1: a silent engine is charged an estimate; the real Jev client ----

// aichatReportsDecidedUsage says whether the pinned strongo/aichat reports the
// usage of a DECIDED Jev call on its trace: v0.7.0 does not (only an abstained
// attempt carries it), v0.8.0 reports it on every attempt. With false the test
// below asserts the estimate a silent engine is charged instead of exact usage.
const aichatReportsDecidedUsage = true

// realTypesafeAPI answers like TypeSafe's API: 420 tokens per call.
type realTypesafeAPI struct{ calls atomic.Int32 }

func (f *realTypesafeAPI) Do(r *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if r.Body != nil {
		_, _ = io.ReadAll(r.Body)
	}
	body := `{"model":"jev-1.13.0","answers":{"intent":{"type":"choice","choice":"Invoice.Total","probabilities":{"Invoice.Total":0.93,"Invoice.Tax":0.07},"confidence":0.93}},"usage":{"input_tokens":400,"output_tokens":20}}`
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestDecision_realTypesafeClientIsMeteredAndCapped(t *testing.T) {
	const globalCap = 3_000
	perCall := int64(aicloud.DefaultDecisionCallEstimateTokens) // what a silent engine is charged today
	if aichatReportsDecidedUsage {
		perCall = 420
	}
	withFirebase(t, "")
	for _, shape := range []string{"typesafe client", "compose.Single(typesafe client)", "decision-cache(compose.Single(typesafe client))"} {
		t.Run(shape, func(t *testing.T) {
			ctx, _ := sneatcoretesting.SetupMemoryDB(t)
			api := &realTypesafeAPI{}
			jev, err := typesafe.New(typesafe.Config{APIKey: "test-key-not-real", Model: "jev-1.13.0", Name: aicloud.ProviderJev, HTTPClient: api})
			if err != nil {
				t.Fatal(err)
			}
			var p decision.Provider = jev
			switch shape {
			case "compose.Single(typesafe client)":
				p = compose.Single(jev, compose.WithName(aicloud.ProviderJev))
			case "decision-cache(compose.Single(typesafe client))":
				cp, err := aicloud.NewCachingProvider(aicloud.DecisionCacheConfig{Inner: compose.Single(jev, compose.WithName(aicloud.ProviderJev)), Store: facade4aicloud.NewDecisionCacheStore(), Engine: aicloud.ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}})
				if err != nil {
					t.Fatal(err)
				}
				p = cp
			}
			usage := newReservingStore()
			h := NewHandler(spendConfig(usage, narrowChain(p), globalCap))
			served := 0
			for i := 0; i < 10; i++ {
				rr := serve(h.Decision, decisionHTTPRequest(fmt.Sprintf("demo-session-%d", i), "datatug-demo", fmt.Sprintf("distinct question number %d", i)).WithContext(ctx))
				if rr.Code == http.StatusOK {
					served++
				}
			}
			global := usage.globalUsed("datatug-demo")
			t.Logf("%s: upstream calls=%d served=%d global metered=%d (cap %d, charged %d per call)", shape, api.calls.Load(), served, global, globalCap, perCall)
			if global == 0 {
				t.Fatal("the real engine's calls are unmetered: the cap can never trip")
			}
			if global > globalCap {
				t.Errorf("global metered %d passes the cap %d", global, globalCap)
			}
			if want := int64(served) * perCall; global != want {
				t.Errorf("global metered = %d, want %d (%d calls x %d tokens)", global, want, served, perCall)
			}
			// A call is admitted while used+estimate fits under the cap.
			if want := (globalCap-int64(aicloud.DefaultDecisionCallEstimateTokens))/perCall + 1; int64(api.calls.Load()) != want {
				t.Errorf("upstream calls = %d, want %d: the cap must stop spending", api.calls.Load(), want)
			}
		})
	}
}

// A silent engine can also not bypass a caller's own allowance.
func TestDecision_silentEngineCountsAgainstTheCallersAllowance(t *testing.T) {
	withFirebase(t, "")
	calls := new(atomic.Int32)
	silent := usageDecider{name: aicloud.ProviderJev, d: clearAnswer(), ok: true, calls: calls} // reports no usage
	usage := newReservingStore()
	cfg := spendConfig(usage, narrowChain(silent), 0)
	cfg.Limits.PerProductDailyTokens = map[string]int64{"datatug-demo": 2_500}
	h := NewHandler(cfg)
	var codes []int
	for i := 0; i < 5; i++ {
		codes = append(codes, post(h, "demo-session-a", fmt.Sprintf("q %d", i)).Code)
	}
	// 1000 per call: 0, 1000, 2000 are under 2500; the 4th call finds 3000 used.
	if fmt.Sprint(codes) != fmt.Sprint([]int{200, 200, 200, 429, 429}) || calls.Load() != 3 {
		t.Errorf("codes=%v engine calls=%d, want 3 served then the allowance trips", codes, calls.Load())
	}
}

func TestDecision_estimateIsConfigurable(t *testing.T) {
	withFirebase(t, "")
	silent := usageDecider{name: aicloud.ProviderJev, d: clearAnswer(), ok: true, calls: new(atomic.Int32)}
	usage := newReservingStore()
	cfg := spendConfig(usage, narrowChain(silent), 100_000)
	cfg.Limits.PerProductDecisionCallEstimate = map[string]int64{"datatug-demo": 2500}
	h := NewHandler(cfg)
	if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusOK {
		t.Fatalf("status %d", rr.Code)
	}
	if got := usage.globalUsed("datatug-demo"); got != 2500 {
		t.Errorf("global = %d, want the configured 2500", got)
	}
}

// ---- S2: reservation before the call, settled after ----

func TestDecision_reservationIsSettledToTheRealUsage(t *testing.T) {
	withFirebase(t, "")
	t.Run("a call that costs less than the estimate is refunded", func(t *testing.T) {
		usage := newReservingStore()
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 400, 20)), 100_000))
		if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusOK {
			t.Fatal(rr.Body.String())
		}
		if got := usage.globalUsed("datatug-demo"); got != 420 {
			t.Errorf("global = %d, want 420 (1000 reserved, 580 refunded)", got)
		}
		if usage.reserves != 1 || usage.settles != 1 {
			t.Errorf("reserves=%d settles=%d", usage.reserves, usage.settles)
		}
	})
	t.Run("a call that costs more is topped up", func(t *testing.T) {
		usage := newReservingStore()
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 1400, 100)), 100_000))
		post(h, "demo-session-a", "q")
		if got := usage.globalUsed("datatug-demo"); got != 1500 {
			t.Errorf("global = %d, want 1500", got)
		}
	})
	t.Run("a call that costs exactly the estimate needs no settlement", func(t *testing.T) {
		usage := newReservingStore()
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 900, 100)), 100_000))
		post(h, "demo-session-a", "q")
		if usage.globalUsed("datatug-demo") != 1000 || usage.settles != 0 {
			t.Errorf("global=%d settles=%d", usage.globalUsed("datatug-demo"), usage.settles)
		}
	})
	t.Run("a reservation for a call that never ran an engine is refunded in full", func(t *testing.T) {
		usage := newReservingStore()
		rules := deterministicDecider{fakeDecider{name: "rules", ok: true, d: clearAnswer()}}
		h := NewHandler(spendConfig(usage, narrowChain(rules), 100_000))
		if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusOK {
			t.Fatal(rr.Body.String())
		}
		if got := usage.globalUsed("datatug-demo"); got != 0 {
			t.Errorf("global = %d, want 0: a free answer costs nothing", got)
		}
	})
}

func TestDecision_aFailedSettlementKeepsTheReservationAndTripsTheBreaker(t *testing.T) {
	withFirebase(t, "")
	usage := newReservingStore()
	usage.settleErr = errors.New("firestore down")
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	cfg := spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 400, 20)), 100_000)
	cfg.Now = func() time.Time { return now }
	cfg.MeterFailureThreshold = 1
	h := NewHandler(cfg)
	if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusOK {
		t.Fatalf("the call that hit the failure is answered: %d", rr.Code)
	}
	if got := usage.globalUsed("datatug-demo"); got != 1000 {
		t.Errorf("an unsettled reservation stays counted at the estimate, got %d", got)
	}
	if rr := post(h, "demo-session-b", "q"); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("breaker open: status %d", rr.Code)
	}
}

// The bound under concurrency, with the atomic reservation: the global counter
// never passes the cap while calls cost less than the estimate, and passes it by
// at most the in-flight top-ups when they cost more.
func TestDecision_globalCapUnderConcurrency(t *testing.T) {
	withFirebase(t, "")
	const (
		globalCap = 2_000
		estimate  = 1_000
		n         = 400
	)
	for _, tc := range []struct {
		name         string
		in, out      int
		maxOvershoot int64
	}{
		{"calls cost less than the estimate (420)", 400, 20, 0},
		{"calls cost more than the estimate (1500)", 1400, 100, (globalCap / estimate) * (1500 - estimate)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := new(atomic.Int32)
			eng := slowUsageDecider{jevWithUsage(calls, tc.in, tc.out)}
			usage := newReservingStore()
			h := NewHandler(spendConfig(usage, narrowChain(eng), globalCap))
			var wg sync.WaitGroup
			var ok200, r429 atomic.Int32
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					switch post(h, fmt.Sprintf("demo-session-c%d", i), fmt.Sprintf("q %d", i)).Code {
					case http.StatusOK:
						ok200.Add(1)
					case http.StatusTooManyRequests:
						r429.Add(1)
					}
				}(i)
			}
			wg.Wait()
			overshoot := usage.peakGlobal - globalCap
			t.Logf("%d concurrent: served=%d refused=%d engine calls=%d peak global=%d (cap %d, overshoot %d, allowed %d)",
				n, ok200.Load(), r429.Load(), calls.Load(), usage.peakGlobal, globalCap, max(overshoot, 0), tc.maxOvershoot)
			if overshoot > tc.maxOvershoot {
				t.Errorf("peak global %d passes the cap %d by %d, more than the %d the in-flight top-ups allow", usage.peakGlobal, globalCap, overshoot, tc.maxOvershoot)
			}
			if int(calls.Load()) != int(ok200.Load()) || ok200.Load()+r429.Load() != n {
				t.Errorf("served=%d engine calls=%d refused=%d", ok200.Load(), calls.Load(), r429.Load())
			}
		})
	}
}

type slowUsageDecider struct{ usageDecider }

func (u slowUsageDecider) DecideTraced(ctx context.Context, req decision.Request) (decision.Decision, bool, decision.Report, error) {
	time.Sleep(5 * time.Millisecond)
	return u.usageDecider.DecideTraced(ctx, req)
}

func (u slowUsageDecider) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	d, ok, _, err := u.DecideTraced(ctx, req)
	return d, ok, err
}

func TestDecision_reservationRefusalsAndFailures(t *testing.T) {
	withFirebase(t, "")
	t.Run("the ceiling is reached: 429 and no engine", func(t *testing.T) {
		calls := new(atomic.Int32)
		usage := newReservingStore()
		usage.used[usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")] = 1_500 // 1000 more does not fit under 2000
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(calls, 400, 20)), 2_000))
		rr := post(h, "demo-session-a", "q")
		if rr.Code != http.StatusTooManyRequests || errorCodeOf(t, rr) != ai.ErrCodeQuota || calls.Load() != 0 {
			t.Fatalf("status=%d calls=%d: %s", rr.Code, calls.Load(), rr.Body.String())
		}
		if usage.globalUsed("datatug-demo") != 1_500 {
			t.Error("a refused reservation changes nothing")
		}
	})
	t.Run("the reservation cannot be made: 503, fail closed", func(t *testing.T) {
		calls := new(atomic.Int32)
		usage := newReservingStore()
		usage.reserveErr = errors.New("firestore down")
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(calls, 400, 20)), 2_000))
		rr := post(h, "demo-session-a", "q")
		if rr.Code != http.StatusServiceUnavailable || calls.Load() != 0 {
			t.Fatalf("status=%d calls=%d", rr.Code, calls.Load())
		}
	})
	t.Run("a store that cannot reserve falls back to check-then-meter", func(t *testing.T) {
		calls := new(atomic.Int32)
		usage := newFakeUsageStore() // no Reserve/Settle
		h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(calls, 400, 20)), 800))
		codes := []int{post(h, "demo-session-a", "q1").Code, post(h, "demo-session-a", "q2").Code, post(h, "demo-session-a", "q3").Code}
		// 420 per call is added after each call: 0 -> 420 -> 840 >= 800, so the third is refused.
		if fmt.Sprint(codes) != "[200 200 429]" || calls.Load() != 2 {
			t.Errorf("codes=%v calls=%d", codes, calls.Load())
		}
		usage.allowanceErr = errors.New("firestore down")
		if rr := post(h, "demo-session-a", "q4"); rr.Code != http.StatusServiceUnavailable {
			t.Errorf("an unreadable counter refuses: %d", rr.Code)
		}
	})
}

// ---- minor 1: the cache serves hits when the ceiling is reached ----

func TestDecision_cacheHitsAreServedWhenTheCeilingIsReached(t *testing.T) {
	withFirebase(t, "")
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	jev := &fakeJev{d: jevAnswer(), usage: &decision.Usage{InputTokens: 400, OutputTokens: 20}}
	usage := newReservingStore()
	h := NewHandler(spendConfig(usage, cachedChain(t, jev), 2_000))
	do := func(id, text string) (int, decisionResponse) {
		rr := serve(h.Decision, decisionHTTPRequest(id, "datatug-demo", text).WithContext(ctx))
		var resp decisionResponse
		_ = json.Unmarshal(rr.Body.Bytes(), &resp)
		return rr.Code, resp
	}
	if c, r := do("demo-session-a", "which measure is the total"); c != 200 || !r.Decided {
		t.Fatalf("miss: %d", c)
	}
	// Exhaust the ceiling.
	usage.mu.Lock()
	usage.used[usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")] = 2_000
	usage.mu.Unlock()
	reservesBefore := usage.reserves

	c, r := do("demo-session-b", "Which measure is the TOTAL?")
	if c != http.StatusOK || !r.Decided || r.Model != aicloud.DecisionCacheName || r.Trace == nil || !r.Trace.CacheHit {
		t.Fatalf("a cached (free) question must be served at the ceiling: status=%d %+v", c, r)
	}
	if usage.reserves != reservesBefore || usage.globalUsed("datatug-demo") != 2_000 {
		t.Errorf("a hit reserves and costs nothing: reserves %d->%d global=%d", reservesBefore, usage.reserves, usage.globalUsed("datatug-demo"))
	}
	// A question that needs the engine is refused, and the engine is not called.
	callsBefore := jev.calls
	if c, _ := do("demo-session-c", "a brand new question"); c != http.StatusTooManyRequests {
		t.Fatalf("a miss at the ceiling: status %d, want 429", c)
	}
	if jev.calls != callsBefore {
		t.Error("the engine ran for a refused request")
	}
}

// ---- Admit: one per-interaction charge before the engine ----

func TestPrincipal_admitIsCalledOncePerCacheMiss(t *testing.T) {
	withFirebase(t, "")
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	var admitted, questions []string
	admit := func(_ context.Context, id, question string) error {
		admitted = append(admitted, id)
		questions = append(questions, question)
		return nil
	}
	jev := &fakeJev{d: jevAnswer(), usage: &decision.Usage{InputTokens: 400, OutputTokens: 20}}
	cfg := spendConfig(newReservingStore(), cachedChain(t, jev), 100_000)
	cfg.DecisionPrincipal = idResolver("datatug-demo", admit)
	h := NewHandler(cfg)
	body := func(id, text string) *http.Request {
		return decisionHTTPRequestWith("demo-session-a", decision.Request{Product: "datatug-demo", Text: text, Taxonomy: measureTaxonomy(), InteractionID: id}).WithContext(ctx)
	}
	if rr := serve(h.Decision, body("9b2c7d1e-0000-4000-8000-000000000001", "which measure is the total")); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	if len(admitted) != 1 || admitted[0] != "9b2c7d1e-0000-4000-8000-000000000001" {
		t.Fatalf("admitted = %v, want the client's interaction id once", admitted)
	}
	// A cache hit costs nothing and is not admitted.
	if rr := serve(h.Decision, body("9b2c7d1e-0000-4000-8000-000000000002", "which measure is the total")); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	if len(admitted) != 1 {
		t.Errorf("a cache hit must not be admitted: %v", admitted)
	}
}

func TestPrincipal_admitRefusals(t *testing.T) {
	withFirebase(t, "")
	tests := []struct {
		name   string
		admit  func(context.Context, string, string) error
		status int
		code   string
	}{
		{"limit reached", func(context.Context, string, string) error {
			return fmt.Errorf("session over its questions: %w", ErrPrincipalLimit)
		}, http.StatusTooManyRequests, ai.ErrCodeQuota},
		{"cannot be checked", func(context.Context, string, string) error { return errors.New("firestore down") }, http.StatusServiceUnavailable, ai.ErrCodeUpstream},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Reserved up front (a chain with no cache) and at the engine (a cache) alike.
			for _, shape := range []string{"up front", "at the engine"} {
				ctx, _ := sneatcoretesting.SetupMemoryDB(t)
				calls := new(atomic.Int32)
				jev := &fakeJev{d: jevAnswer(), usage: &decision.Usage{InputTokens: 400, OutputTokens: 20}}
				chain := narrowChain(jevWithUsage(calls, 400, 20))
				if shape == "at the engine" {
					chain = cachedChain(t, jev)
				}
				usage := newReservingStore()
				cfg := spendConfig(usage, chain, 100_000)
				cfg.DecisionPrincipal = idResolver("datatug-demo", tt.admit)
				h := NewHandler(cfg)
				rr := serve(h.Decision, decisionHTTPRequest("demo-session-a", "datatug-demo", "q").WithContext(ctx))
				if rr.Code != tt.status || errorCodeOf(t, rr) != tt.code {
					t.Fatalf("%s: status=%d: %s", shape, rr.Code, rr.Body.String())
				}
				if calls.Load() != 0 || jev.calls != 0 || usage.globalUsed("datatug-demo") != 0 {
					t.Errorf("%s: a refused admission must not reach the engine, and must release its reservation (global=%d)", shape, usage.globalUsed("datatug-demo"))
				}
			}
		})
	}
}

func TestPrincipal_admitUnsetIsANoOp(t *testing.T) {
	withFirebase(t, "")
	calls := new(atomic.Int32)
	h := NewHandler(spendConfig(newReservingStore(), narrowChain(jevWithUsage(calls, 400, 20)), 100_000))
	if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusOK || calls.Load() != 1 {
		t.Fatalf("status=%d calls=%d", rr.Code, calls.Load())
	}
}

// ---- S1: fail closed for non-account principals ----

func TestPrincipal_refusedWithoutAUsageStore(t *testing.T) {
	withFirebase(t, "")
	calls := new(atomic.Int32)
	cfg := spendConfig(nil, narrowChain(jevWithUsage(calls, 400, 20)), 100_000)
	cfg.Usage = nil
	h := NewHandler(cfg)
	rr := post(h, "demo-session-a", "q")
	if rr.Code != http.StatusServiceUnavailable || calls.Load() != 0 {
		t.Fatalf("status=%d calls=%d: with no meter a principal is not served", rr.Code, calls.Load())
	}
	// Accounts keep today's behaviour: no store, no metering, served.
	withFirebase(t, "u1")
	cfg = spendConfig(nil, narrowChain(), 0)
	cfg.Usage = nil
	cfg.Decisions = narrowChain(jevWithUsage(calls, 400, 20))
	h = NewHandler(cfg)
	if rr := serve(h.Decision, decisionHTTPRequest("", "datatug", "q")); rr.Code != http.StatusOK {
		t.Fatalf("account status = %d", rr.Code)
	}
}

func TestPrincipal_aMeterWriteFailureOpensTheBreakerForACooldown(t *testing.T) {
	withFirebase(t, "")
	for _, failure := range []string{"per-caller consume", "global settle", "global consume (no reservation)"} {
		t.Run(failure, func(t *testing.T) {
			calls := new(atomic.Int32)
			var usage aicloud.UsageStore
			chain := narrowChain(jevWithUsage(calls, 400, 20))
			switch failure {
			case "per-caller consume":
				u := newReservingStore()
				u.consumeErr = errors.New("firestore down")
				usage = u
			case "global settle":
				u := newReservingStore()
				u.settleErr = errors.New("firestore down")
				usage = u
			case "global consume (no reservation)":
				u := newFakeUsageStore() // cannot reserve: global is metered with Consume after
				usage = globalConsumeFails{u}
			}
			now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
			cfg := spendConfig(usage, chain, 100_000)
			cfg.Now = func() time.Time { return now }
			cfg.MeterFailureThreshold, cfg.MeterFailureCooldown = 1, time.Minute
			h := NewHandler(cfg)

			if rr := post(h, "demo-session-a", "q1"); rr.Code != http.StatusOK {
				t.Fatalf("the call that met the failure is answered: %d", rr.Code)
			}
			engineCalls := calls.Load()
			for i := 0; i < 50; i++ {
				if rr := post(h, "demo-session-a", fmt.Sprintf("later %d", i)); rr.Code != http.StatusServiceUnavailable {
					t.Fatalf("call %d during the cool-down: %d, want 503", i, rr.Code)
				}
			}
			if calls.Load() != engineCalls {
				t.Errorf("the engine ran %d more times while the meter was failing", calls.Load()-engineCalls)
			}
			// After the cool-down the breaker closes (and, the store still failing, opens again).
			now = now.Add(61 * time.Second)
			if rr := post(h, "demo-session-a", "after"); rr.Code != http.StatusOK {
				t.Fatalf("after the cool-down: %d", rr.Code)
			}
		})
	}
}

// globalConsumeFails fails only the write to the global document.
type globalConsumeFails struct{ *fakeUsageStore }

func (s globalConsumeFails) Consume(ctx context.Context, userID, product string, tokens, limit int64, now time.Time) (ai.Allowance, error) {
	if userID == aicloud.GlobalAllowanceUserID {
		return ai.Allowance{}, errors.New("firestore down")
	}
	return s.fakeUsageStore.Consume(ctx, userID, product, tokens, limit, now)
}

// Accounts keep today's behaviour: a failed meter write is logged, the answer served.
func TestDecision_anAccountIsStillServedWhenTheMeterWriteFails(t *testing.T) {
	withFirebase(t, "u1")
	usage := newReservingStore()
	usage.consumeErr = errors.New("firestore down")
	cfg := spendConfig(usage, narrowChain(), 0)
	cfg.Decisions = narrowChain(jevWithUsage(new(atomic.Int32), 400, 20))
	h := NewHandler(cfg)
	for i := 0; i < 5; i++ {
		if rr := serve(h.Decision, decisionHTTPRequest("", "datatug", fmt.Sprintf("q%d", i))); rr.Code != http.StatusOK {
			t.Fatalf("account call %d: %d", i, rr.Code)
		}
	}
}

func TestMeterBreaker(t *testing.T) {
	const threshold, window, cooldown = 3, time.Minute, 30 * time.Second
	t0 := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	var b meterBreaker
	if b.isOpen(t0) {
		t.Fatal("starts closed")
	}
	// Fewer failures than the threshold leave it closed.
	b.failure(t0, threshold, window, cooldown)
	b.failure(t0.Add(time.Second), threshold, window, cooldown)
	if b.isOpen(t0.Add(2 * time.Second)) {
		t.Fatal("two failures are not three")
	}
	// A success breaks the run: the next two failures do not open it either.
	b.success()
	b.failure(t0.Add(3*time.Second), threshold, window, cooldown)
	b.failure(t0.Add(4*time.Second), threshold, window, cooldown)
	if b.isOpen(t0.Add(5 * time.Second)) {
		t.Fatal("a success resets the count")
	}
	// The third consecutive failure opens it for the cool-down, exactly.
	b.failure(t0.Add(5*time.Second), threshold, window, cooldown)
	if !b.isOpen(t0.Add(5*time.Second)) || !b.isOpen(t0.Add(34*time.Second)) || b.isOpen(t0.Add(35*time.Second)) {
		t.Fatal("open for exactly the cool-down")
	}
	// After the cool-down the next call is a probe: a failure re-opens it at once
	// (the failures are still consecutive), a success closes it.
	probe := t0.Add(40 * time.Second)
	b.failure(probe, threshold, window, cooldown)
	if !b.isOpen(probe) {
		t.Fatal("a failed probe re-opens it")
	}
	b.success()
	if b.isOpen(probe) {
		t.Fatal("a success closes it at once")
	}
	// Failures further apart than the window are not consecutive.
	var c meterBreaker
	c.failure(t0, threshold, window, cooldown)
	c.failure(t0.Add(2*time.Minute), threshold, window, cooldown)
	c.failure(t0.Add(4*time.Minute), threshold, window, cooldown)
	if c.isOpen(t0.Add(4 * time.Minute)) {
		t.Fatal("failures spread over minutes do not open it")
	}
	// A later, shorter cool-down never shortens an open breaker.
	var d meterBreaker
	for i := 0; i < 3; i++ {
		d.failure(t0, threshold, window, time.Minute)
	}
	d.failure(t0, threshold, window, 10*time.Second)
	if !d.isOpen(t0.Add(30 * time.Second)) {
		t.Fatal("it must stay open for the longer cool-down")
	}
}

func TestNewHandler_meterFailureCooldownDefault(t *testing.T) {
	if h := NewHandler(Config{}); h.cfg.MeterFailureCooldown != 30*time.Second || h.cfg.MeterFailureThreshold != 3 || h.cfg.MeterFailureWindow != time.Minute {
		t.Errorf("defaults = %d / %v / %v", h.cfg.MeterFailureThreshold, h.cfg.MeterFailureWindow, h.cfg.MeterFailureCooldown)
	}
	if h := NewHandler(Config{MeterFailureCooldown: time.Minute}); h.cfg.MeterFailureCooldown != time.Minute {
		t.Errorf("cool-down = %v", h.cfg.MeterFailureCooldown)
	}
}

// ---- minor 8 / 9: ids that cannot collide with the global document ----

func TestPrincipal_validate(t *testing.T) {
	good := []Principal{
		{ID: "demo-session-abc123", Product: "datatug-demo"},
		{ID: "demo_session_1", Product: "datatug-demo"},
		{ID: strings.Repeat("a", 128), Product: "p"},
		{ID: "all", Product: "p"},
		{ID: "_all2", Product: "p"},
	}
	for _, p := range good {
		if err := p.validate(); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
	bad := map[string]Principal{
		"empty id":                   {Product: "p"},
		"reserved":                   {ID: "_all", Product: "p"},
		"reserved, upper case":       {ID: "_ALL", Product: "p"},
		"reserved, mixed case":       {ID: "_aLl", Product: "p"},
		"reserved with a space":      {ID: " _all", Product: "p"},
		"reserved with a trailing":   {ID: "_all ", Product: "p"},
		"a space":                    {ID: "a b", Product: "p"},
		"a colon":                    {ID: "demo-session:1", Product: "p"},
		"a slash":                    {ID: "a/b", Product: "p"},
		"a path":                     {ID: "../_all", Product: "p"},
		"unicode":                    {ID: "démo", Product: "p"},
		"too long":                   {ID: strings.Repeat("a", 129), Product: "p"},
		"empty product":              {ID: "a"},
		"product with an underscore": {ID: "a", Product: "datatug_demo"},
		"product with a space":       {ID: "a", Product: "datatug demo "},
		"product with a slash":       {ID: "a", Product: "a/b"},
		"product too long":           {ID: "a", Product: strings.Repeat("p", 129)},
	}
	for name, p := range bad {
		if err := p.validate(); err == nil {
			t.Errorf("%s: %+v must be refused", name, p)
		}
	}
}

// An allowance document is named product_user_day. A global ceiling is refused
// (fail closed) on a product whose name has a '_', because "datatug_demo"'s global
// document "datatug_demo__all_<day>" is also the name of user "demo__all"'s
// document for product "datatug"; and a principal's product cannot have a '_'
// (see TestPrincipal_validate), so a principal's document cannot be another
// product's. Account document names are unchanged.
func TestDecision_globalCeilingIsRefusedOnAProductWithAnUnderscore(t *testing.T) {
	withFirebase(t, "u1")
	calls := new(atomic.Int32)
	cfg := spendConfig(newReservingStore(), narrowChain(), 0)
	cfg.DecisionPrincipal, cfg.NonAccountDecisions = nil, nil
	cfg.Products = append(cfg.Products, "datatug_demo")
	cfg.Limits.PerProductGlobalDailyTokens = map[string]int64{"datatug_demo": 1000}
	cfg.Decisions = narrowChain(jevWithUsage(calls, 1, 1))
	h := NewHandler(cfg)
	rr := serve(h.Decision, decisionHTTPRequest("", "datatug_demo", "q"))
	if rr.Code != http.StatusServiceUnavailable || calls.Load() != 0 {
		t.Fatalf("a global ceiling on a product with '_' fails closed: status %d calls %d", rr.Code, calls.Load())
	}
	// Without a ceiling the same product is served as before.
	cfg.Limits.PerProductGlobalDailyTokens = nil
	h = NewHandler(cfg)
	if rr := serve(h.Decision, decisionHTTPRequest("", "datatug_demo", "q")); rr.Code != http.StatusOK {
		t.Fatalf("no ceiling: status %d", rr.Code)
	}
}

// ---- minor 10: the request checks run before the resolver ----

func TestPrincipal_requestChecksRunBeforeTheResolver(t *testing.T) {
	withFirebase(t, "")
	var resolverCalls atomic.Int32
	cfg := spendConfig(newReservingStore(), narrowChain(jevWithUsage(new(atomic.Int32), 1, 1)), 0)
	cfg.DecisionPrincipal = PrincipalResolverFunc(func(r *http.Request) (Principal, bool, error) {
		resolverCalls.Add(1)
		return Principal{ID: "demo-session-a", Product: "datatug-demo"}, true, nil
	})
	h := NewHandler(cfg)
	for name, mutate := range map[string]func(*http.Request){
		"bad origin":     func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"body too small": func(r *http.Request) { r.ContentLength = 1 },
		"body too large": func(r *http.Request) { r.ContentLength = maxDecisionBodyBytes + 1 },
	} {
		req := decisionHTTPRequest("good", "datatug-demo", "q")
		mutate(req)
		rr := serve(h.Decision, req)
		if rr.Code != http.StatusForbidden && rr.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, rr.Code)
		}
	}
	if resolverCalls.Load() != 0 {
		t.Errorf("the resolver ran %d times for requests that fail the origin or length check", resolverCalls.Load())
	}
}

// ---- S4: Decided follows the verdict ----

func TestDecision_decidedFollowsTheVerdict(t *testing.T) {
	withFirebase(t, "u1")
	// A chain that keeps non-selected answers returns ok=true for a decision the
	// durable policy refused: it must not be reported as decided.
	pol := decision.DurablePolicy()
	d := clearAnswer()
	d.Scores = map[string]float64{"Invoice.Total": 0.80, "Invoice.Tax": 0.20}
	d.Intent.Confidence, d.Module.Confidence = 0.80, 0.80 // clear, but under the durable 0.90 bar
	cfg := spendConfig(newReservingStore(), narrowChain(), 0)
	cfg.Decisions = decision.Chain{Providers: []decision.Provider{fakeDecider{name: "jev", ok: true, d: d}}, Policy: &pol, KeepNonSelected: true}
	h := NewHandler(cfg)
	rr := serve(h.Decision, decisionHTTPRequest("", "datatug", "which measure"))
	var resp decisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if rr.Code != http.StatusOK || resp.Decided {
		t.Fatalf("status=%d decided=%v: a refused decision is not decided: %s", rr.Code, resp.Decided, rr.Body.String())
	}
	if resp.Decision.Module.Value != "" {
		t.Errorf("a refused decision is not returned: %+v", resp.Decision)
	}
	if resp.Trace == nil || resp.Trace.Outcome != "uncertain" {
		t.Errorf("the verdict still reaches the client on the trace: %+v", resp.Trace)
	}

	// The same chain with a decision that clears the bar is decided.
	d.Scores = map[string]float64{"Invoice.Total": 0.97, "Invoice.Tax": 0.03}
	d.Intent.Confidence, d.Module.Confidence = 0.97, 0.97
	cfg.Decisions = decision.Chain{Providers: []decision.Provider{fakeDecider{name: "jev", ok: true, d: d}}, Policy: &pol, KeepNonSelected: true}
	h = NewHandler(cfg)
	rr = serve(h.Decision, decisionHTTPRequest("", "datatug", "which measure"))
	resp = decisionResponse{}
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if !resp.Decided || resp.Decision.Intent.Value != "Invoice.Total" {
		t.Fatalf("decided=%v: %s", resp.Decided, rr.Body.String())
	}
}

// ---- S3: behaviour changes from aichat v0.7.0 ----

// With the new configuration unset, aichat v0.7.0 changes one thing a caller can
// see: a side-effectful interaction (confirmation, rejection, correction,
// cancellation, undo) needs its own interactionConfidence of at least 0.90 to be
// decided, even from a chain with no selection policy. On the previous aichat
// (v0.4.0) such a decision was decided at the chain's 0.7 module/intent floor.
// This pins the new, safer behaviour.
func TestDecision_aichatV070_sideEffectfulInteractionNeedsItsOwnConfidence(t *testing.T) {
	withFirebase(t, "u1")
	confirm := decision.Decision{
		Module: decision.Scored{Value: "calendar", Confidence: 0.95}, Intent: decision.Scored{Value: "create", Confidence: 0.95},
		Interaction: decision.InteractionConfirmation,
	}
	run := func(d decision.Decision) decisionResponse {
		chain := decision.Chain{Providers: []decision.Provider{fakeDecider{name: "jev", ok: true, d: d}}}
		h := newTestHandler(t, nil, chain, newFakeUsageStore())
		rr := serve(h.Decision, decisionHTTPRequestWith("", decision.Request{Product: "sneat", Text: "yes", Taxonomy: taxonomy()}))
		var resp decisionResponse
		_ = json.Unmarshal(rr.Body.Bytes(), &resp)
		return resp
	}
	if resp := run(confirm); resp.Decided {
		t.Errorf("a confirmation with no interactionConfidence is no longer decided: %+v", resp)
	}
	confirm.InteractionConfidence = 0.95
	if resp := run(confirm); !resp.Decided {
		t.Errorf("a confirmation with interactionConfidence 0.95 is decided: %+v", resp)
	}
	// An ordinary command is unchanged.
	command := confirm
	command.Interaction, command.InteractionConfidence = decision.InteractionCommand, 0
	if resp := run(command); !resp.Decided {
		t.Errorf("an ordinary command is decided as before: %+v", resp)
	}
}

// ---- helpers ----

// decisionHTTPRequestWith posts req as the body, with the demo header when token is set.
func decisionHTTPRequestWith(token string, req decision.Request) *http.Request {
	body, _ := json.Marshal(req)
	r := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	if token != "" {
		r.Header.Set(demoHeader, token)
	}
	return r
}
