package passwordreset

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"firebase.google.com/go/v4/auth"
	"github.com/sneat-co/sneat-go-core/emails"
)

type testLinkGenerator struct {
	settings *auth.ActionCodeSettings
	link     string
	err      error
}

func (g *testLinkGenerator) GeneratePasswordResetLink(_ context.Context, _ string, settings *auth.ActionCodeSettings) (string, error) {
	g.settings = settings
	if g.err != nil {
		return "", g.err
	}
	if g.link != "" {
		return g.link, nil
	}
	q := url.Values{
		"apiKey":      {"test-api-key"},
		"continueUrl": {settings.URL},
		"lang":        {"en"},
		"mode":        {"resetPassword"},
		"oobCode":     {"secret-code"},
	}
	return "https://project.firebaseapp.com/__/auth/action?" + q.Encode(), nil
}

type recordingSender struct {
	emails []emails.Email
	err    error
}

func (s *recordingSender) Send(_ context.Context, email emails.Email) error {
	s.emails = append(s.emails, email)
	return s.err
}

type allowLimiter struct{}

func (allowLimiter) Allow(context.Context, string) (bool, error) { return true, nil }

func TestRequestPasswordResetUsesOriginBrandAndPreservesFirebaseLink(t *testing.T) {
	generator := new(testLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products: []Product{{
			Origin: "https://datatug.app", Brand: "DataTug",
			ActionURL: "https://datatug.app/__/auth/action",
		}},
		LinkGenerator: generator, Sender: sender, Limiter: allowLimiter{},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := registerTestHandler(t, service)
	response := postReset(t, handler, "https://datatug.app", `{"email":"person@example.com","returnUrl":"/account/login?from=reset"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status=%d, body=%s", response.Code, response.Body.String())
	}
	if got, want := generator.settings.URL, "https://datatug.app/account/login?from=reset"; got != want {
		t.Fatalf("continue URL=%q, want %q", got, want)
	}
	if len(sender.emails) != 1 {
		t.Fatalf("sent %d emails, want 1", len(sender.emails))
	}
	email := sender.emails[0]
	from, err := mail.ParseAddress(email.From)
	if err != nil || from.Address != defaultFromEmail || from.Name != "DataTug" || email.To[0] != "person@example.com" {
		t.Fatalf("unexpected email addresses: %+v", email)
	}
	if email.Subject != "Reset your DataTug password" || !strings.Contains(email.Text, "DataTug password") {
		t.Fatalf("email does not use product brand: %+v", email)
	}
	linkStart := strings.Index(email.Text, "https://")
	if linkStart < 0 {
		t.Fatalf("email missing reset link: %q", email.Text)
	}
	link := strings.Fields(email.Text[linkStart:])[0]
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := parsed.Scheme+"://"+parsed.Host+parsed.Path, "https://datatug.app/__/auth/action"; got != want {
		t.Fatalf("reset handler=%q, want %q", got, want)
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("oobCode") != "secret-code" || query.Get("mode") != "resetPassword" || query.Get("apiKey") != "test-api-key" || query.Get("continueUrl") != generator.settings.URL || query.Get("lang") != "en" {
		t.Fatalf("Firebase action query was not preserved: %v", query)
	}
	if !strings.Contains(email.HTML, "https://datatug.app/__/auth/action?") {
		t.Fatalf("HTML email missing app handler link: %q", email.HTML)
	}
}

func TestRequestPasswordResetFallsBackToSharedHandlerAndBrand(t *testing.T) {
	generator := new(testLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products:      []Product{{Origin: "https://incidentius.app"}},
		LinkGenerator: generator, Sender: sender, Limiter: allowLimiter{},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := postReset(t, registerTestHandler(t, service), "https://incidentius.app", `{"email":"person@example.com"}`)
	if response.Code != http.StatusAccepted || len(sender.emails) != 1 {
		t.Fatalf("status=%d sent=%d body=%s", response.Code, len(sender.emails), response.Body.String())
	}
	email := sender.emails[0]
	if email.Subject != "Reset your Sneat.app password" {
		t.Fatalf("fallback brand subject=%q", email.Subject)
	}
	if !strings.Contains(email.Text, defaultSharedActionURL) || generator.settings.URL != "https://incidentius.app/login" {
		t.Fatalf("unexpected fallback link/continue URL: settings=%+v text=%q", generator.settings, email.Text)
	}
}

func TestRequestPasswordResetRejectsUntrustedDestinationsBeforeGenerating(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
		body   string
	}{
		{name: "unknown origin", origin: "https://attacker.example", body: `{"email":"person@example.com"}`},
		{name: "external return URL", origin: "https://datatug.app", body: `{"email":"person@example.com","returnUrl":"https://attacker.example/"}`},
		{name: "protocol relative URL", origin: "https://datatug.app", body: `{"email":"person@example.com","returnUrl":"//attacker.example/"}`},
		{name: "email header injection", origin: "https://datatug.app", body: `{"email":"person@example.com\r\nBcc:attacker@example.com"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			generator := new(testLinkGenerator)
			sender := new(recordingSender)
			service, err := NewService(Config{
				Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}},
				LinkGenerator: generator, Sender: sender, Limiter: allowLimiter{},
			})
			if err != nil {
				t.Fatal(err)
			}
			response := postReset(t, registerTestHandler(t, service), tc.origin, tc.body)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400: %s", response.Code, response.Body.String())
			}
			if generator.settings != nil || len(sender.emails) != 0 {
				t.Fatalf("untrusted request reached dependencies: generated=%v sent=%d", generator.settings != nil, len(sender.emails))
			}
		})
	}
}

func TestRequestPasswordResetDoesNotEnumerateGeneratorOrSenderFailures(t *testing.T) {
	for _, tc := range []struct {
		name         string
		generatorErr error
		senderErr    error
		wantSent     int
	}{
		{name: "unknown account", generatorErr: context.DeadlineExceeded},
		{name: "send failure", senderErr: context.DeadlineExceeded, wantSent: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			generator := &testLinkGenerator{err: tc.generatorErr}
			sender := &recordingSender{err: tc.senderErr}
			service, err := NewService(Config{Products: []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}}, LinkGenerator: generator, Sender: sender, Limiter: allowLimiter{}})
			if err != nil {
				t.Fatal(err)
			}
			response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
			if response.Code != http.StatusAccepted || response.Body.String() != `{"ok":true}` {
				t.Fatalf("response differs: status=%d body=%q", response.Code, response.Body.String())
			}
			if len(sender.emails) != tc.wantSent {
				t.Fatalf("sent %d emails, want %d", len(sender.emails), tc.wantSent)
			}
		})
	}
}

func TestRequestPasswordResetRejectsOversizedOrTrailingJSON(t *testing.T) {
	generator := new(testLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{Products: []Product{{Origin: "https://datatug.app", Brand: "DataTug"}}, LinkGenerator: generator, Sender: sender, Limiter: allowLimiter{}})
	if err != nil {
		t.Fatal(err)
	}
	handler := registerTestHandler(t, service)
	for _, body := range []string{`{"email":"person@example.com"} {}`, `{"email":"` + strings.Repeat("a", maxRequestBodyBytes) + `"}`} {
		response := postReset(t, handler, "https://datatug.app", body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body length %d status=%d, want 400", len(body), response.Code)
		}
	}
}

func TestMemoryLimiterHasBoundedCapacityAndWindow(t *testing.T) {
	limiter := NewMemoryLimiter(1, time.Hour, 1)
	if ok, err := limiter.Allow(context.Background(), "first"); err != nil || !ok {
		t.Fatalf("first request allowed=%v err=%v", ok, err)
	}
	if ok, err := limiter.Allow(context.Background(), "first"); err != nil || ok {
		t.Fatalf("second request allowed=%v err=%v, want limited", ok, err)
	}
	if ok, err := limiter.Allow(context.Background(), "second"); err != nil || ok {
		t.Fatalf("capacity overflow allowed=%v err=%v, want limited", ok, err)
	}
}

func registerTestHandler(t *testing.T, service *Service) http.Handler {
	t.Helper()
	var route http.Handler
	err := RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {
		if method != http.MethodPost {
			t.Fatalf("registered route %s %s", method, path)
		}
		if path == RequestPasswordResetPath {
			route = handler
		}
	}, service)
	if err != nil {
		t.Fatal(err)
	}
	return route
}

func postReset(t *testing.T, handler http.Handler, origin, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, RequestPasswordResetPath, strings.NewReader(body))
	request.Header.Set("Origin", origin)
	request.RemoteAddr = "192.0.2.10:12345"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func TestRequestPasswordResetResponseIsValidJSON(t *testing.T) {
	service, err := NewService(Config{
		Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}},
		LinkGenerator: new(testLinkGenerator), Sender: new(recordingSender), Limiter: allowLimiter{},
	})
	if err != nil {
		t.Fatal(err)
	}
	response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
	var body map[string]bool
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body["ok"] != true {
		t.Fatalf("response JSON=%q err=%v", response.Body.String(), err)
	}
}

type limiterFunc func(context.Context, string) (bool, error)

func (f limiterFunc) Allow(ctx context.Context, key string) (bool, error) { return f(ctx, key) }

func TestNewServiceRejectsInvalidConfiguration(t *testing.T) {
	base := Config{LinkGenerator: new(testLinkGenerator), Sender: new(recordingSender)}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "missing link generator", mutate: func(c *Config) { c.LinkGenerator = nil }},
		{name: "missing sender", mutate: func(c *Config) { c.Sender = nil }},
		{name: "bad shared action URL", mutate: func(c *Config) { c.SharedActionURL = "http://auth.example/__/auth/action" }},
		{name: "bad shared brand", mutate: func(c *Config) { c.SharedBrand = "Bad\nBrand" }},
		{name: "bad From email", mutate: func(c *Config) { c.FromEmail = "reset@example.com\r\nBcc:other@example.com" }},
		{name: "bad product origin", mutate: func(c *Config) { c.Products = []Product{{Origin: "http://app.example", Brand: "App"}} }},
		{name: "bad product brand", mutate: func(c *Config) { c.Products = []Product{{Origin: "https://app.example", Brand: "App\n"}} }},
		{name: "bad product action URL", mutate: func(c *Config) {
			c.Products = []Product{{Origin: "https://app.example", Brand: "App", ActionURL: "https://app.example/reset"}}
		}},
		{name: "bad product continue URL", mutate: func(c *Config) {
			c.Products = []Product{{Origin: "https://app.example", Brand: "App", ContinueURL: "https://other.example/login"}}
		}},
		{name: "duplicate origin", mutate: func(c *Config) {
			c.Products = []Product{{Origin: "https://app.example", Brand: "One"}, {Origin: "https://app.example", Brand: "Two"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			tc.mutate(&config)
			if _, err := NewService(config); err == nil {
				t.Fatal("NewService succeeded, want validation error")
			}
		})
	}
}

func TestRegisterHTTPRoutesRejectsMissingDependencies(t *testing.T) {
	if err := RegisterHTTPRoutes(nil, &Service{}); err == nil {
		t.Fatal("nil route registrar accepted")
	}
	if err := RegisterHTTPRoutes(func(string, string, http.HandlerFunc) {}, nil); err == nil {
		t.Fatal("nil service accepted")
	}
}

func TestRequestPasswordResetRejectsMalformedRequestsAndLimiterFailures(t *testing.T) {
	newService := func(limiter Limiter, trustedIP func(*http.Request) string) (*Service, *testLinkGenerator, *recordingSender) {
		generator := new(testLinkGenerator)
		sender := new(recordingSender)
		service, err := NewService(Config{
			Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}},
			LinkGenerator: generator, Sender: sender, Limiter: limiter, TrustedClientIP: trustedIP,
		})
		if err != nil {
			t.Fatal(err)
		}
		return service, generator, sender
	}
	for _, tc := range []struct {
		name   string
		origin string
		body   string
	}{
		{name: "malformed JSON", origin: "https://datatug.app", body: "{"},
		{name: "invalid email", origin: "https://datatug.app", body: `{"email":"not-an-email"}`},
		{name: "oversized return URL", origin: "https://datatug.app", body: `{"email":"person@example.com","returnUrl":"/` + strings.Repeat("x", maxReturnURLBytes) + `"}`},
		{name: "missing origin", body: `{"email":"person@example.com"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, generator, sender := newService(allowLimiter{}, nil)
			response := postReset(t, registerTestHandler(t, service), tc.origin, tc.body)
			if response.Code != http.StatusBadRequest || generator.settings != nil || len(sender.emails) != 0 {
				t.Fatalf("status=%d generated=%v sent=%d", response.Code, generator.settings != nil, len(sender.emails))
			}
		})
	}
	t.Run("method not allowed", func(t *testing.T) {
		service, _, _ := newService(allowLimiter{}, nil)
		req := httptest.NewRequest(http.MethodGet, RequestPasswordResetPath, nil)
		recorder := httptest.NewRecorder()
		registerTestHandler(t, service).ServeHTTP(recorder, req)
		if recorder.Code != http.StatusMethodNotAllowed || recorder.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("status=%d Allow=%q", recorder.Code, recorder.Header().Get("Allow"))
		}
	})
	t.Run("email limiter denies", func(t *testing.T) {
		service, generator, sender := newService(limiterFunc(func(context.Context, string) (bool, error) { return false, nil }), nil)
		response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
		if response.Code != http.StatusAccepted || generator.settings != nil || len(sender.emails) != 0 {
			t.Fatalf("status=%d generated=%v sent=%d", response.Code, generator.settings != nil, len(sender.emails))
		}
	})
	t.Run("limiter failure fails closed", func(t *testing.T) {
		service, generator, sender := newService(limiterFunc(func(context.Context, string) (bool, error) { return true, errors.New("unavailable") }), nil)
		response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
		if response.Code != http.StatusAccepted || generator.settings != nil || len(sender.emails) != 0 {
			t.Fatalf("status=%d generated=%v sent=%d", response.Code, generator.settings != nil, len(sender.emails))
		}
	})
	t.Run("trusted IP limiter denies", func(t *testing.T) {
		calls := 0
		limiter := limiterFunc(func(_ context.Context, key string) (bool, error) {
			calls++
			if !strings.HasPrefix(key, "ip:") {
				t.Fatalf("limited IP reached email budget: %q", key)
			}
			return false, nil
		})
		service, generator, sender := newService(limiter, func(*http.Request) string { return "203.0.113.9" })
		response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
		if response.Code != http.StatusAccepted || calls != 1 || generator.settings != nil || len(sender.emails) != 0 {
			t.Fatalf("status=%d calls=%d generated=%v sent=%d", response.Code, calls, generator.settings != nil, len(sender.emails))
		}
	})
}

func TestURLAndEmailValidatorsRejectUnsafeValues(t *testing.T) {
	for _, value := range []string{"", "a\r@b.example", "a b@example.com", "Name <a@example.com>", strings.Repeat("a", maxEmailBytes+1) + "@example.com"} {
		if _, err := parseEmail(value); err == nil {
			t.Errorf("parseEmail(%q) succeeded", value)
		}
	}
	for _, value := range []string{"", "https://user@app.example", "https://app.example/path", "https://app.example/?q=1", "http://app.example", "not a url", strings.Repeat("x", 513)} {
		if _, err := parseOrigin(value); err == nil {
			t.Errorf("parseOrigin(%q) succeeded", value)
		}
	}
	if got, err := parseOrigin("http://localhost:8080"); err != nil || got != "http://localhost:8080" {
		t.Fatalf("local origin=%q err=%v", got, err)
	}
	for _, value := range []string{"https://user@datatug.app/login", "https://other.app/login", "https://datatug.app/login#fragment", "//other.app/login", "relative/path", "https://datatug.app/%zz"} {
		if _, err := validateContinueURL(value, "https://datatug.app"); err == nil {
			t.Errorf("validateContinueURL(%q) succeeded", value)
		}
	}
	for _, value := range []string{"", "https://auth.example/reset", "https://user@app.example/__/auth/action", "https://app.example/__/auth/action?q=1", "https://app.example/__/auth/action#fragment", "https://app.example/%zz"} {
		if _, err := parseActionURL(value); err == nil {
			t.Errorf("parseActionURL(%q) succeeded", value)
		}
	}
}

func TestRewriteActionLinkRejectsUntrustedOrIncompleteLinks(t *testing.T) {
	action, err := parseActionURL("https://datatug.app/__/auth/action")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"not a URL", "http://remote.example/action?mode=resetPassword&oobCode=code&continueUrl=https%3A%2F%2Fdatatug.app%2Flogin",
		"https://user@remote.example/action?mode=resetPassword&oobCode=code&continueUrl=https%3A%2F%2Fdatatug.app%2Flogin",
		"https://remote.example/action#fragment", "https://remote.example/action?mode=%zz",
		"https://remote.example/action?mode=verifyEmail&oobCode=code&continueUrl=https%3A%2F%2Fdatatug.app%2Flogin",
		"https://remote.example/action?mode=resetPassword&continueUrl=https%3A%2F%2Fdatatug.app%2Flogin",
		"https://remote.example/action?mode=resetPassword&oobCode=code&continueUrl=https%3A%2F%2Fother.app%2Flogin",
	} {
		if _, err := rewriteActionLink(raw, action, "resetPassword", "https://datatug.app/login"); err == nil {
			t.Errorf("rewriteActionLink(%q) succeeded", raw)
		}
	}
	local := "http://localhost:9099/action?mode=resetPassword&oobCode=code&continueUrl=https%3A%2F%2Fdatatug.app%2Flogin"
	if _, err := rewriteActionLink(local, action, "resetPassword", "https://datatug.app/login"); err != nil {
		t.Fatalf("local emulator link rejected: %v", err)
	}
}

func TestMemoryLimiterExpiresEntriesAndUsesSafeDefaults(t *testing.T) {
	limiter := NewMemoryLimiter(0, 0, 0)
	if limiter.max != 5 || limiter.window != time.Hour || limiter.capacity != 10000 {
		t.Fatalf("unsafe defaults: %+v", limiter)
	}
	limiter = NewMemoryLimiter(1, time.Hour, 1)
	limiter.entries["expired"] = limitEntry{count: 1, start: time.Now().Add(-2 * time.Hour)}
	if allowed, err := limiter.Allow(context.Background(), "new"); err != nil || !allowed {
		t.Fatalf("expired capacity was not reclaimed: allowed=%v err=%v", allowed, err)
	}
	limiter.entries["new"] = limitEntry{count: 1, start: time.Now().Add(-2 * time.Hour)}
	if allowed, err := limiter.Allow(context.Background(), "new"); err != nil || !allowed {
		t.Fatalf("expired entry did not reset: allowed=%v err=%v", allowed, err)
	}
}

func TestIPKeyHandlesPortsAndMalformedValues(t *testing.T) {
	if got := ipKey("192.0.2.4:123"); got != "ip:192.0.2.4" {
		t.Fatalf("ipKey with port=%q", got)
	}
	if got := ipKey("not-an-ip"); got != "ip:not-an-ip" {
		t.Fatalf("ipKey malformed=%q", got)
	}
	if got := ipKey(strings.Repeat("x", 129)); got != "ip:invalid" {
		t.Fatalf("ipKey oversized=%q", got)
	}
}

type fakeFirebaseClient struct {
	url      string
	settings *auth.ActionCodeSettings
	err      error
}

func (c *fakeFirebaseClient) PasswordResetLinkWithSettings(_ context.Context, _ string, settings *auth.ActionCodeSettings) (string, error) {
	c.settings = settings
	return c.url, c.err
}

func (c *fakeFirebaseClient) EmailSignInLink(_ context.Context, _ string, settings *auth.ActionCodeSettings) (string, error) {
	c.settings = settings
	return c.url, c.err
}

func TestFirebaseLinkGeneratorDelegatesAndRejectsNil(t *testing.T) {
	if _, err := (*FirebaseLinkGenerator)(nil).GeneratePasswordResetLink(context.Background(), "person@example.com", nil); err == nil {
		t.Fatal("nil generator accepted")
	}
	if _, err := (&FirebaseLinkGenerator{}).GeneratePasswordResetLink(context.Background(), "person@example.com", nil); err == nil {
		t.Fatal("nil Firebase client accepted")
	}
	client := &fakeFirebaseClient{url: "https://firebase.example/action"}
	settings := &auth.ActionCodeSettings{URL: "https://datatug.app/login"}
	got, err := (&FirebaseLinkGenerator{client: client}).GeneratePasswordResetLink(context.Background(), "person@example.com", settings)
	if err != nil || got != client.url || client.settings != settings {
		t.Fatalf("delegation result=%q err=%v settings=%v", got, err, client.settings)
	}
}

func TestFirebaseLinkGeneratorConstructors(t *testing.T) {
	t.Setenv("FIREBASE_AUTH_EMULATOR_HOST", "127.0.0.1:9099")
	t.Setenv("GCLOUD_PROJECT", "demo-password-reset")
	for _, constructor := range []func(context.Context) (*FirebaseLinkGenerator, error){
		NewFirebaseLinkGenerator,
		func(ctx context.Context) (*FirebaseLinkGenerator, error) {
			return NewFirebaseLinkGeneratorWithProject(ctx, "demo-password-reset")
		},
		func(ctx context.Context) (*FirebaseLinkGenerator, error) {
			return NewFirebaseLinkGeneratorWithProject(ctx, "")
		},
	} {
		generator, err := constructor(context.Background())
		if err != nil || generator == nil || generator.client == nil {
			t.Fatalf("Firebase generator constructor failed: generator=%v err=%v", generator != nil, err)
		}
	}
}

func TestSenderFuncDelegates(t *testing.T) {
	want := errors.New("send failed")
	called := false
	sender := SenderFunc(func(context.Context, emails.Email) error { called = true; return want })
	if err := sender.Send(context.Background(), emails.Email{}); !errors.Is(err, want) || !called {
		t.Fatalf("sender called=%v err=%v", called, err)
	}
}

func TestDALLimiterSharesCooldownAndGlobalCapAcrossInstances(t *testing.T) {
	db := protectedLimiterDB(t)
	config := DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 2, Window: time.Hour}
	first, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	keyA := emailKey("first@example.test")
	if allowed, err := first.Allow(ctx, keyA); err != nil || !allowed {
		t.Fatalf("first request allowed=%v err=%v", allowed, err)
	}
	if allowed, err := second.Allow(ctx, keyA); err != nil || allowed {
		t.Fatalf("shared key cooldown allowed=%v err=%v", allowed, err)
	}
	if allowed, err := second.Allow(ctx, emailKey("second@example.test")); err != nil || !allowed {
		t.Fatalf("second email request allowed=%v err=%v", allowed, err)
	}
	if allowed, err := first.Allow(ctx, emailKey("third@example.test")); err != nil || allowed {
		t.Fatalf("global cap allowed=%v err=%v", allowed, err)
	}
}

func TestDALLimiterRejectsMissingDatabaseAndUnsupportedKeys(t *testing.T) {
	if _, err := NewDALLimiter(nil, DALLimiterConfig{}); err == nil {
		t.Fatal("nil DB accepted")
	}
	if _, err := (*DALLimiter)(nil).Allow(context.Background(), "email:hash"); err == nil {
		t.Fatal("nil limiter accepted")
	}
	limiter, err := NewDALLimiter(protectedLimiterDB(t), DALLimiterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := limiter.Allow(context.Background(), "raw-email@example.test"); err == nil || allowed {
		t.Fatalf("unsupported key allowed=%v err=%v", allowed, err)
	}
}

func TestDALLimiterConcurrentGlobalAdmissionsAreAtomic(t *testing.T) {
	const maxAdmitted = 7
	db := protectedLimiterDB(t)
	config := DALLimiterConfig{
		MaxRequestsPerKey: 100, MaxRequestsPerWindow: maxAdmitted, Window: time.Hour,
	}
	first, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewDALLimiter(db, config)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	var admitted atomic.Int32
	for i := 0; i < 32; i++ {
		wait.Add(1)
		go func(i int) {
			defer wait.Done()
			limiter := first
			if i%2 == 1 {
				limiter = second
			}
			allowed, err := limiter.Allow(context.Background(), emailKey(fmt.Sprintf("user-%d@example.test", i)))
			if err != nil {
				t.Errorf("limiter rejected the transaction: %v", err)
				return
			}
			if allowed {
				admitted.Add(1)
			}
		}(i)
	}
	wait.Wait()
	if got := admitted.Load(); got != maxAdmitted {
		t.Fatalf("admitted %d requests, want exactly %d", got, maxAdmitted)
	}
}

func TestRequestBodyRejectsTrailingMalformedJSON(t *testing.T) {
	service, err := NewService(Config{Products: []Product{{Origin: "https://datatug.app", Brand: "DataTug"}}, LinkGenerator: new(testLinkGenerator), Sender: new(recordingSender), Limiter: allowLimiter{}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, RequestPasswordResetPath, strings.NewReader(`{"email":"person@example.com"} !`))
	request.Header.Set("Origin", "https://datatug.app")
	recorder := httptest.NewRecorder()
	registerTestHandler(t, service).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestRequestPasswordResetTrustedIPLimiterError(t *testing.T) {
	calls := 0
	limiter := limiterFunc(func(_ context.Context, key string) (bool, error) {
		calls++
		if key != ipKey("203.0.113.10") {
			t.Fatal("IP limiter error spent email budget")
		}
		return true, io.EOF
	})
	generator := new(testLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug"}},
		LinkGenerator: generator, Sender: sender, Limiter: limiter,
		TrustedClientIP: func(*http.Request) string { return "203.0.113.10" },
	})
	if err != nil {
		t.Fatal(err)
	}
	response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
	if response.Code != http.StatusAccepted || calls != 1 || generator.settings != nil || len(sender.emails) != 0 {
		t.Fatalf("status=%d limiter calls=%d generated=%v sent=%d", response.Code, calls, generator.settings != nil, len(sender.emails))
	}
}

func TestRequestPasswordResetEmitsOnlyFixedOperationalOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		generator *testLinkGenerator
		sender    *recordingSender
		limiter   Limiter
		want      Outcome
	}{
		{name: "accepted", generator: new(testLinkGenerator), sender: new(recordingSender), limiter: allowLimiter{}, want: OutcomeAccepted},
		{name: "rate limited", generator: new(testLinkGenerator), sender: new(recordingSender), limiter: limiterFunc(func(context.Context, string) (bool, error) { return false, nil }), want: OutcomeRateLimited},
		{name: "rate limit error", generator: new(testLinkGenerator), sender: new(recordingSender), limiter: limiterFunc(func(context.Context, string) (bool, error) { return false, errors.New("private limiter detail") }), want: OutcomeRateLimitError},
		{name: "link generation error", generator: &testLinkGenerator{err: errors.New("private provider detail")}, sender: new(recordingSender), limiter: allowLimiter{}, want: OutcomeLinkGenerationError},
		{name: "invalid generated link", generator: &testLinkGenerator{link: "https://example.test/invalid"}, sender: new(recordingSender), limiter: allowLimiter{}, want: OutcomeLinkValidationError},
		{name: "email send error", generator: new(testLinkGenerator), sender: &recordingSender{err: errors.New("private sender detail")}, limiter: allowLimiter{}, want: OutcomeEmailSendError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var outcomes []Outcome
			service, err := NewService(Config{
				Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}},
				LinkGenerator: tc.generator, Sender: tc.sender, Limiter: tc.limiter,
				Observer: ObserverFunc(func(_ context.Context, outcome Outcome) { outcomes = append(outcomes, outcome) }),
			})
			if err != nil {
				t.Fatal(err)
			}
			response := postReset(t, registerTestHandler(t, service), "https://datatug.app", `{"email":"person@example.com"}`)
			if response.Code != http.StatusAccepted || len(outcomes) != 1 || outcomes[0] != tc.want {
				t.Fatalf("status=%d outcomes=%v, want only %q", response.Code, outcomes, tc.want)
			}
		})
	}
}

func TestOriginHeaderInjectionRejected(t *testing.T) {
	service, err := NewService(Config{Products: []Product{{Origin: "https://datatug.app", Brand: "DataTug"}}, LinkGenerator: new(testLinkGenerator), Sender: new(recordingSender), Limiter: allowLimiter{}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, RequestPasswordResetPath, strings.NewReader(`{"email":"person@example.com"}`))
	request.Header.Set("Origin", "https://datatug.app\r\nX-Injected: yes")
	response := httptest.NewRecorder()
	registerTestHandler(t, service).ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("status=%d", response.Code)
	}
}
