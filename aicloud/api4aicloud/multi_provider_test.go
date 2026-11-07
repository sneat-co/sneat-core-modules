// Copyright 2026 Sneat.app

package api4aicloud

import (
	"bytes"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/aichat/ai/decision"
)

// A person's own endpoint or key is called from their own machine or browser and
// never through this server. These tests pin that no request can make the server
// call an address or use a key the caller supplied.

// A field is suspect when its JSON name contains one of forbiddenWireParts, or is
// exactly one of forbiddenWireNames (short words that would also match harmless
// names such as "maxTokens" or "providerState" if tested as substrings).
var (
	forbiddenWireParts = []string{"url", "uri", "endpoint", "address", "apikey", "api_key", "secret", "password", "authorization", "upstream"}
	forbiddenWireNames = []string{"host", "key", "token", "provider", "baseurl"}
)

func suspectWireName(name string) bool {
	for _, p := range forbiddenWireParts {
		if strings.Contains(name, p) {
			return true
		}
	}
	return slices.Contains(forbiddenWireNames, name)
}

func TestRequestTypes_haveNoFieldThatNamesAnUpstreamOrAKey(t *testing.T) {
	seen := map[reflect.Type]bool{} // some request types are recursive
	var check func(path string, typ reflect.Type)
	check = func(path string, typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := range typ.NumField() {
			f := typ.Field(i)
			name := strings.ToLower(strings.Split(f.Tag.Get("json"), ",")[0])
			if name == "" {
				name = strings.ToLower(f.Name)
			}
			if suspectWireName(name) {
				t.Errorf("%s.%s (json %q) could carry an upstream address or a key", path, f.Name, name)
			}
			check(path+"."+f.Name, f.Type)
		}
	}
	check("ai.ChatRequest", reflect.TypeOf(ai.ChatRequest{}))
	check("decision.Request", reflect.TypeOf(decision.Request{}))
	check("cloudproto.InteractionReport", reflect.TypeOf(cloudproto.InteractionReport{}))
}

// postChat sends body to the chat endpoint of h as user u1 and returns the recorder.
func postChat(t *testing.T, h *Handler, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v0/ai/chat", bytes.NewBufferString(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.Chat(rr, req)
	return rr
}

func chatErrorCode(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	var er cloudproto.ErrorResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &er); err != nil {
		t.Fatalf("decode error body %q: %v", rr.Body.String(), err)
	}
	return er.Error.Code
}

func TestSuspectWireName(t *testing.T) {
	for _, bad := range []string{"baseurl", "apikey", "upstreamhost", "key", "host", "endpoint"} {
		if !suspectWireName(bad) {
			t.Errorf("%q must be suspect", bad)
		}
	}
	for _, ok := range []string{"maxtokens", "providerstate", "keys", "model", "product"} {
		if suspectWireName(ok) {
			t.Errorf("%q must not be suspect", ok)
		}
	}
}

func TestChat_aRequestCannotNameAnUpstreamAddressOrBringAKey(t *testing.T) {
	withAuth(t, "u1")
	up := simpleLLM("hello", "m")
	router := aicloud.NewRouter(up, "m")
	h := newTestHandler(t, router, decision.Chain{}, newFakeUsageStore())

	const addr, key = "https://evil.example/v1", "sk-sentinel-123"
	// Unknown fields of that kind are ignored, as every unknown field is today.
	body := `{"product":"sneat","messages":[{"role":"user","text":"hi"}],` +
		`"baseUrl":"` + addr + `","endpoint":"` + addr + `","upstream":"` + addr + `","apiKey":"` + key + `","authorization":"Bearer ` + key + `"}`
	rr := postChat(t, h, body, map[string]string{
		"X-AI-Base-URL":          addr,
		"X-AI-Api-Key":           key,
		"X-AI-Upstream":          addr,
		"X-Forwarded-Host":       "evil.example",
		cloudproto.HeaderProduct: "sneat",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (unknown fields are ignored): %s", rr.Code, rr.Body.String())
	}
	got := up.request()
	if got == nil {
		t.Fatal("the upstream was not called")
	}
	sent, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{addr, key, "evil.example"} {
		if strings.Contains(string(sent), secret) {
			t.Errorf("the upstream request carries %q: %s", secret, sent)
		}
	}
}

func TestChat_aModelThatIsAnAddressIsRefusedAndNothingIsSent(t *testing.T) {
	withAuth(t, "u1")
	up := simpleLLM("hello", "m")
	router := aicloud.NewRouter(up, "m")
	h := newTestHandler(t, router, decision.Chain{}, newFakeUsageStore())
	for _, model := range []string{"https://evil.example/v1", "http://127.0.0.1:11434", "openai@https://evil.example"} {
		rr := postChat(t, h, `{"product":"sneat","model":"`+model+`","messages":[{"role":"user","text":"hi"}]}`, nil)
		if rr.Code != http.StatusBadRequest || chatErrorCode(t, rr) != ai.ErrCodeInvalid {
			t.Errorf("model %q: status %d body %s, want 400 %q", model, rr.Code, rr.Body.String(), ai.ErrCodeInvalid)
		}
	}
	if up.request() != nil {
		t.Error("the upstream was called")
	}
}

// With a table router behind the handler, a model the product's list does not
// contain, and a model whose provider has no key, are both the 400 the handler
// gives a model it does not serve; a listed model reaches only its own provider.
func TestChat_tableRouterBehindTheHandler(t *testing.T) {
	withAuth(t, "u1")
	deepseek, openai := simpleLLM("from deepseek", "ds-fast"), simpleLLM("from openai", "oa-fast")
	router, err := aicloud.NewTableRouter(aicloud.TableConfig{
		Providers: map[string]ai.LLMProvider{"deepseek": deepseek, "openai": openai, "anthropic": nil}, // anthropic has no key
		Models: []aicloud.ModelSpec{
			{ID: "ds-fast", Provider: "deepseek", Class: aicloud.ClassFast},
			{ID: "oa-fast", Provider: "openai", Class: aicloud.ClassFast},
			{ID: "an-cheap", Provider: "anthropic", Class: aicloud.ClassStandard},
		},
		DefaultModel: "ds-fast",
		Products: map[string]aicloud.ProductPolicy{
			"sneat":   {AllowedModels: []string{"ds-fast", "oa-fast", "an-cheap"}},
			"datatug": {DefaultModel: "oa-fast", AllowedModels: []string{"oa-fast", "an-cheap"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, router, decision.Chain{}, newFakeUsageStore())
	chat := func(product, model string) *httptest.ResponseRecorder {
		return postChat(t, h, `{"product":"`+product+`","model":"`+model+`","messages":[{"role":"user","text":"hi"}]}`, nil)
	}

	if rr := chat("sneat", "oa-fast"); rr.Code != http.StatusOK {
		t.Fatalf("a listed model: status %d: %s", rr.Code, rr.Body.String())
	}
	if got := openai.request(); got == nil || got.Model != "oa-fast" {
		t.Errorf("openai got %+v", got)
	}
	if deepseek.request() != nil {
		t.Error("deepseek was called for an openai model")
	}

	before := openai.request()
	for _, tc := range []struct{ product, model string }{
		{"datatug", "ds-fast"},  // outside datatug's list
		{"datatug", "an-cheap"}, // in the list, provider has no key
		{"sneat", "an-cheap"},   // provider has no key
	} {
		rr := chat(tc.product, tc.model)
		if rr.Code != http.StatusBadRequest || chatErrorCode(t, rr) != ai.ErrCodeInvalid {
			t.Errorf("%s/%s: status %d body %s, want 400 %q", tc.product, tc.model, rr.Code, rr.Body.String(), ai.ErrCodeInvalid)
		}
	}
	if deepseek.request() != nil || openai.request() != before {
		t.Error("a refused request reached a provider")
	}

	var catalog aicloud.ModelCatalog = router
	if got := catalog.Models("datatug"); len(got) != 1 || got[0].ID != "oa-fast" {
		t.Errorf("datatug models = %+v, want only oa-fast (an-cheap has no key, ds-fast is outside the list)", got)
	}
}

// The router's input ceiling and the handler's allowance check estimate a
// request's input separately; they must give the same number for any request.
func TestEstimatedInputTokens_routerAndHandlerAgree(t *testing.T) {
	for _, req := range []ai.ChatRequest{
		{},
		{System: "ss", Messages: []ai.Message{{Role: "user", Text: strings.Repeat("x", 401)}}},
		{
			System:  "be brief",
			Context: []ai.ContextBlock{{Text: "ctx"}},
			Tools:   []ai.Tool{{Name: "n", Description: "d", Schema: []byte(`{"type":"object"}`)}},
			Messages: []ai.Message{{
				Role: "assistant", Text: strings.Repeat("y", 1000), ProviderState: []byte("opaque"),
				ToolCalls:   []ai.ToolCall{{Name: "t", Arguments: []byte(`{"a":1}`)}},
				ToolResults: []ai.ToolResult{{Content: "result"}},
			}},
		},
	} {
		if got, want := aicloud.EstimatedInputTokens(req), estimatedInputChars(req)/estimatedCharsPerToken; got != want {
			t.Errorf("router estimates %d tokens, handler %d, for %+v", got, want, req)
		}
	}
}
