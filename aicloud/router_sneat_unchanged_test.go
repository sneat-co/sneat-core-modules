// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/strongo/aichat/ai"
)

// This file pins what the router does for a product that has no per-product
// settings (the Sneat product), before and after the model table existed. The
// table form with one provider and nothing per product must behave exactly as
// the plain NewRouter form when the table's list for the product is the legacy
// allowlist; both are run through the same assertions. A product with no list
// at all may name its default only (router_table_test.go).

// routerUnderTest is the common surface of both construction forms.
type routerUnderTest struct {
	name  string
	build func(t *testing.T, up ai.LLMProvider) *Router
}

func legacyAndTableForms() []routerUnderTest {
	return []routerUnderTest{
		{"NewRouter", func(_ *testing.T, up ai.LLMProvider) *Router {
			return NewRouter(up, "default-model", "opus-1", "sonnet-1")
		}},
		{"NewTableRouter, one provider, a list and nothing else per product", func(t *testing.T, up ai.LLMProvider) *Router {
			r, err := NewTableRouter(TableConfig{
				Providers: map[string]ai.LLMProvider{"only": up},
				Models: []ModelSpec{
					{ID: "default-model", Provider: "only", Class: ClassFast},
					{ID: "opus-1", Provider: "only", Class: ClassFast},
					{ID: "sonnet-1", Provider: "only", Class: ClassFast},
				},
				DefaultModel: "default-model",
				// a product names its list: the legacy allowlist of the host today
				Products: map[string]ProductPolicy{"sneat": {AllowedModels: []string{"default-model", "opus-1", "sonnet-1"}}},
			})
			if err != nil {
				t.Fatalf("NewTableRouter: %v", err)
			}
			return r
		}},
	}
}

func TestRouter_noProductSettings_requestShapeIsPassedThrough(t *testing.T) {
	for _, form := range legacyAndTableForms() {
		t.Run(form.name, func(t *testing.T) {
			up := &stubUpstream{events: []ai.Event{{Type: ai.EventStarted}, {Type: ai.EventCompleted}}}
			r := form.build(t, up)
			in := ai.ChatRequest{
				Product:       "sneat",
				InteractionID: "i-1",
				Model:         "sonnet-1",
				System:        "be brief",
				Messages:      []ai.Message{{Role: "user", Text: "hello"}},
				MaxTokens:     123456,
				Metadata:      map[string]string{"path": "x"},
			}
			events := drain(r.Stream(context.Background(), in))
			if len(events) != 2 || events[0].Type != ai.EventStarted || events[1].Type != ai.EventCompleted {
				t.Fatalf("events = %+v, want the upstream's two events unchanged", events)
			}
			got := up.gotReq
			if got.Model != "sonnet-1" || got.Product != "sneat" || got.InteractionID != "i-1" ||
				got.System != "be brief" || got.MaxTokens != 123456 || got.Metadata["path"] != "x" ||
				len(got.Messages) != 1 || got.Messages[0].Text != "hello" {
				t.Errorf("upstream got %+v: a product with no settings must be forwarded unchanged (MaxTokens included)", got)
			}
		})
	}
}

func TestRouter_noProductSettings_modelResolution(t *testing.T) {
	cases := []struct {
		name      string
		model     string
		wantModel string // "" means refused before upstream
		wantCode  string
	}{
		{"empty gets the default", "", "default-model", ""},
		{"auto gets the default", ai.ModelAuto, "default-model", ""},
		{"the default by name", "default-model", "default-model", ""},
		{"an allowed model", "opus-1", "opus-1", ""},
		{"an unknown model is refused", "gpt-5", "", ai.ErrCodeInvalid},
		{"an address is refused", "https://example.test/v1", "", ai.ErrCodeInvalid},
	}
	for _, form := range legacyAndTableForms() {
		for _, tc := range cases {
			t.Run(form.name+"/"+tc.name, func(t *testing.T) {
				up := &stubUpstream{events: []ai.Event{{Type: ai.EventCompleted}}}
				r := form.build(t, up)
				events := drain(r.Stream(context.Background(), ai.ChatRequest{Product: "sneat", Model: tc.model}))
				if tc.wantCode == "" {
					if up.streams != 1 || up.gotReq.Model != tc.wantModel {
						t.Fatalf("upstream streams=%d model=%q, want 1 call on %q", up.streams, up.gotReq.Model, tc.wantModel)
					}
					return
				}
				if up.streams != 0 {
					t.Fatalf("upstream called %d times for a refused model", up.streams)
				}
				if len(events) != 1 || events[0].Type != ai.EventError || events[0].Error == nil || events[0].Error.Code != tc.wantCode {
					t.Fatalf("got %+v, want a single %q error event", events, tc.wantCode)
				}
			})
		}
	}
}

func TestRouter_noProductSettings_upstreamErrorsPassThrough(t *testing.T) {
	boom := &ai.Error{Code: ai.ErrCodeUpstream, Message: "provider said no"}
	for _, form := range legacyAndTableForms() {
		t.Run(form.name, func(t *testing.T) {
			r := form.build(t, failingUpstream{err: boom})
			var gotErr error
			for _, err := range r.Stream(context.Background(), ai.ChatRequest{}) {
				gotErr = err
			}
			if !errors.Is(gotErr, boom) {
				t.Errorf("err = %v, want the upstream's own error, and no other model tried", gotErr)
			}
		})
	}
}

// failingUpstream fails every call with err.
type failingUpstream struct{ err error }

func (failingUpstream) Name() string { return "failing" }
func (e failingUpstream) Stream(context.Context, ai.ChatRequest) iter.Seq2[ai.Event, error] {
	return func(yield func(ai.Event, error) bool) {
		yield(ai.Event{Type: ai.EventError}, e.err)
	}
}
