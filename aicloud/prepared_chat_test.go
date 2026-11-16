package aicloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"iter"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/anthropic"
	"github.com/strongo/aichat/ai/openaicompat"
)

func TestPreparedCallRefRejectsIncompleteAndMalformedIdentity(t *testing.T) {
	valid := PreparedCallRef{Version: 1, ProviderID: "provider", ModelID: "model", Protocol: "chat-completions",
		BodySHA256: strings.Repeat("ab", 32), OutputTokenField: "max_tokens", MaxOutputTokens: 10, WireRevision: 1}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	anthropicRef := valid
	anthropicRef.Protocol = "anthropic-messages"
	if err := anthropicRef.Validate(); err != nil {
		t.Fatalf("Messages identity refused: %v", err)
	}
	completionRef := valid
	completionRef.OutputTokenField = "max_completion_tokens"
	if err := completionRef.Validate(); err != nil {
		t.Fatalf("historical Chat Completions field refused: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*PreparedCallRef)
	}{
		{"missing provider", func(p *PreparedCallRef) { p.ProviderID = "" }},
		{"uppercase digest", func(p *PreparedCallRef) { p.BodySHA256 = strings.ToUpper(p.BodySHA256) }},
		{"bad hex", func(p *PreparedCallRef) { p.BodySHA256 = strings.Repeat("zz", 32) }},
		{"zero digest", func(p *PreparedCallRef) { p.BodySHA256 = strings.Repeat("0", 64) }},
		{"unknown protocol", func(p *PreparedCallRef) { p.Protocol = "future" }},
		{"crossed field", func(p *PreparedCallRef) {
			p.Protocol = "anthropic-messages"
			p.OutputTokenField = "max_completion_tokens"
		}},
		{"future wire", func(p *PreparedCallRef) { p.WireRevision = 2 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := valid
			tc.change(&p)
			if err := p.Validate(); err == nil {
				t.Fatal("invalid prepared identity accepted")
			}
		})
	}
}

type preparedTransport func(*http.Request) (*http.Response, error)

func (f preparedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type fakePreparedUpstream struct {
	*namedUpstream
	prepared ai.PreparedChatCall
}

type fakeOpaquePrepared struct{ info ai.PreparedChatInfo }

type fakeValuePrepared ai.PreparedChatInfo

func (f fakeValuePrepared) PreparedInfo() ai.PreparedChatInfo { return ai.PreparedChatInfo(f) }
func (fakeValuePrepared) Stream(context.Context) iter.Seq2[ai.Event, error] {
	return func(func(ai.Event, error) bool) {}
}

func (f *fakeOpaquePrepared) PreparedInfo() ai.PreparedChatInfo { return f.info }
func (f *fakeOpaquePrepared) Stream(context.Context) iter.Seq2[ai.Event, error] {
	return func(func(ai.Event, error) bool) {}
}

type nilPreparedSlice []byte
type nilPreparedMap map[string]string
type nilPreparedFunc func()
type nilPreparedChan chan struct{}

func (nilPreparedSlice) PreparedInfo() ai.PreparedChatInfo { panic("nil prepared slice used") }
func (nilPreparedMap) PreparedInfo() ai.PreparedChatInfo   { panic("nil prepared map used") }
func (nilPreparedFunc) PreparedInfo() ai.PreparedChatInfo  { panic("nil prepared func used") }
func (nilPreparedChan) PreparedInfo() ai.PreparedChatInfo  { panic("nil prepared chan used") }
func (nilPreparedSlice) Stream(context.Context) iter.Seq2[ai.Event, error] {
	panic("nil prepared slice used")
}
func (nilPreparedMap) Stream(context.Context) iter.Seq2[ai.Event, error] {
	panic("nil prepared map used")
}
func (nilPreparedFunc) Stream(context.Context) iter.Seq2[ai.Event, error] {
	panic("nil prepared func used")
}
func (nilPreparedChan) Stream(context.Context) iter.Seq2[ai.Event, error] {
	panic("nil prepared chan used")
}

func (f *fakePreparedUpstream) PrepareGuardedChat(ai.ChatRequest) (ai.PreparedChatCall, error) {
	return f.prepared, nil
}

func TestTableRouterPreparedChatFreezesSelectedWireAndOneLease(t *testing.T) {
	var sends atomic.Int32
	var body []byte
	provider := openaicompat.New(openaicompat.Config{
		BaseURL: "https://example.invalid/v1", APIKey: "fake-key", Model: "unused-default",
		OutputTokenField: openaicompat.OutputTokenFieldMaxTokens,
		Guarded:          &openaicompat.GuardedPolicy{MaxOutputTokens: 300, MaxOutboundAttempts: 1},
		HTTPClient: &http.Client{Transport: preparedTransport(func(r *http.Request) (*http.Response, error) {
			sends.Add(1)
			var err error
			body, err = io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			return &http.Response{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("upstream failed")), Request: r}, nil
		})},
	})
	router, err := NewTableRouter(TableConfig{
		Providers:    map[string]ai.LLMProvider{"trusted-deepseek": provider},
		Models:       []ModelSpec{{ID: "selected", Provider: "trusted-deepseek", Class: ClassFast}},
		DefaultModel: "selected",
		Products:     map[string]ProductPolicy{"datatug": {MaxOutputTokens: 150, MaxInputTokens: 1000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	req := ai.ChatRequest{Product: "datatug", Model: ai.ModelAuto, MaxTokens: 250,
		Messages: []ai.Message{{Role: ai.RoleUser, Text: "original question"}}}
	prepared, err := router.PrepareGuardedChat(req)
	if err != nil || sends.Load() != 0 {
		t.Fatalf("prepare err=%v sends=%d", err, sends.Load())
	}
	ref := prepared.Info()
	if ref.ProviderID != "trusted-deepseek" || ref.ModelID != "selected" || ref.MaxOutputTokens != 150 ||
		ref.OutputTokenField != "max_tokens" || ref.Validate() != nil {
		t.Fatalf("prepared identity %+v", ref)
	}
	req.Messages[0].Text = "changed question"
	_, _, _, _ = ai.Collect(prepared.Stream(context.Background()))
	if sends.Load() != 1 || strings.Contains(string(body), "changed question") ||
		!strings.Contains(string(body), "original question") || !strings.Contains(string(body), `"max_tokens":150`) {
		t.Fatalf("send=%d body=%s", sends.Load(), body)
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != ref.BodySHA256 {
		t.Fatalf("prepared digest does not match sent body: %+v", ref)
	}
	_, _, _, _ = ai.Collect(prepared.Stream(context.Background()))
	if sends.Load() != 1 {
		t.Fatalf("replayed prepared object sent %d requests", sends.Load())
	}
}

func TestTableRouterAnthropicPreparedChatFreezesSelectedWireAndOneLease(t *testing.T) {
	const model = "claude-haiku-4-5-20251001"
	var sends atomic.Int32
	var body []byte
	provider := anthropic.New(anthropic.Config{BaseURL: "https://example.invalid/v1", APIKey: "fake",
		Guarded: &anthropic.GuardedPolicy{MaxOutputTokens: 300, MaxOutboundAttempts: 1,
			TextModels: map[string]bool{model: true}},
		HTTPClient: &http.Client{Transport: preparedTransport(func(r *http.Request) (*http.Response, error) {
			sends.Add(1)
			var err error
			body, err = io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			return &http.Response{StatusCode: http.StatusBadGateway, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("upstream failed")), Request: r}, nil
		})},
	})
	router := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"trusted-anthropic": provider},
		Models: []ModelSpec{{ID: model, Provider: "trusted-anthropic", Class: ClassFast}}, DefaultModel: model,
		Products: map[string]ProductPolicy{"datatug": {MaxOutputTokens: 150, MaxInputTokens: 1000}}})
	req := ai.ChatRequest{Product: "datatug", Model: ai.ModelAuto, MaxTokens: 250,
		Messages: []ai.Message{{Role: ai.RoleUser, Text: "original question"}}}
	prepared, err := router.PrepareGuardedChat(req)
	if err != nil || sends.Load() != 0 {
		t.Fatalf("prepare err=%v sends=%d", err, sends.Load())
	}
	ref := prepared.Info()
	if ref.ProviderID != "trusted-anthropic" || ref.ModelID != model || ref.Protocol != "anthropic-messages" ||
		ref.OutputTokenField != "max_tokens" || ref.MaxOutputTokens != 150 || ref.WireRevision != 1 || ref.Validate() != nil {
		t.Fatalf("prepared identity %+v", ref)
	}
	req.Messages[0].Text = "changed question"
	copyOfPrepared := prepared
	_, _, _, _ = ai.Collect(prepared.Stream(context.Background()))
	_, _, _, _ = ai.Collect(copyOfPrepared.Stream(context.Background()))
	if sends.Load() != 1 || strings.Contains(string(body), "changed question") ||
		!strings.Contains(string(body), "original question") || !strings.Contains(string(body), `"max_tokens":150`) {
		t.Fatalf("send=%d body=%s", sends.Load(), body)
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != ref.BodySHA256 {
		t.Fatalf("prepared digest does not match sent body: %+v", ref)
	}
}

func TestRouterPreparedChatClosesLegacyAndUnsupportedRoutes(t *testing.T) {
	legacy := NewRouter(&namedUpstream{name: "generic"}, "selected")
	if _, err := legacy.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", Model: "selected", MaxTokens: 1}); err == nil {
		t.Fatal("legacy route without table provider identity prepared")
	}
	upstream := &namedUpstream{name: "not-guarded"}
	router := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"provider": upstream},
		Models: []ModelSpec{{ID: "selected", Provider: "provider", Class: ClassFast}}, DefaultModel: "selected"})
	if _, err := router.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 1}); err == nil || len(upstream.calls()) != 0 {
		t.Fatalf("unguarded upstream prepared or sent: err=%v calls=%v", err, upstream.calls())
	}
	if _, err := router.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", Model: "unknown", MaxTokens: 1}); err == nil {
		t.Fatal("unknown model prepared")
	}
	provider := openaicompat.New(openaicompat.Config{BaseURL: "https://example.invalid/v1", APIKey: "fake",
		Model: "selected", OutputTokenField: openaicompat.OutputTokenFieldMaxTokens,
		Guarded: &openaicompat.GuardedPolicy{MaxOutputTokens: 100, MaxOutboundAttempts: 1}})
	guarded := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"provider": provider},
		Models: []ModelSpec{{ID: "selected", Provider: "provider", Class: ClassFast}}, DefaultModel: "selected",
		Products: map[string]ProductPolicy{"datatug": {MaxInputTokens: 1}}})
	if _, err := guarded.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10,
		Messages: []ai.Message{{Role: ai.RoleUser, Text: strings.Repeat("word ", 20)}}}); err == nil {
		t.Fatal("over-input-ceiling request prepared")
	}
	if _, err := guarded.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 0}); err == nil {
		t.Fatal("unbounded output request prepared")
	}
	returned := &fakePreparedUpstream{namedUpstream: &namedUpstream{name: "fake"}}
	malformed := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"provider": returned},
		Models: []ModelSpec{{ID: "selected", Provider: "provider", Class: ClassFast}}, DefaultModel: "selected"})
	if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
		t.Fatal("nil prepared object accepted")
	}
	returned.prepared = &openaicompat.PreparedChat{}
	if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
		t.Fatal("zero-value prepared object accepted")
	}
	var typedNil *openaicompat.PreparedChat
	returned.prepared = typedNil
	if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
		t.Fatal("typed-nil prepared object accepted")
	}
	for name, candidate := range map[string]ai.PreparedChatCall{
		"slice": nilPreparedSlice(nil), "map": nilPreparedMap(nil),
		"func": nilPreparedFunc(nil), "chan": nilPreparedChan(nil),
	} {
		t.Run("typed nil "+name, func(t *testing.T) {
			returned.prepared = candidate
			if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
				t.Fatal("typed-nil prepared object accepted")
			}
		})
	}
	validInfo := ai.PreparedChatInfo{WireRevision: 1, Protocol: "chat-completions", Model: "selected",
		BodySHA256: sha256.Sum256([]byte("body")), OutputTokenField: "max_tokens", MaxOutputTokens: 10}
	returned.prepared = fakeValuePrepared(validInfo)
	if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err != nil {
		t.Fatalf("non-nil-able value implementation refused: %v", err)
	}
	for name, change := range map[string]func(*ai.PreparedChatInfo){
		"wrong model":      func(info *ai.PreparedChatInfo) { info.Model = "other" },
		"wrong cap":        func(info *ai.PreparedChatInfo) { info.MaxOutputTokens = 11 },
		"invalid protocol": func(info *ai.PreparedChatInfo) { info.Protocol = "future" },
		"crossed field": func(info *ai.PreparedChatInfo) {
			info.Protocol = "anthropic-messages"
			info.OutputTokenField = "max_completion_tokens"
		},
	} {
		t.Run(name, func(t *testing.T) {
			info := validInfo
			change(&info)
			returned.prepared = &fakeOpaquePrepared{info: info}
			if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
				t.Fatal("malformed prepared info accepted")
			}
		})
	}
	// A table route normally always has a provider name. Retain this check
	// because a malformed or future route source must fail before admission.
	malformed.table.byID["selected"] = ModelSpec{ID: "selected", Provider: ""}
	if _, err := malformed.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10}); err == nil {
		t.Fatal("route without trusted provider identity accepted")
	}
}

func TestAnthropicGuardedUnsupportedFeatureRefusesBeforeSend(t *testing.T) {
	const model = "claude-haiku-4-5-20251001"
	var sends atomic.Int32
	provider := anthropic.New(anthropic.Config{BaseURL: "https://example.invalid/v1", APIKey: "fake",
		Guarded: &anthropic.GuardedPolicy{MaxOutputTokens: 100, MaxOutboundAttempts: 1, TextModels: map[string]bool{model: true}},
		HTTPClient: &http.Client{Transport: preparedTransport(func(*http.Request) (*http.Response, error) {
			sends.Add(1)
			return nil, nil
		})}})
	router := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"anthropic": provider},
		Models: []ModelSpec{{ID: model, Provider: "anthropic", Class: ClassFast}}, DefaultModel: model})
	req := ai.ChatRequest{Product: "datatug", MaxTokens: 10,
		Messages: []ai.Message{{Role: ai.RoleUser, Text: "hello"}}, Reasoning: "high"}
	if _, err := router.PrepareGuardedChat(req); err == nil || sends.Load() != 0 {
		t.Fatalf("unsupported feature prepared or sent: err=%v sends=%d", err, sends.Load())
	}
}

func TestPrepareGuardedChatRefusesRouteWithoutProviderIdentity(t *testing.T) {
	returned := &fakePreparedUpstream{namedUpstream: &namedUpstream{name: "fake"}}
	router := mustTable(t, TableConfig{Providers: map[string]ai.LLMProvider{"provider": returned},
		Models: []ModelSpec{{ID: "selected", Provider: "provider", Class: ClassFast}}, DefaultModel: "selected"})
	// The route resolves (an upstream exists under the empty name) yet names no
	// provider, so only the identity check can refuse it.
	router.table.byID["selected"] = ModelSpec{ID: "selected", Provider: ""}
	router.table.providers[""] = returned
	call, err := router.PrepareGuardedChat(ai.ChatRequest{Product: "datatug", MaxTokens: 10})
	if call != nil || err == nil || !strings.Contains(err.Error(), "provider identity is missing") {
		t.Fatalf("call=%v err=%v, want the provider identity refusal", call, err)
	}
}
