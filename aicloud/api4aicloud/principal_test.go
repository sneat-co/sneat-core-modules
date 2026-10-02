// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

const demoHeader = "X-Demo-Token"

// demoResolver is the host's authenticator in miniature: it owns one header.
func demoResolver() PrincipalResolver {
	return PrincipalResolverFunc(func(r *http.Request) (Principal, bool, error) {
		switch r.Header.Get(demoHeader) {
		case "":
			return Principal{}, false, nil
		case "good":
			return Principal{ID: "demo-session-s1", Product: "datatug-demo"}, true, nil
		case "second":
			return Principal{ID: "demo-session-s2", Product: "datatug-demo"}, true, nil
		case "reserved":
			return Principal{ID: aicloud.GlobalAllowanceUserID, Product: "datatug-demo"}, true, nil
		case "no-id":
			return Principal{Product: "datatug-demo"}, true, nil
		case "no-product":
			return Principal{ID: "demo-session-s3"}, true, nil
		default: // "expired" and anything else: ours, but not valid
			return Principal{}, false, errors.New("demo token expired: secret-detail")
		}
	})
}

// withFirebase stubs the Firebase token check for one test and counts how many
// times it was consulted. userID == "" rejects every request.
func withFirebase(t *testing.T, userID string) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	prev := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = prev })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		calls.Add(1)
		if userID == "" {
			return nil, errors.New("not a firebase token")
		}
		return &sneatauth.Token{UID: userID}, nil
	}
	return &calls
}

// countingProvider counts calls and answers like fakeDecider.
type countingProvider struct {
	fakeDecider
	calls *atomic.Int32
}

func (c countingProvider) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	c.calls.Add(1)
	return c.fakeDecider.Decide(ctx, req)
}

// usageDecider is a Jev-like traced provider that reports usage on its attempt.
type usageDecider struct {
	name  string
	d     decision.Decision
	ok    bool
	err   error
	usage *decision.Usage
	calls *atomic.Int32
}

func (u usageDecider) Name() string { return u.name }
func (u usageDecider) Decide(ctx context.Context, req decision.Request) (decision.Decision, bool, error) {
	d, ok, _, err := u.DecideTraced(ctx, req)
	return d, ok, err
}
func (u usageDecider) DecideTraced(context.Context, decision.Request) (decision.Decision, bool, decision.Report, error) {
	u.calls.Add(1)
	rep := decision.Report{Engine: u.name, Attempts: []decision.Attempt{{Provider: u.name, Outcome: decision.AttemptDecided, Usage: u.usage}}}
	if u.err != nil {
		rep.Attempts[0].Outcome, rep.Attempts[0].Detail = decision.AttemptError, u.err.Error()
	}
	return u.d, u.ok, rep, u.err
}

func clearAnswer() decision.Decision { return jevAnswer() }

// demoRig is a handler for the demo: accounts on `datatug` get Jev with an LLM
// backup in the chain, anonymous principals on `datatug-demo` get Jev alone.
type demoRig struct {
	h          *Handler
	usage      *fakeUsageStore
	sink       *captureTelemetry
	jevCalls   *atomic.Int32 // the demo (non-account) chain's engine
	llmCalls   *atomic.Int32 // the account chain's paid backup
	accJevCall *atomic.Int32
}

func newDemoRig(t *testing.T, mutate func(*Config, *demoRig)) *demoRig {
	t.Helper()
	r := &demoRig{usage: newFakeUsageStore(), sink: &captureTelemetry{}, jevCalls: new(atomic.Int32), llmCalls: new(atomic.Int32), accJevCall: new(atomic.Int32)}
	pol := decision.NarrowingPolicy()
	demoJev := usageDecider{name: aicloud.ProviderJev, d: clearAnswer(), ok: true, usage: &decision.Usage{InputTokens: 50, OutputTokens: 10}, calls: r.jevCalls}
	accountJev := usageDecider{name: aicloud.ProviderJev, d: clearAnswer(), ok: false, calls: r.accJevCall} // abstains, so the backup is reachable
	backup := countingProvider{fakeDecider{name: aicloud.ProviderLLMDecider, ok: true, d: clearAnswer()}, r.llmCalls}
	cfg := Config{
		Telemetry:           r.sink,
		Usage:               r.usage,
		Limits:              aicloud.Limits{DefaultDailyTokens: testDailyTokens, PerProductDailyTokens: map[string]int64{"datatug-demo": 20_000}},
		Products:            []string{"sneat", "datatug", "datatug-demo"},
		Now:                 func() time.Time { return time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC) },
		Decisions:           decision.Chain{Providers: []decision.Provider{accountJev, backup}, Policy: &pol},
		DecisionPrincipal:   demoResolver(),
		NonAccountDecisions: map[string]decision.Chain{"datatug-demo": {Providers: []decision.Provider{demoJev}, Policy: &pol}},
	}
	if mutate != nil {
		mutate(&cfg, r)
	}
	r.h = NewHandler(cfg)
	return r
}

func decisionHTTPRequest(token, product, text string) *http.Request {
	body, _ := json.Marshal(decision.Request{Product: product, Text: text, Taxonomy: measureTaxonomy()})
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/decision", bytes.NewReader(body))
	if token != "" {
		req.Header.Set(demoHeader, token)
	}
	return req
}

func serve(h http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	h(rr, req)
	return rr
}

func errorCodeOf(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("not an error body: %q", rr.Body.String())
	}
	return er.Error.Code
}

// ---- B-2 first step: a user context for a non-Firebase principal ----

// This is the proof B-2 starts with: no Firebase token exists anywhere in this
// test (the Firebase check would reject everything), yet the facade API gives
// the handler a user context for the principal, and everything downstream (the
// allowance, rate limit and telemetry, all keyed by the user ID) works with it.
func TestPrincipal_userContextForANonFirebaseCaller(t *testing.T) {
	firebase := withFirebase(t, "")
	rig := newDemoRig(t, nil)
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure is the total?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	if firebase.Load() != 0 {
		t.Errorf("the Firebase check ran %d times for a principal", firebase.Load())
	}
	if got := rig.usage.used[rig.usage.key("demo-session-s1", "datatug-demo")]; got != 60 {
		t.Errorf("tokens metered for the principal = %d, want 60", got)
	}
	var sawUser bool
	for _, e := range rig.sink.events {
		if e.UserID == "demo-session-s1" && e.Product == "datatug-demo" {
			sawUser = true
		}
	}
	if !sawUser {
		t.Errorf("telemetry must carry the principal as the user: %+v", rig.sink.events)
	}
	var resp decisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if !resp.Decided || resp.Decision.Intent.Value != "Invoice.Total" {
		t.Errorf("response = %+v", resp)
	}
}

// ---- dark until wired ----

func TestPrincipal_unsetChangesNothing(t *testing.T) {
	// No resolver: a demo header is just a header, the endpoint is Firebase-only.
	firebase := withFirebase(t, "")
	rig := newDemoRig(t, func(c *Config, _ *demoRig) { c.DecisionPrincipal, c.NonAccountDecisions = nil, nil })
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "x"))
	if rr.Code != http.StatusUnauthorized || firebase.Load() != 1 {
		t.Fatalf("status=%d firebase calls=%d, want a 401 from the Firebase path", rr.Code, firebase.Load())
	}

	// And an account is served exactly as before.
	withFirebase(t, "u1")
	rig = newDemoRig(t, func(c *Config, _ *demoRig) { c.DecisionPrincipal, c.NonAccountDecisions = nil, nil })
	rr = serve(rig.h.Decision, decisionHTTPRequest("", "datatug", "Which measure?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("account status = %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPrincipal_requestWithoutItsCredentialsFallsBackToFirebase(t *testing.T) {
	firebase := withFirebase(t, "u1")
	rig := newDemoRig(t, nil)
	rr := serve(rig.h.Decision, decisionHTTPRequest("", "datatug", "Which measure?"))
	if rr.Code != http.StatusOK || firebase.Load() != 1 {
		t.Fatalf("status=%d firebase=%d: %s", rr.Code, firebase.Load(), rr.Body.String())
	}
}

// ---- refusals ----

func TestPrincipal_refusals(t *testing.T) {
	tests := []struct {
		name    string
		token   string
		product string
		origin  string
		mutate  func(*http.Request)
		status  int
		code    string
	}{
		{"invalid credentials", "expired", "datatug-demo", "", nil, http.StatusUnauthorized, ai.ErrCodeAuth},
		{"resolver returned no id", "no-id", "datatug-demo", "", nil, http.StatusUnauthorized, ai.ErrCodeAuth},
		{"resolver returned no product", "no-product", "datatug-demo", "", nil, http.StatusUnauthorized, ai.ErrCodeAuth},
		{"reserved caller id", "reserved", "datatug-demo", "", nil, http.StatusUnauthorized, ai.ErrCodeAuth},
		{"another product than the pinned one", "good", "datatug", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"a product this deployment does not serve", "good", "nope", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"no product at all", "good", "", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"the pinned product in another case", "good", "Datatug-Demo", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"the pinned product with a trailing space", "good", "datatug-demo ", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"a look-alike product (unicode hyphen)", "good", "datatug\u2010demo", "", nil, http.StatusForbidden, ai.ErrCodeInvalid},
		{"bad origin", "good", "datatug-demo", "https://evil.example", nil, http.StatusForbidden, ""},
		{"body too small", "good", "datatug-demo", "", func(r *http.Request) { r.ContentLength = 1 }, http.StatusBadRequest, ai.ErrCodeInvalid},
		{"body too large", "good", "datatug-demo", "", func(r *http.Request) { r.ContentLength = maxDecisionBodyBytes + 1 }, http.StatusBadRequest, ai.ErrCodeInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withFirebase(t, "")
			rig := newDemoRig(t, nil)
			req := decisionHTTPRequest(tt.token, tt.product, "Which measure?")
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.mutate != nil {
				tt.mutate(req)
			}
			rr := serve(rig.h.Decision, req)
			if rr.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", rr.Code, tt.status, rr.Body.String())
			}
			if tt.code != "" {
				if got := errorCodeOf(t, rr); got != tt.code {
					t.Errorf("code = %q, want %q", got, tt.code)
				}
			}
			if strings.Contains(rr.Body.String(), "secret-detail") {
				t.Errorf("the resolver's error text must not reach the client: %s", rr.Body.String())
			}
			if rig.jevCalls.Load() != 0 || rig.llmCalls.Load() != 0 {
				t.Errorf("a refused request must not run an engine")
			}
		})
	}
}

func TestPrincipal_originIsAnsweredForABrowser(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, nil)
	req := decisionHTTPRequest("good", "datatug-demo", "Which measure?")
	req.Header.Set("Origin", "http://localhost:4200")
	rr := serve(rig.h.Decision, req)
	if rr.Code != http.StatusOK || rr.Header().Get("Access-Control-Allow-Origin") != "http://localhost:4200" {
		t.Fatalf("status=%d allow-origin=%q", rr.Code, rr.Header().Get("Access-Control-Allow-Origin"))
	}
	// A refused credential is answered with the origin too, so the browser can read the 401.
	req = decisionHTTPRequest("expired", "datatug-demo", "x")
	req.Header.Set("Origin", "http://localhost:4200")
	rr = serve(rig.h.Decision, req)
	if rr.Code != http.StatusUnauthorized || rr.Header().Get("Access-Control-Allow-Origin") != "http://localhost:4200" {
		t.Fatalf("status=%d allow-origin=%q", rr.Code, rr.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestDecision_reservedAccountIDIsRefused(t *testing.T) {
	// A Firebase UID that equals the reserved global-allowance id must not be
	// able to read or write the global counter as if it were a caller.
	withFirebase(t, aicloud.GlobalAllowanceUserID)
	rig := newDemoRig(t, nil)
	rr := serve(rig.h.Decision, decisionHTTPRequest("", "datatug", "x"))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d", rr.Code)
	}
}

// ---- the founder's ruling: anonymous traffic never reaches the backup ----

func TestPrincipal_anonymousIsServedByItsOwnChainOnly(t *testing.T) {
	withFirebase(t, "u1")
	rig := newDemoRig(t, nil)

	// Anonymous: Jev only. The account chain's paid backup is never called.
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if rig.jevCalls.Load() != 1 || rig.llmCalls.Load() != 0 {
		t.Errorf("anonymous: jev=%d llm=%d, want 1 and 0", rig.jevCalls.Load(), rig.llmCalls.Load())
	}

	// A signed-in account on the same server keeps the backup: its Jev abstains and
	// the LLM decider answers.
	rr = serve(rig.h.Decision, decisionHTTPRequest("", "datatug", "Which measure?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
	var resp decisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if !resp.Decided || rig.llmCalls.Load() != 1 || rig.accJevCall.Load() != 1 {
		t.Errorf("account: decided=%v llm=%d jev=%d, want the backup to answer", resp.Decided, rig.llmCalls.Load(), rig.accJevCall.Load())
	}
}

func TestPrincipal_aProductWithNoNonAccountChainIsRefused(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, func(c *Config, _ *demoRig) { c.NonAccountDecisions = nil })
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d: it must never fall back to the account chain", rr.Code)
	}
	if rig.llmCalls.Load() != 0 || rig.accJevCall.Load() != 0 {
		t.Errorf("the account chain ran for a principal")
	}
}

func TestDecision_productDecisionsOverrideForAccounts(t *testing.T) {
	withFirebase(t, "u1")
	overrideCalls := new(atomic.Int32)
	rig := newDemoRig(t, func(c *Config, _ *demoRig) {
		c.ProductDecisions = map[string]decision.Chain{"datatug": {Providers: []decision.Provider{
			countingProvider{fakeDecider{name: "rules", ok: true, d: clearAnswer()}, overrideCalls},
		}}}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("", "datatug", "Which measure?"))
	if rr.Code != http.StatusOK || overrideCalls.Load() != 1 || rig.accJevCall.Load() != 0 {
		t.Fatalf("status=%d override=%d default=%d", rr.Code, overrideCalls.Load(), rig.accJevCall.Load())
	}
	// A product with no override uses the default chain.
	rr = serve(rig.h.Decision, decisionHTTPRequest("", "sneat", "Which measure?"))
	if rr.Code != http.StatusOK || rig.accJevCall.Load() != 1 {
		t.Fatalf("status=%d default=%d", rr.Code, rig.accJevCall.Load())
	}
}

// ---- the other endpoints stay Firebase-only ----

func TestPrincipal_isRefusedOnEveryOtherEndpoint(t *testing.T) {
	withFirebase(t, "") // Firebase rejects the demo token, as it would
	rig := newDemoRig(t, nil)
	chatBody, _ := json.Marshal(ai.ChatRequest{Messages: []ai.Message{{Role: ai.RoleUser, Text: "hi"}}})
	interactionBody := []byte(`{"interactionId":"9b2c7d1e-0000-4000-8000-000000000001","product":"datatug-demo","status":"completed"}`)
	tests := []struct {
		name   string
		handle http.HandlerFunc
		method string
		path   string
		body   []byte
	}{
		{"chat", rig.h.Chat, http.MethodPost, "/v0/ai/chat", chatBody},
		{"usage", rig.h.Usage, http.MethodGet, "/v0/ai/usage?product=datatug-demo", nil},
		{"interaction", rig.h.Interaction, http.MethodPost, "/v0/ai/interactions", interactionBody},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, bytes.NewReader(tt.body))
			req.Header.Set(demoHeader, "good")
			req.Header.Set(cloudproto.HeaderProduct, "datatug-demo")
			rr := serve(tt.handle, req)
			if rr.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401: %s", rr.Code, rr.Body.String())
			}
			if rig.llmCalls.Load() != 0 {
				t.Error("no engine may run")
			}
		})
	}
}

// ---- the global cap ----

func TestDecision_globalDailyCap(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, func(c *Config, _ *demoRig) {
		c.Limits.PerProductGlobalDailyTokens = map[string]int64{"datatug-demo": 100}
	})
	global := rig.usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")

	// Each call costs 60 tokens: 0 -> 60 -> 120, then the ceiling stops the next.
	for i, token := range []string{"good", "second"} {
		rr := serve(rig.h.Decision, decisionHTTPRequest(token, "datatug-demo", "Which measure?"))
		if rr.Code != http.StatusOK {
			t.Fatalf("call %d: status = %d: %s", i+1, rr.Code, rr.Body.String())
		}
	}
	if got := rig.usage.used[global]; got != 120 {
		t.Fatalf("global used = %d, want 120 (both callers count)", got)
	}
	if rig.usage.used[rig.usage.key("demo-session-s1", "datatug-demo")] != 60 {
		t.Errorf("per-caller usage is kept separately: %+v", rig.usage.used)
	}

	jevBefore := rig.jevCalls.Load()
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusTooManyRequests || errorCodeOf(t, rr) != ai.ErrCodeQuota {
		t.Fatalf("status = %d code=%q, want 429 quota: %s", rr.Code, errorCodeOf(t, rr), rr.Body.String())
	}
	if rig.jevCalls.Load() != jevBefore {
		t.Error("the engine must not run once the ceiling is reached")
	}
}

func TestDecision_noGlobalCapMeansNoGlobalDocument(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, nil) // PerProductGlobalDailyTokens unset
	if rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?")); rr.Code != http.StatusOK {
		t.Fatalf("status = %d", rr.Code)
	}
	if _, ok := rig.usage.used[rig.usage.key(aicloud.GlobalAllowanceUserID, "datatug-demo")]; ok {
		t.Errorf("nothing may touch the global document when no ceiling is set: %+v", rig.usage.used)
	}
	if rig.usage.allowanceCalls != 1 || rig.usage.consumeCalls != 1 {
		t.Errorf("allowance reads=%d consumes=%d, want one each (the per-caller ones)", rig.usage.allowanceCalls, rig.usage.consumeCalls)
	}
}

// globalFailingStore fails reads and/or writes of the reserved global document only.
type globalFailingStore struct {
	*fakeUsageStore
	readErr, writeErr error
}

func (s globalFailingStore) Allowance(ctx context.Context, userID, product string, limit int64, now time.Time) (ai.Allowance, error) {
	if userID == aicloud.GlobalAllowanceUserID && s.readErr != nil {
		return ai.Allowance{}, s.readErr
	}
	return s.fakeUsageStore.Allowance(ctx, userID, product, limit, now)
}

func (s globalFailingStore) Consume(ctx context.Context, userID, product string, tokens, limit int64, now time.Time) (ai.Allowance, error) {
	if userID == aicloud.GlobalAllowanceUserID && s.writeErr != nil {
		return ai.Allowance{}, s.writeErr
	}
	return s.fakeUsageStore.Consume(ctx, userID, product, tokens, limit, now)
}

func TestDecision_globalCapFailsClosedOnAReadError(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, func(c *Config, r *demoRig) {
		c.Limits.PerProductGlobalDailyTokens = map[string]int64{"datatug-demo": 100}
		c.Usage = globalFailingStore{fakeUsageStore: r.usage, readErr: errors.New("firestore down")}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusServiceUnavailable || rig.jevCalls.Load() != 0 {
		t.Fatalf("status=%d jev=%d: an unreadable ceiling must refuse, not allow", rr.Code, rig.jevCalls.Load())
	}
}

func TestDecision_globalMeteringFailureDoesNotFailTheAnswer(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, func(c *Config, r *demoRig) {
		c.Limits.PerProductGlobalDailyTokens = map[string]int64{"datatug-demo": 100}
		c.Usage = globalFailingStore{fakeUsageStore: r.usage, writeErr: errors.New("firestore down")}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rr.Code, rr.Body.String())
	}
}

// ---- the response trace ----

func TestDecision_responseCarriesTheTrace(t *testing.T) {
	withFirebase(t, "")
	rig := newDemoRig(t, nil)
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	var resp decisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	tr := resp.Trace
	if tr == nil || tr.DecidedBy != "jev" || tr.Engine != "jev" || !tr.Calibrated || tr.Provenance != "calibrated" || tr.Outcome != "selected" || tr.CacheHit {
		t.Fatalf("trace = %+v", tr)
	}
	if len(tr.Attempts) != 1 || tr.Attempts[0].Provider != "jev" || tr.Attempts[0].Outcome != decision.AttemptDecided || tr.Attempts[0].Usage == nil || tr.Attempts[0].Usage.InputTokens != 50 {
		t.Errorf("attempts = %+v", tr.Attempts)
	}
	// Additive: a client that only knows cloudproto.DecisionResponse still reads it.
	var plain cloudproto.DecisionResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &plain); err != nil || !plain.Decided {
		t.Fatalf("plain decode: %v %+v", err, plain)
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(rr.Body.Bytes(), &raw)
	for _, name := range []string{"decided", "decision", "model", "usage", "trace"} {
		if _, ok := raw[name]; !ok {
			t.Errorf("response has no %q: %s", name, rr.Body.String())
		}
	}
}

func TestDecision_traceHidesAnEnginesErrorText(t *testing.T) {
	withFirebase(t, "")
	calls := new(atomic.Int32)
	pol := decision.NarrowingPolicy()
	rig := newDemoRig(t, func(c *Config, _ *demoRig) {
		c.NonAccountDecisions = map[string]decision.Chain{"datatug-demo": {Policy: &pol, Providers: []decision.Provider{
			usageDecider{name: "jev", err: errors.New("POST https://api.typesafe.ai/v1/systemone: 529"), calls: calls},
		}}}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "typesafe") {
		t.Fatalf("status=%d: an engine's error text must not reach the client: %s", rr.Code, rr.Body.String())
	}
	var resp decisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Decided || len(resp.Trace.Attempts) != 1 || resp.Trace.Attempts[0].Outcome != decision.AttemptError || resp.Trace.Attempts[0].Detail != "" {
		t.Errorf("trace = %+v", resp.Trace)
	}
}

func TestDecision_responseReportsAnUncertainVerdict(t *testing.T) {
	withFirebase(t, "")
	pol := decision.NarrowingPolicy()
	narrow := clearAnswer()
	narrow.Scores = map[string]float64{"Invoice.Total": 0.55, "Invoice.Tax": 0.45}
	narrow.Intent.Confidence = 0.55
	rig := newDemoRig(t, func(c *Config, _ *demoRig) {
		c.NonAccountDecisions = map[string]decision.Chain{"datatug-demo": {Policy: &pol, Providers: []decision.Provider{
			usageDecider{name: "jev", d: narrow, ok: true, calls: new(atomic.Int32)},
		}}}
	})
	rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	var resp decisionResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &resp)
	if resp.Decided || resp.Trace == nil || resp.Trace.Outcome != "uncertain" {
		t.Fatalf("decided=%v trace=%+v", resp.Decided, resp.Trace)
	}
	if len(resp.Trace.Attempts) != 1 || resp.Trace.Attempts[0].Outcome != decision.AttemptUncertain || resp.Trace.Attempts[0].Detail != "uncertain: narrow_gap" {
		t.Errorf("the policy's verdict detail is carried: %+v", resp.Trace.Attempts)
	}
}

func TestPolicyOutcome(t *testing.T) {
	tests := []struct {
		name string
		tr   decision.Trace
		want string
	}{
		{"recorded on an accepted answer", decision.Trace{Outcome: decision.OutcomeSelected}, "selected"},
		{"nothing decided, nothing refused", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptAbstained}, {Outcome: decision.AttemptError}}}, ""},
		{"an invalid answer", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptInvalid, Detail: "answer failed validation (1 problem(s))"}}}, "invalid"},
		{"an uncertain answer", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptUncertain, Detail: "uncertain: narrow_gap"}}}, "uncertain"},
		{"a none answer", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptUncertain, Detail: "none: none_of_these"}}}, "none"},
		{"an unscored answer", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptUncertain, Detail: "unscored: not_calibrated"}}}, "unscored"},
		{"an uncertain attempt with no readable verdict", decision.Trace{Attempts: []decision.Attempt{{Outcome: decision.AttemptUncertain, Detail: "something else"}}}, "uncertain"},
		{"the last refusal wins", decision.Trace{Attempts: []decision.Attempt{
			{Outcome: decision.AttemptUncertain, Detail: "none: none_of_these"}, {Outcome: decision.AttemptUncertain, Detail: "uncertain: low_confidence"},
		}}, "uncertain"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policyOutcome(tt.tr); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNewDecisionTrace_attemptsAreNeverNull(t *testing.T) {
	b, _ := json.Marshal(newDecisionTrace(decision.Trace{}))
	if !strings.Contains(string(b), `"attempts":[]`) {
		t.Errorf("an empty trace must still list attempts: %s", b)
	}
	tr := newDecisionTrace(decision.Trace{StoppedBy: decision.AttemptQuota, Strategy: "hedged", FallbackFired: true, HedgeFired: true,
		Attempts: []decision.Attempt{{Provider: "jev", Outcome: decision.AttemptQuota, Detail: "secret"}}})
	if tr.StoppedBy != "quota" || tr.Strategy != "hedged" || !tr.FallbackFired || !tr.HedgeFired || tr.Attempts[0].Detail != "" {
		t.Errorf("trace = %+v", tr)
	}
}

// ---- telemetry: candidates before and after, and cache hit ----

func TestCandidatesBefore(t *testing.T) {
	tax := decision.Taxonomy{Modules: []decision.ModuleSpec{
		{Name: "a", Intents: []string{"x", "y", "z"}},
		{Name: "b"}, // no intents: one option
	}}
	if got := candidatesBefore(tax); got != 4 {
		t.Errorf("candidatesBefore = %d, want 4", got)
	}
	if got := candidatesBefore(decision.Taxonomy{}); got != 0 {
		t.Errorf("empty taxonomy = %d", got)
	}
}

func detectionPayloads(t *testing.T, sink *captureTelemetry) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range sink.events {
		if e.EventType != "detection" {
			continue
		}
		var p map[string]any
		if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestDecision_telemetryCarriesCandidatesAndCacheHit(t *testing.T) {
	withFirebase(t, "")
	// Decided: 2 candidates before, 1 after; not a cache hit.
	rig := newDemoRig(t, nil)
	serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	got := detectionPayloads(t, rig.sink)
	if len(got) != 1 || got[0]["candidates_before"] != float64(2) || got[0]["candidates_after"] != float64(1) || got[0]["cache_hit"] != false {
		t.Fatalf("decided: %v", got)
	}
	if strings.Contains(rig.sink.events[len(rig.sink.events)-1].Payload, "Which measure") {
		t.Error("the question text must not reach telemetry")
	}

	// Not decided: nothing was narrowed.
	pol := decision.NarrowingPolicy()
	rig = newDemoRig(t, func(c *Config, _ *demoRig) {
		c.NonAccountDecisions = map[string]decision.Chain{"datatug-demo": {Policy: &pol, Providers: []decision.Provider{
			usageDecider{name: "jev", ok: false, calls: new(atomic.Int32)},
		}}}
	})
	serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "Which measure?"))
	got = detectionPayloads(t, rig.sink)
	if len(got) != 1 || got[0]["candidates_before"] != float64(2) || got[0]["candidates_after"] != float64(2) {
		t.Fatalf("abstained: %v", got)
	}
}

// errDecider is a provider that always fails with err.
type errDecider struct {
	name string
	err  error
}

func (e errDecider) Name() string { return e.name }
func (e errDecider) Decide(context.Context, decision.Request) (decision.Decision, bool, error) {
	return decision.Decision{}, false, e.err
}

// Whatever kind of failure an engine reports, its text stays out of the response.
func TestDecision_traceHidesEveryKindOfEngineFailureText(t *testing.T) {
	withFirebase(t, "")
	for _, e := range []error{
		fmt.Errorf("typesafe: 401 key sk-SECRETKEY refused: %w", decision.ErrAuth),
		fmt.Errorf("budget SECRET-BUDGET: %w", decision.ErrBudget),
		fmt.Errorf("https://internal.host/SECRETPATH: %w", decision.ErrMisconfigured),
		fmt.Errorf("SECRET-QUOTA: %w", decision.ErrQuota),
		fmt.Errorf("SECRET-UNAVAILABLE: %w", decision.ErrUnavailable),
		fmt.Errorf("SECRET-REJECTED: %w", decision.ErrInvalidRequest),
		errors.New("prompt was: SECRET-PROMPT"),
	} {
		pol := decision.NarrowingPolicy()
		rig := newDemoRig(t, func(c *Config, _ *demoRig) {
			c.NonAccountDecisions = map[string]decision.Chain{"datatug-demo": {Policy: &pol, Providers: []decision.Provider{errDecider{aicloud.ProviderJev, e}}}}
		})
		rr := serve(rig.h.Decision, decisionHTTPRequest("good", "datatug-demo", "q"))
		if strings.Contains(rr.Body.String(), "SECRET") {
			t.Errorf("the trace leaks %v: %s", e, rr.Body.String())
		}
	}
}
