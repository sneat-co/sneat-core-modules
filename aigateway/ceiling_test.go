package aigateway

import (
	"errors"
	"math"
	"reflect"
	"testing"
)

func boundedFixture(t *testing.T, provider ProviderID) (Request, TariffSnapshot) {
	t.Helper()
	model := "deepseek-flash"
	if provider == ProviderAnthropic {
		model = "claude-haiku-4-5-20251001"
	}
	s, e := LookupTariff(provider, model, TextMessagesOneDispatchV1)
	if e != nil {
		t.Fatal(e)
	}
	return Request{Model: model, System: "system", Messages: []Message{{Role: RoleUser, Text: "hello"}}, MaxTokens: 2048}, s
}

func TestConservativeRequestPeaks(t *testing.T) {
	for _, test := range []struct {
		provider ProviderID
		peak     int64
	}{{ProviderDeepSeek, 317031}, {ProviderAnthropic, 419840}} {
		t.Run(string(test.provider), func(t *testing.T) {
			req, s := boundedFixture(t, test.provider)
			c, e := BuildRequestCeiling(req, s)
			if e != nil || c.PeakMicroUSD != test.peak || c.Basis != CeilingBasis || c.Version != 1 || len(c.RequestDigest) != 64 {
				t.Fatalf("ceiling=%+v err=%v", c, e)
			}
			// A legal worst-case cache partition cannot cost more than the frozen peak.
			u := Usage{InputTokens: c.InputUpperTokens, OutputTokens: c.OutputUpperTokens}
			if test.provider == ProviderAnthropic {
				u.CacheWriteInputTokens = u.InputTokens
			}
			est, e := EstimateUsageAtTariff(s, u, true, CacheWriteBreakdown{})
			if e != nil || est.Cost.MicroUSD != c.PeakMicroUSD || est.Cost.Kind != CostEstimate {
				t.Fatalf("estimate=%+v err=%v", est, e)
			}
			req.MaxTokens = int(s.MaxOutputUpperTokens)
			if _, e = BuildRequestCeiling(req, s); e != nil {
				t.Fatal(e)
			}
		})
	}
}

func TestCeilingRejectsUnknownAndUnadoptedRequests(t *testing.T) {
	for _, choice := range []struct {
		provider       ProviderID
		model, profile string
	}{
		{"other", "deepseek-flash", TextMessagesOneDispatchV1},
		{ProviderDeepSeek, "deepseek-v4-flash", TextMessagesOneDispatchV1},
		{ProviderAnthropic, "claude-haiku-4-5", TextMessagesOneDispatchV1},
		{ProviderAnthropic, "claude-haiku-4-5-20251001", "batch"},
	} {
		if _, e := LookupTariff(choice.provider, choice.model, choice.profile); !errors.Is(e, ErrUnknownTariff) {
			t.Fatal(choice, e)
		}
	}
	req, s := boundedFixture(t, ProviderDeepSeek)
	for _, mutate := range []func(*Request){
		func(r *Request) { r.Model = "" }, func(r *Request) { r.Model = "deepseek-v4-pro" },
		func(r *Request) { r.MaxTokens = 0 }, func(r *Request) { r.MaxTokens = -1 },
		func(r *Request) { r.MaxTokens = int(s.MaxOutputUpperTokens) + 1 }, func(r *Request) { r.Messages = nil },
		func(r *Request) { r.Messages = []Message{{Role: "system", Text: "bad"}} },
	} {
		r := req
		mutate(&r)
		c, e := BuildRequestCeiling(r, s)
		if !errors.Is(e, ErrUnsupportedRequest) || c.PeakMicroUSD != 0 {
			t.Fatalf("%+v %v", c, e)
		}
	}
	// Arbitrary caller DTOs cannot reduce a rate, envelope or authorization profile.
	for i := 0; i < reflect.TypeOf(s).NumField(); i++ {
		bad := s
		f := reflect.ValueOf(&bad).Elem().Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString(f.String() + "tampered")
		case reflect.Int64:
			f.SetInt(f.Int() + 1)
		default:
			t.Fatal(f.Kind())
		}
		if _, e := BuildRequestCeiling(req, bad); e == nil {
			t.Fatalf("accepted tampered %s", reflect.TypeOf(s).Field(i).Name)
		}
		est, e := EstimateUsageAtTariff(bad, Usage{}, true, CacheWriteBreakdown{})
		if !errors.Is(e, ErrSnapshotMismatch) || est.Cost.Kind != CostUnknown {
			t.Fatalf("tampered history %d: %+v %v", i, est, e)
		}
	}
	// The lookup copy itself has no mutable slices/maps that can edit the registry.
	s.InputMicroUSDPerMTok = 0
	_, again := boundedFixture(t, ProviderDeepSeek)
	if again.InputMicroUSDPerMTok != 300000 {
		t.Fatal(again)
	}
}

func TestHistoricalTariffSurvivesRetirementAndReplacement(t *testing.T) {
	req, old := boundedFixture(t, ProviderDeepSeek)
	next := old
	next.Revision = "future-price"
	next.InputMicroUSDPerMTok = 600000
	archive := []tariffRecord{{snapshot: old, retired: true}, {snapshot: next}}
	if _, e := buildRequestCeiling(archive, req, old); !errors.Is(e, ErrSnapshotMismatch) {
		t.Fatal(e)
	}
	if _, e := buildRequestCeiling(archive, req, next); e != nil {
		t.Fatal(e)
	}
	// Historical usage uses the persisted original rate, NOT the new admission one.
	est, e := estimateUsageAtTariff(archive, old, Usage{InputTokens: 1000000}, true, CacheWriteBreakdown{})
	if e != nil || est.Cost.MicroUSD != 300000 || est.Cost.TariffRevision != old.Revision {
		t.Fatal(est, e)
	}
	archive[1].retired = true
	if _, e = buildRequestCeiling(archive, req, next); !errors.Is(e, ErrRetiredTariff) {
		t.Fatal(e)
	}
	est, e = estimateUsageAtTariff(archive, next, Usage{InputTokens: 1000000}, true, CacheWriteBreakdown{})
	if e != nil || est.Cost.MicroUSD != 600000 {
		t.Fatal(est, e)
	}
	// An unknown revision cannot become trusted merely by claiming historical use.
	invented := old
	invented.Revision = "invented"
	if _, e = estimateUsageAtTariff(archive, invented, Usage{}, true, CacheWriteBreakdown{}); !errors.Is(e, ErrSnapshotMismatch) {
		t.Fatal(e)
	}
}

func TestCeilingDigestBindsAdoptedRequest(t *testing.T) {
	req, s := boundedFixture(t, ProviderDeepSeek)
	base, e := BuildRequestCeiling(req, s)
	if e != nil {
		t.Fatal(e)
	}
	// Exercise every current scalar request field, plus messages and all resource
	// linkage fields. New field kinds fail this guard rather than silently skipping.
	typ := reflect.TypeOf(req)
	for i := 0; i < typ.NumField(); i++ {
		r := req
		r.Messages = append([]Message(nil), req.Messages...)
		field := reflect.ValueOf(&r).Elem().Field(i)
		switch field.Kind() {
		case reflect.String:
			if typ.Field(i).Name == "Model" {
				continue
			}
			field.SetString("changed")
		case reflect.Int:
			field.SetInt(field.Int() + 1)
		case reflect.Slice:
			r.Messages[0].Text = "changed"
		case reflect.Struct:
			for j := 0; j < field.NumField(); j++ {
				rr := req
				reflect.ValueOf(&rr).Elem().Field(i).Field(j).SetString("different-attribution")
				c, e := BuildRequestCeiling(rr, s)
				if e != nil || c.RequestDigest == base.RequestDigest {
					t.Fatalf("unbound %s.%s %v", typ.Field(i).Name, field.Type().Field(j).Name, e)
				}
			}
			continue
		default:
			t.Fatalf("new untested request field %s", typ.Field(i).Name)
		}
		c, e := BuildRequestCeiling(r, s)
		if e != nil || c.RequestDigest == base.RequestDigest {
			t.Fatalf("unbound %s %v", typ.Field(i).Name, e)
		}
	}
	r := req
	r.Messages = []Message{{Role: RoleAssistant, Text: "hello"}}
	c, e := BuildRequestCeiling(r, s)
	if e != nil || c.RequestDigest == base.RequestDigest {
		t.Fatal("role not bound", e)
	}
	r.Messages = []Message{{Role: RoleUser, Text: "hello"}, {Role: RoleAssistant, Text: "hello"}}
	c, e = BuildRequestCeiling(r, s)
	if e != nil || c.RequestDigest == base.RequestDigest {
		t.Fatal("history not bound", e)
	}
	// Another registered model/provider/profile snapshot changes the digest too.
	r, other := boundedFixture(t, ProviderAnthropic)
	c, e = BuildRequestCeiling(r, other)
	if e != nil || c.RequestDigest == base.RequestDigest {
		t.Fatal("choice not bound", e)
	}
	again, e := BuildRequestCeiling(req, s)
	if e != nil || again != base {
		t.Fatal("non-deterministic", e)
	}
}

func TestCacheUsageReconciliation(t *testing.T) {
	_, s := boundedFixture(t, ProviderAnthropic)
	u := Usage{InputTokens: 1000000, CacheReadInputTokens: 100000, CacheWriteInputTokens: 300000, OutputTokens: 1000}
	// 600k uncached +100k read +100k5m write +200k1h write +1k output.
	est, e := EstimateUsageAtTariff(s, u, true, CacheWriteBreakdown{true, 100000, 200000})
	if e != nil || est.Cost.MicroUSD != 1140000 || est.Basis != UsageTariffEstimate {
		t.Fatal(est, e)
	}
	est, e = EstimateUsageAtTariff(s, u, true, CacheWriteBreakdown{})
	if e != nil || est.Cost.MicroUSD != 1215000 || est.Basis != UsageCacheUpperBound {
		t.Fatal(est, e)
	}
	est, e = EstimateUsageAtTariff(s, Usage{}, true, CacheWriteBreakdown{Known: true})
	if e != nil || est.Cost.Kind != CostEstimate || est.Cost.MicroUSD != 0 {
		t.Fatal(est, e)
	}
	// Known explicit zero is distinct from absent aggregate usage.
	est, e = EstimateUsageAtTariff(s, Usage{}, false, CacheWriteBreakdown{})
	if !errors.Is(e, ErrInvalidUsage) || est.Cost.Kind != CostUnknown {
		t.Fatal(est, e)
	}
	for _, bad := range []struct {
		u Usage
		b CacheWriteBreakdown
	}{
		{Usage{InputTokens: -1}, CacheWriteBreakdown{}}, {Usage{OutputTokens: -1}, CacheWriteBreakdown{}},
		{Usage{CacheReadInputTokens: -1}, CacheWriteBreakdown{}}, {Usage{CacheWriteInputTokens: -1}, CacheWriteBreakdown{}},
		{Usage{InputTokens: 5, CacheReadInputTokens: 6}, CacheWriteBreakdown{}},
		{Usage{InputTokens: 5, CacheReadInputTokens: 3, CacheWriteInputTokens: 3}, CacheWriteBreakdown{}},
		{u, CacheWriteBreakdown{true, -1, 0}}, {u, CacheWriteBreakdown{true, 0, -1}},
		{u, CacheWriteBreakdown{false, 1, 0}}, {u, CacheWriteBreakdown{true, 300001, 0}},
		{u, CacheWriteBreakdown{true, 0, 300001}},
		{Usage{InputTokens: math.MaxInt64, CacheWriteInputTokens: math.MaxInt64}, CacheWriteBreakdown{true, math.MaxInt64, math.MaxInt64}},
	} {
		est, e = EstimateUsageAtTariff(s, bad.u, true, bad.b)
		if !errors.Is(e, ErrInvalidUsage) || est.Cost.Kind != CostUnknown {
			t.Fatalf("accepted %+v: %+v %v", bad, est, e)
		}
	}
	_, ds := boundedFixture(t, ProviderDeepSeek)
	if _, e = EstimateUsageAtTariff(ds, Usage{InputTokens: 1, CacheWriteInputTokens: 1}, true, CacheWriteBreakdown{}); !errors.Is(e, ErrInvalidUsage) {
		t.Fatal(e)
	}
	est, e = EstimateUsageAtTariff(ds, Usage{InputTokens: 1000000, CacheReadInputTokens: 1000000, OutputTokens: 1}, true, CacheWriteBreakdown{})
	if e != nil || est.Cost.MicroUSD != 6002 {
		t.Fatal(est, e)
	}
}

func TestCeilingCheckedRoundingAndOverflow(t *testing.T) {
	for _, test := range []struct {
		parts  []tokenRate
		amount int64
		err    error
	}{
		{[]tokenRate{{1, 1}, {1, 1}}, 1, nil}, // round once, not each component
		{[]tokenRate{{1, 500000}, {1, 500000}}, 1, nil},
		{[]tokenRate{{1000000, math.MaxInt64}}, math.MaxInt64, nil},
		{[]tokenRate{{1000000, math.MaxInt64}, {1, 1}}, 0, ErrCeilingOverflow},
		{[]tokenRate{{math.MaxInt64, math.MaxInt64}}, 0, ErrCeilingOverflow},
		{[]tokenRate{{-1, 1}}, 0, ErrInvalidUsage}, {[]tokenRate{{1, -1}}, 0, ErrInvalidUsage},
	} {
		got, e := priceParts(test.parts...)
		if got != test.amount || !errors.Is(e, test.err) {
			t.Fatalf("%+v => %d %v", test.parts, got, e)
		}
	}
	_, s := boundedFixture(t, ProviderAnthropic)
	est, e := EstimateUsageAtTariff(s, Usage{InputTokens: math.MaxInt64, OutputTokens: math.MaxInt64}, true, CacheWriteBreakdown{})
	if !errors.Is(e, ErrCeilingOverflow) || est.Cost.Kind != CostUnknown {
		t.Fatal(est, e)
	}
	// Factual over-bound usage is priced honestly; no clamping to the reservation.
	req, s := boundedFixture(t, ProviderDeepSeek)
	c, e := BuildRequestCeiling(req, s)
	if e != nil {
		t.Fatal(e)
	}
	est, e = EstimateUsageAtTariff(s, Usage{InputTokens: c.InputUpperTokens * 2, OutputTokens: c.OutputUpperTokens * 2}, true, CacheWriteBreakdown{})
	if e != nil || est.Cost.MicroUSD <= c.PeakMicroUSD {
		t.Fatal(est, e)
	}
}

func TestModelIdentityAndConservativeDispatchZero(t *testing.T) {
	_, s := boundedFixture(t, ProviderDeepSeek)
	for _, test := range []struct {
		model string
		want  ModelIdentityEvidence
		err   error
	}{
		{s.RequestModel, ModelIdentityAliasOnly, nil}, {s.ModelFamilyRevision, ModelIdentityPinned, nil},
		{"DeepSeek-V4.2-Flash", "", ErrModelIdentityMismatch}, {"", "", ErrModelIdentityMismatch},
	} {
		got, e := MatchServedModel(s, test.model)
		if got != test.want || !errors.Is(e, test.err) {
			t.Fatal(got, e)
		}
	}
	s.Revision = "forged"
	if _, e := MatchServedModel(s, "deepseek-flash"); !errors.Is(e, ErrSnapshotMismatch) {
		t.Fatal(e)
	}
	var evidence DispatchEvidence
	if evidence != DispatchUnknown || evidence == DispatchNotDispatched {
		t.Fatal(evidence)
	}
}

func TestBuildCeilingOverflowCannotAdmit(t *testing.T) {
	req, s := boundedFixture(t, ProviderDeepSeek)
	// Defensive arithmetic remains checked even for a future registered tariff
	// too large to fit its context envelope. No global registry mutation.
	s.Revision = "future-overflow"
	s.ContextInputUpperTokens = math.MaxInt64
	s.InputMicroUSDPerMTok = math.MaxInt64
	c, e := buildRequestCeiling([]tariffRecord{{snapshot: s}}, req, s)
	if !errors.Is(e, ErrCeilingOverflow) || c != (RequestCeiling{}) {
		t.Fatal(c, e)
	}
}
