// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/facade4aicloud"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/decision"
	"github.com/strongo/aichat/ai/decision/compose"
	"github.com/strongo/aichat/ai/decision/typesafe"
)

// ---- review r2, S1: the estimate does not depend on the engine's name ----

// billingAPI answers like TypeSafe's API, billing bill input tokens per call.
type billingAPI struct {
	calls atomic.Int32
	bill  int
}

func (f *billingAPI) Do(r *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if r.Body != nil {
		_, _ = io.ReadAll(r.Body)
	}
	body := fmt.Sprintf(`{"model":"jev-1.13.0","answers":{"intent":{"type":"choice","choice":"Invoice.Total","probabilities":{"Invoice.Total":0.93,"Invoice.Tax":0.07},"confidence":0.93}},"usage":{"input_tokens":%d,"output_tokens":20}}`, f.bill)
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func tsClient(t *testing.T, api typesafe.HTTPDoer, name string) *typesafe.Client {
	t.Helper()
	c, err := typesafe.New(typesafe.Config{APIKey: "test-key-not-real", Model: "jev-1.13.0", Name: name, HTTPClient: api})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// memCache is a decision cache over the in-memory database store.
func memCache(t *testing.T, inner decision.Provider) *aicloud.CachingProvider {
	t.Helper()
	c, err := aicloud.NewCachingProvider(aicloud.DecisionCacheConfig{Inner: inner, Store: facade4aicloud.NewDecisionCacheStore(), Engine: aicloud.ProviderJev, Model: "jev-1.13.0", Products: []string{"datatug-demo"}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A real engine is metered, and capped, whatever it is called: the estimate and
// the reported usage do not look at the name.
func TestDecision_everyEngineIsMeteredWhateverItIsCalled(t *testing.T) {
	withFirebase(t, "")
	const globalCap = 3_000
	for _, name := range []string{"jev", "typesafe", "jev-eu", "my-engine"} {
		for _, shape := range []string{"plain", "single", "cache"} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				ctx, _ := sneatcoretesting.SetupMemoryDB(t)
				api := &billingAPI{bill: 400}
				var p decision.Provider = tsClient(t, api, name)
				switch shape {
				case "single":
					p = compose.Single(p, compose.WithName("demo-engine"))
				case "cache":
					p = memCache(t, compose.Single(p))
				}
				usage := newReservingStore()
				h := NewHandler(spendConfig(usage, narrowChain(p), globalCap))
				for i := 0; i < 20; i++ {
					serve(h.Decision, decisionHTTPRequest(fmt.Sprintf("demo-session-%d", i), "datatug-demo", fmt.Sprintf("distinct question %d", i)).WithContext(ctx))
				}
				// 420 reported per call; a call is admitted while used + 1000 fits under 3000.
				if api.calls.Load() != 5 || usage.globalUsed("datatug-demo") != 5*420 {
					t.Errorf("upstream calls=%d metered=%d, want 5 calls and 2100 tokens", api.calls.Load(), usage.globalUsed("datatug-demo"))
				}
			})
		}
	}
}

// An engine that reports nothing is charged the estimate, whatever it is called.
func TestDecision_aSilentEngineIsChargedWhateverItIsCalled(t *testing.T) {
	withFirebase(t, "")
	for _, name := range []string{"jev", "typesafe", "jev-eu", "my-engine"} {
		t.Run(name, func(t *testing.T) {
			calls := new(atomic.Int32)
			silent := usageDecider{name: name, d: clearAnswer(), ok: true, calls: calls}
			usage := newReservingStore()
			h := NewHandler(spendConfig(usage, narrowChain(silent), 3_000))
			for i := 0; i < 20; i++ {
				post(h, fmt.Sprintf("demo-session-%d", i), fmt.Sprintf("q %d", i))
			}
			if calls.Load() != 3 || usage.globalUsed("datatug-demo") != 3_000 {
				t.Errorf("engine calls=%d metered=%d, want 3 calls and 3000 tokens", calls.Load(), usage.globalUsed("datatug-demo"))
			}
		})
	}
}

// ---- S2: the estimate scales with the request; non-account bodies are bounded ----

// bigRequest is a decision request of about size bytes (a taxonomy with long
// descriptions), distinct per i.
func bigRequest(size, i int) decision.Request {
	tax := measureTaxonomy()
	tax.Descriptions = map[string]string{"choose:measure": strings.Repeat("x", max(size-300, 0))}
	return decision.Request{Product: "datatug-demo", Text: fmt.Sprintf("question %d", i), Taxonomy: tax}
}

func TestDecision_theReservationScalesWithTheRequest(t *testing.T) {
	withFirebase(t, "")
	usage := newReservingStore()
	h := NewHandler(spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 3000, 20)), 1_000_000))
	req := decisionHTTPRequestWith("demo-session-a", bigRequest(15_000, 1))
	size := int(req.ContentLength)
	rr := serve(h.Decision, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	want := int64((size+3)/4 + aicloud.DecisionCallOverheadTokens)
	if usage.maxReserved != want || want <= aicloud.DefaultDecisionCallEstimateTokens {
		t.Errorf("reserved %d for a %d byte request, want %d (and more than the flat %d)", usage.maxReserved, size, want, aicloud.DefaultDecisionCallEstimateTokens)
	}
	// A small request still reserves the configured estimate.
	usage2 := newReservingStore()
	h2 := NewHandler(spendConfig(usage2, narrowChain(jevWithUsage(new(atomic.Int32), 3000, 20)), 1_000_000))
	post(h2, "demo-session-a", "q")
	if usage2.maxReserved != aicloud.DefaultDecisionCallEstimateTokens {
		t.Errorf("a small request reserves %d, want the configured %d", usage2.maxReserved, aicloud.DefaultDecisionCallEstimateTokens)
	}
}

func TestPrincipal_requestBodyIsBounded(t *testing.T) {
	withFirebase(t, "")
	calls := new(atomic.Int32)
	cfg := spendConfig(newReservingStore(), narrowChain(jevWithUsage(calls, 400, 20)), 1_000_000)
	h := NewHandler(cfg)
	small := decisionHTTPRequestWith("demo-session-a", bigRequest(15_000, 1))
	if rr := serve(h.Decision, small); rr.Code != http.StatusOK {
		t.Fatalf("a 15 KB request is within the 16 KB default: %d", rr.Code)
	}
	big := decisionHTTPRequestWith("demo-session-a", bigRequest(20_000, 2))
	rr := serve(h.Decision, big)
	if rr.Code != http.StatusRequestEntityTooLarge || errorCodeOf(t, rr) != ai.ErrCodeInvalid {
		t.Fatalf("a 20 KB request: status %d: %s", rr.Code, rr.Body.String())
	}
	if calls.Load() != 1 {
		t.Errorf("a refused request must not reach the engine (calls=%d)", calls.Load())
	}

	// Configurable per product.
	cfg.Limits.PerProductNonAccountRequestBytes = map[string]int64{"datatug-demo": 2_000}
	h = NewHandler(cfg)
	if rr := serve(h.Decision, decisionHTTPRequestWith("demo-session-a", bigRequest(3_000, 3))); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a 3 KB request over a 2 KB per-product limit: %d", rr.Code)
	}
	cfg.Limits.PerProductNonAccountRequestBytes = nil
	cfg.Limits.NonAccountRequestBytes = 30_000
	h = NewHandler(cfg)
	if rr := serve(h.Decision, decisionHTTPRequestWith("demo-session-a", bigRequest(20_000, 4))); rr.Code != http.StatusOK {
		t.Errorf("a raised default admits 20 KB: %d", rr.Code)
	}
}

// The bound applies to non-account principals only: an account may send up to the
// endpoint's own 64 KB.
func TestDecision_anAccountIsNotBoundedByTheNonAccountBodyLimit(t *testing.T) {
	withFirebase(t, "u1")
	cfg := spendConfig(newReservingStore(), narrowChain(), 0)
	cfg.Decisions = narrowChain(jevWithUsage(new(atomic.Int32), 400, 20))
	h := NewHandler(cfg)
	req := bigRequest(40_000, 1)
	req.Product = "datatug"
	if rr := serve(h.Decision, decisionHTTPRequestWith("", req)); rr.Code != http.StatusOK {
		t.Fatalf("status %d", rr.Code)
	}
}

// 500 concurrent large requests against the global ceiling: re-measured bound.
func TestDecision_globalCapUnderConcurrentLargeRequests(t *testing.T) {
	withFirebase(t, "")
	const (
		globalCap = 100_000
		n         = 500
		bodySize  = 15_000
	)
	probe := decisionHTTPRequestWith("x", bigRequest(bodySize, 100))
	reserved := int64((int(probe.ContentLength)+3)/4 + aicloud.DecisionCallOverheadTokens)
	for _, tc := range []struct {
		name   string
		actual int // tokens the engine reports per call
	}{
		{"calls cost what the request is estimated at or less", int(reserved) - 400},
		{"calls cost twice the estimate", int(reserved) * 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := new(atomic.Int32)
			eng := slowUsageDecider{jevWithUsage(calls, tc.actual-20, 20)}
			usage := newReservingStore()
			h := NewHandler(spendConfig(usage, narrowChain(eng), globalCap))
			var wg sync.WaitGroup
			var served, refused atomic.Int32
			for i := 0; i < n; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					switch serve(h.Decision, decisionHTTPRequestWith(fmt.Sprintf("demo-session-c%d", i), bigRequest(bodySize, i))).Code {
					case http.StatusOK:
						served.Add(1)
					case http.StatusTooManyRequests:
						refused.Add(1)
					}
				}(i)
			}
			wg.Wait()
			inFlight := int64(globalCap) / usage.minReserved
			allowed := inFlight * max(int64(tc.actual)-usage.minReserved, 0)
			over := max(usage.peakGlobal-globalCap, 0)
			t.Logf("%d concurrent ~%d byte requests, cap %d, reservation %d, actual %d per call: served=%d refused=%d peak global=%d overshoot=%d (bound %d = %d in flight x top-up)",
				n, bodySize, globalCap, usage.minReserved, tc.actual, served.Load(), refused.Load(), usage.peakGlobal, over, allowed, inFlight)
			if over > allowed {
				t.Errorf("overshoot %d is more than the bound %d", over, allowed)
			}
			if served.Load()+refused.Load() != n || int(calls.Load()) != int(served.Load()) {
				t.Errorf("served=%d refused=%d engine calls=%d", served.Load(), refused.Load(), calls.Load())
			}
		})
	}
}

// ---- S3: the breaker ----

// flakyStore fails the writes of a request while failing is set.
type flakyStore struct {
	*reservingStore
	failing atomic.Bool
}

func (f *flakyStore) Consume(ctx context.Context, userID, product string, tokens, limit int64, now time.Time) (ai.Allowance, error) {
	if f.failing.Load() {
		return ai.Allowance{}, errors.New("firestore: aborted, too much contention")
	}
	return f.reservingStore.Consume(ctx, userID, product, tokens, limit, now)
}

func TestPrincipal_oneMeterFailureDoesNotLockAnonymousCallersOut(t *testing.T) {
	withFirebase(t, "")
	store := &flakyStore{reservingStore: newReservingStore()}
	calls := new(atomic.Int32)
	h := NewHandler(spendConfig(store, narrowChain(jevWithUsage(calls, 400, 20)), 1_000_000))
	store.failing.Store(true)
	if rr := post(h, "demo-session-a", "q1"); rr.Code != http.StatusOK {
		t.Fatalf("the call that met the failure is answered: %d", rr.Code)
	}
	store.failing.Store(false)
	for i := 2; i <= 5; i++ {
		if rr := post(h, fmt.Sprintf("demo-session-%d", i), fmt.Sprintf("q%d", i)); rr.Code != http.StatusOK {
			t.Fatalf("call %d after one transient failure: %d, want 200", i, rr.Code)
		}
	}
}

func TestPrincipal_theBreakerRefusesSpendButServesCacheHits(t *testing.T) {
	withFirebase(t, "")
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	store := &flakyStore{reservingStore: newReservingStore()}
	calls := new(atomic.Int32)
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	cfg := spendConfig(store, narrowChain(memCache(t, jevWithUsage(calls, 400, 20))), 1_000_000)
	cfg.Now = func() time.Time { return now }
	h := NewHandler(cfg)
	do := func(id, text string) (int, decisionResponse) {
		rr := serve(h.Decision, decisionHTTPRequest(id, "datatug-demo", text).WithContext(ctx))
		var resp decisionResponse
		_ = json.Unmarshal(rr.Body.Bytes(), &resp)
		return rr.Code, resp
	}
	if c, _ := do("demo-session-seed", "the canonical question"); c != 200 {
		t.Fatalf("seed: %d", c)
	}

	// Three consecutive requests whose meter writes fail open the breaker.
	store.failing.Store(true)
	for i := 0; i < 3; i++ {
		if c, _ := do("demo-session-a", fmt.Sprintf("another question %d", i)); c != http.StatusOK {
			t.Fatalf("failing call %d is answered: %d", i, c)
		}
	}
	enginesBefore := calls.Load()
	// A question that needs the engine is refused...
	if c, _ := do("demo-session-b", "a question never asked"); c != http.StatusServiceUnavailable {
		t.Fatalf("a miss while open: %d, want 503", c)
	}
	if calls.Load() != enginesBefore {
		t.Error("the engine must not run while the breaker is open")
	}
	// ...but a cached question costs nothing and is served.
	if c, r := do("demo-session-c", "The canonical question?"); c != http.StatusOK || !r.Decided || r.Model != aicloud.DecisionCacheName {
		t.Fatalf("a cache hit while open: %d decided=%v model=%q", c, r.Decided, r.Model)
	}

	// After the cool-down the next call is a probe: the store still fails, so the
	// breaker opens again at once.
	now = now.Add(31 * time.Second)
	if c, _ := do("demo-session-d", "probe one"); c != http.StatusOK {
		t.Fatalf("the probe is answered: %d", c)
	}
	if c, _ := do("demo-session-d", "after a failed probe"); c != http.StatusServiceUnavailable {
		t.Fatalf("a failed probe re-opens it: %d", c)
	}
	// Once the store works again, the next probe's success closes it at once.
	store.failing.Store(false)
	now = now.Add(31 * time.Second)
	for i := 0; i < 3; i++ {
		if c, _ := do("demo-session-e", fmt.Sprintf("healthy %d", i)); c != http.StatusOK {
			t.Fatalf("healthy call %d: %d", i, c)
		}
	}
}

// ---- minor 1: waiters of one flight; Admit counts only the leader ----

func TestPrincipal_concurrentIdenticalQuestionsAreAdmittedAndAskedOnce(t *testing.T) {
	withFirebase(t, "")
	ctx, _ := sneatcoretesting.SetupMemoryDB(t)
	calls := new(atomic.Int32)
	eng := slowUsageDecider{jevWithUsage(calls, 400, 20)}
	var admits atomic.Int32
	cfg := spendConfig(newReservingStore(), narrowChain(memCache(t, eng)), 10_000_000)
	cfg.DecisionPrincipal = PrincipalResolverFunc(func(r *http.Request) (Principal, bool, error) {
		return Principal{ID: r.Header.Get(demoHeader), Product: "datatug-demo", Admit: func(context.Context, string, string) error { admits.Add(1); return nil }}, true, nil
	})
	h := NewHandler(cfg)
	var wg sync.WaitGroup
	var decided atomic.Int32
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rr := serve(h.Decision, decisionHTTPRequest(fmt.Sprintf("demo-session-%d", i), "datatug-demo", "the same brand new question").WithContext(ctx))
			var resp decisionResponse
			_ = json.Unmarshal(rr.Body.Bytes(), &resp)
			if resp.Decided {
				decided.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if decided.Load() != 100 {
		t.Errorf("decided %d of 100", decided.Load())
	}
	if admits.Load() != calls.Load() || calls.Load() > 50 {
		t.Errorf("Admit calls=%d engine calls=%d: only a request that asks the engine is admitted, and waiters share its answer", admits.Load(), calls.Load())
	}
}

// ---- minor 2: the ceiling first; the question digest ----

func TestPrincipal_admitIsNotCalledAtTheCeiling(t *testing.T) {
	withFirebase(t, "")
	var admits atomic.Int32
	usage := newReservingStore()
	usage.used[usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")] = 9_500
	calls := new(atomic.Int32)
	cfg := spendConfig(usage, narrowChain(jevWithUsage(calls, 400, 20)), 10_000)
	cfg.DecisionPrincipal = idResolver("datatug-demo", func(context.Context, string, string) error { admits.Add(1); return nil })
	h := NewHandler(cfg)
	for i := 0; i < 10; i++ {
		if rr := post(h, "demo-session-1", fmt.Sprintf("q %d", i)); rr.Code != http.StatusTooManyRequests {
			t.Fatalf("call %d: %d", i, rr.Code)
		}
	}
	if admits.Load() != 0 || calls.Load() != 0 {
		t.Errorf("at the ceiling: Admit calls=%d engine calls=%d, want 0 and 0 (no session is charged for a call that cannot run)", admits.Load(), calls.Load())
	}
	// Below the ceiling Admit follows the reservation.
	usage.used[usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")] = 0
	if rr := post(h, "demo-session-1", "q"); rr.Code != http.StatusOK || admits.Load() != 1 {
		t.Fatalf("status=%d admits=%d", rr.Code, admits.Load())
	}
}

func TestQuestionDigest(t *testing.T) {
	base := decision.Request{Product: "datatug-demo", Text: "Which measure is the total?", Taxonomy: measureTaxonomy()}
	d0 := questionDigest(base)
	if len(d0) != 64 {
		t.Fatalf("digest %q is not a hex SHA-256", d0)
	}
	same := base
	same.Text = "  which MEASURE is   the total ! "
	same.InteractionID = "9b2c7d1e-0000-4000-8000-000000000001"
	same.TZ = "Europe/Oslo"
	if questionDigest(same) != d0 {
		t.Error("the same question, spelled differently or with another interaction id, has the same digest")
	}
	for name, mut := range map[string]func(*decision.Request){
		"text":     func(r *decision.Request) { r.Text = "Which measure is the tax?" },
		"product":  func(r *decision.Request) { r.Product = "datatug" },
		"taxonomy": func(r *decision.Request) { r.Taxonomy.Modules[0].Intents = []string{"Invoice.Total"} },
	} {
		r := base
		r.Taxonomy = measureTaxonomy()
		mut(&r)
		if questionDigest(r) == d0 {
			t.Errorf("a different %s must change the digest", name)
		}
	}
	// Boundaries are not ambiguous.
	a, b := base, base
	a.Product, a.Text = "ab", "c"
	b.Product, b.Text = "a", "bc"
	if questionDigest(a) == questionDigest(b) {
		t.Error("(ab, c) and (a, bc) must not collide")
	}
}

func TestPrincipal_admitReceivesTheQuestionDigest(t *testing.T) {
	withFirebase(t, "")
	var got []string
	admit := func(_ context.Context, id, question string) error { got = append(got, id+"|"+question); return nil }
	cfg := spendConfig(newReservingStore(), narrowChain(jevWithUsage(new(atomic.Int32), 400, 20)), 100_000)
	cfg.DecisionPrincipal = idResolver("datatug-demo", admit)
	h := NewHandler(cfg)
	for _, id := range []string{"9b2c7d1e-0000-4000-8000-000000000001", "9b2c7d1e-0000-4000-8000-000000000002"} {
		req := decisionHTTPRequestWith("demo-session-a", decision.Request{Product: "datatug-demo", Text: "Which measure is the total?", Taxonomy: measureTaxonomy(), InteractionID: id})
		serve(h.Decision, req)
	}
	want := questionDigest(decision.Request{Product: "datatug-demo", Text: "which measure is the total", Taxonomy: measureTaxonomy()})
	if len(got) != 2 || !strings.HasSuffix(got[0], "|"+want) || !strings.HasSuffix(got[1], "|"+want) || got[0] == got[1] {
		t.Errorf("Admit saw %v: want two different interaction ids and the same question digest", got)
	}
}

// ---- minor 3: chains for non-account callers are validated; refusals meter what ran ----

func TestConfig_validateNonAccountChains(t *testing.T) {
	jev := jevWithUsage(new(atomic.Int32), 1, 1)
	other := usageDecider{name: "other", d: clearAnswer(), ok: true, calls: new(atomic.Int32)}
	ok := Config{NonAccountDecisions: map[string]decision.Chain{"datatug-demo": narrowChain(jev)}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a single provider is valid: %v", err)
	}
	if err := (Config{}).Validate(); err != nil {
		t.Fatalf("no non-account chains is valid: %v", err)
	}
	bad := map[string]decision.Chain{
		"two providers":         narrowChain(jev, other),
		"no provider":           narrowChain(),
		"falls through a quota": {Providers: []decision.Provider{jev}, StopOnQuota: decision.FallThrough},
	}
	for name, chain := range bad {
		cfg := Config{NonAccountDecisions: map[string]decision.Chain{"datatug-demo": chain}}
		if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "datatug-demo") {
			t.Errorf("%s: err = %v", name, err)
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: NewHandler must refuse it", name)
				}
			}()
			NewHandler(cfg)
		}()
	}
	// Account chains are not restricted.
	acct := Config{Decisions: narrowChain(jev, other), ProductDecisions: map[string]decision.Chain{"x": {Providers: []decision.Provider{jev, other}, StopOnQuota: decision.FallThrough}}}
	if err := acct.Validate(); err != nil {
		t.Errorf("account chains are unrestricted: %v", err)
	}
}

// An account chain may still put an engine beside the cache and let it fall
// through a refusal: the call is refused (429), but what the other engine did is
// metered.
func TestDecision_aRefusedCallStillMetersWhatRan(t *testing.T) {
	withFirebase(t, "u1")
	for _, tc := range []struct {
		name      string
		stop      decision.StopPolicy
		wantCalls int32
	}{{"stops at the refusal", decision.StopChain, 0}, {"falls through to the engine beside the cache", decision.FallThrough, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := sneatcoretesting.SetupMemoryDB(t)
			other := usageDecider{name: "other-paid-engine", d: clearAnswer(), ok: true, calls: new(atomic.Int32)} // reports no usage
			usage := newReservingStore()
			usage.used[usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")] = 9_900
			chain := narrowChain(memCache(t, jevWithUsage(new(atomic.Int32), 400, 20)), other)
			chain.StopOnQuota = tc.stop
			cfg := spendConfig(usage, narrowChain(), 10_000)
			cfg.Decisions = chain
			h := NewHandler(cfg)
			rr := serve(h.Decision, decisionHTTPRequest("", "datatug-demo", "q").WithContext(ctx))
			if rr.Code != http.StatusTooManyRequests {
				t.Fatalf("status = %d", rr.Code)
			}
			if other.calls.Load() != tc.wantCalls {
				t.Fatalf("the engine beside the cache ran %d times, want %d", other.calls.Load(), tc.wantCalls)
			}
			charged := usage.used[usage.key("u1", "datatug-demo")]
			if tc.wantCalls == 0 && charged != 0 {
				t.Errorf("nothing ran, nothing charged: %d", charged)
			}
			if tc.wantCalls == 1 && charged != aicloud.DefaultDecisionCallEstimateTokens {
				t.Errorf("the engine that ran is charged the estimate, got %d", charged)
			}
		})
	}
}

// If the reservation of a refused request cannot be released, the refusal stands
// and the reservation stays counted (conservative).
func TestPrincipal_aFailedReleaseKeepsTheReservation(t *testing.T) {
	withFirebase(t, "")
	usage := newReservingStore()
	usage.settleErr = errors.New("firestore down")
	cfg := spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 400, 20)), 100_000)
	cfg.DecisionPrincipal = idResolver("datatug-demo", func(context.Context, string, string) error { return ErrPrincipalLimit })
	h := NewHandler(cfg)
	rr := post(h, "demo-session-a", "q")
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d", rr.Code)
	}
	if got := usage.globalUsed("datatug-demo"); got != aicloud.DefaultDecisionCallEstimateTokens {
		t.Errorf("the unreleased reservation stays counted at %d, got %d", aicloud.DefaultDecisionCallEstimateTokens, got)
	}
}

// With no global ceiling there is nothing to release when Admit refuses.
func TestPrincipal_aRefusedAdmissionWithNoCeilingHasNothingToRelease(t *testing.T) {
	withFirebase(t, "")
	usage := newReservingStore()
	cfg := spendConfig(usage, narrowChain(jevWithUsage(new(atomic.Int32), 400, 20)), 0)
	cfg.DecisionPrincipal = idResolver("datatug-demo", func(context.Context, string, string) error { return ErrPrincipalLimit })
	h := NewHandler(cfg)
	if rr := post(h, "demo-session-a", "q"); rr.Code != http.StatusTooManyRequests || usage.settles != 0 {
		t.Fatalf("status %d settles %d", rr.Code, usage.settles)
	}
}
