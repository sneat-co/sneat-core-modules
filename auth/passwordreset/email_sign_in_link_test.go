package passwordreset

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strings"
	"testing"
	"time"

	"firebase.google.com/go/v4/auth"
)

type testSignInLinkGenerator struct {
	email    string
	settings *auth.ActionCodeSettings
	link     string
	err      error
}

func (g *testSignInLinkGenerator) GenerateEmailSignInLink(_ context.Context, email string, settings *auth.ActionCodeSettings) (string, error) {
	g.email = email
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
		"mode":        {"signIn"},
		"oobCode":     {"signin-secret-code"},
	}
	return "https://project.firebaseapp.com/__/auth/action?" + q.Encode(), nil
}

type combinedLinkGenerator struct {
	testLinkGenerator
	testSignInLinkGenerator
}

func registerAllTestRoutes(t *testing.T, service *Service) map[string]http.Handler {
	t.Helper()
	routes := make(map[string]http.Handler)
	err := RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {
		if method != http.MethodPost {
			t.Fatalf("unexpected method %s for %s", method, path)
		}
		routes[path] = handler
	}, service)
	if err != nil {
		t.Fatal(err)
	}
	return routes
}

func postSignInLink(t *testing.T, handler http.Handler, origin, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, RequestEmailSignInLinkPath, strings.NewReader(body))
	req.Header.Set("Origin", origin)
	req.RemoteAddr = "192.0.2.20:54321"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestRequestEmailSignInLinkBrandedDeliveryAndCustomReturnURL(t *testing.T) {
	signInGen := new(testSignInLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products: []Product{{
			Origin:      "https://cockpit.sneat.app",
			Brand:       "Sneat Cockpit",
			ContinueURL: "https://cockpit.sneat.app/login",
		}},
		LinkGenerator:            new(testLinkGenerator),
		EmailSignInLinkGenerator: signInGen,
		Sender:                   sender,
		Limiter:                  allowLimiter{},
	})
	if err != nil {
		t.Fatal(err)
	}
	routes := registerAllTestRoutes(t, service)
	handler, ok := routes[RequestEmailSignInLinkPath]
	if !ok {
		t.Fatalf("expected %s to be registered", RequestEmailSignInLinkPath)
	}

	resp := postSignInLink(t, handler, "https://cockpit.sneat.app", `{"email":"person@example.com","returnUrl":"/sign-in-from-email-link?returnTo=/connect"}`)
	if resp.Code != http.StatusAccepted || resp.Body.String() != `{"ok":true}` {
		t.Fatalf("status=%d body=%q", resp.Code, resp.Body.String())
	}
	if signInGen.settings == nil || !signInGen.settings.HandleCodeInApp {
		t.Fatalf("expected HandleCodeInApp=true, got %+v", signInGen.settings)
	}
	wantContinue := "https://cockpit.sneat.app/sign-in-from-email-link?returnTo=/connect"
	if signInGen.settings.URL != wantContinue {
		t.Fatalf("continue URL=%q, want %q", signInGen.settings.URL, wantContinue)
	}
	if len(sender.emails) != 1 {
		t.Fatalf("sent %d emails, want 1", len(sender.emails))
	}
	email := sender.emails[0]
	from, err := mail.ParseAddress(email.From)
	if err != nil || from.Address != defaultFromEmail || from.Name != "Sneat Cockpit" || email.To[0] != "person@example.com" {
		t.Fatalf("unexpected addresses: %+v", email)
	}
	if email.Subject != "Sign in to Sneat Cockpit" {
		t.Fatalf("subject=%q, want %q", email.Subject, "Sign in to Sneat Cockpit")
	}
	if !strings.Contains(email.Text, "We received a request to sign in to Sneat Cockpit using this email address.") {
		t.Fatalf("unexpected text body: %q", email.Text)
	}
	linkStart := strings.Index(email.Text, "https://")
	if linkStart < 0 {
		t.Fatalf("missing link in text: %q", email.Text)
	}
	link := strings.Fields(email.Text[linkStart:])[0]
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Scheme + "://" + parsed.Host + parsed.Path; got != defaultSharedActionURL {
		t.Fatalf("action handler=%q, want %q", got, defaultSharedActionURL)
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		t.Fatal(err)
	}
	if query.Get("mode") != "signIn" || query.Get("oobCode") != "signin-secret-code" || query.Get("continueUrl") != wantContinue || query.Get("apiKey") != "test-api-key" {
		t.Fatalf("action query not preserved: %v", query)
	}
	if !strings.Contains(email.HTML, `>Sign in to Sneat Cockpit</a>`) || !strings.Contains(email.HTML, defaultSharedActionURL+"?") {
		t.Fatalf("unexpected HTML body: %q", email.HTML)
	}
}

func TestRequestEmailSignInLinkDefaultContinueURLAndAutoDetectGenerator(t *testing.T) {
	combined := new(combinedLinkGenerator)
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products: []Product{{
			Origin:      "https://datatug.app",
			Brand:       "DataTug",
			ActionURL:   "https://datatug.app/__/auth/action",
			ContinueURL: "https://datatug.app/login",
		}},
		LinkGenerator: combined,
		Sender:        sender,
		Limiter:       allowLimiter{},
	})
	if err != nil {
		t.Fatal(err)
	}
	routes := registerAllTestRoutes(t, service)
	handler, ok := routes[RequestEmailSignInLinkPath]
	if !ok {
		t.Fatalf("expected %s to be auto-registered when LinkGenerator implements EmailSignInLinkGenerator", RequestEmailSignInLinkPath)
	}
	resp := postSignInLink(t, handler, "https://datatug.app", `{"email":"person@example.com"}`)
	if resp.Code != http.StatusAccepted || len(sender.emails) != 1 {
		t.Fatalf("status=%d sent=%d body=%s", resp.Code, len(sender.emails), resp.Body.String())
	}
	if got, want := combined.testSignInLinkGenerator.settings.URL, "https://datatug.app/sign-in-from-email-link"; got != want {
		t.Fatalf("default continue URL=%q, want %q", got, want)
	}
	if !strings.Contains(sender.emails[0].Text, "https://datatug.app/__/auth/action?") {
		t.Fatalf("expected product action URL, got %q", sender.emails[0].Text)
	}
	// Password reset on the same product still respects product.ContinueURL.
	resetResp := postReset(t, routes[RequestPasswordResetPath], "https://datatug.app", `{"email":"person@example.com"}`)
	if resetResp.Code != http.StatusAccepted || combined.testLinkGenerator.settings == nil || combined.testLinkGenerator.settings.URL != "https://datatug.app/login" {
		t.Fatalf("password reset continue URL=%+v status=%d", combined.testLinkGenerator.settings, resetResp.Code)
	}
}

func TestRequestEmailSignInLinkRejectsUntrustedOriginsAndReturnURLs(t *testing.T) {
	for _, tc := range []struct {
		name   string
		origin string
		body   string
	}{
		{name: "unknown origin", origin: "https://attacker.example", body: `{"email":"person@example.com"}`},
		{name: "cross-origin returnUrl", origin: "https://datatug.app", body: `{"email":"person@example.com","returnUrl":"https://attacker.example/steal"}`},
		{name: "protocol-relative returnUrl", origin: "https://datatug.app", body: `{"email":"person@example.com","returnUrl":"//attacker.example/steal"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signInGen := new(testSignInLinkGenerator)
			sender := new(recordingSender)
			service, err := NewService(Config{
				Products:                 []Product{{Origin: "https://datatug.app", Brand: "DataTug"}},
				LinkGenerator:            new(testLinkGenerator),
				EmailSignInLinkGenerator: signInGen,
				Sender:                   sender,
				Limiter:                  allowLimiter{},
			})
			if err != nil {
				t.Fatal(err)
			}
			routes := registerAllTestRoutes(t, service)
			resp := postSignInLink(t, routes[RequestEmailSignInLinkPath], tc.origin, tc.body)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status=%d, want 400", resp.Code)
			}
			if signInGen.settings != nil || len(sender.emails) != 0 {
				t.Fatalf("untrusted request reached dependencies: generated=%v sent=%d", signInGen.settings != nil, len(sender.emails))
			}
		})
	}
}

func TestRequestEmailSignInLinkRateLimitingUsesDistinctBuckets(t *testing.T) {
	limiter := NewMemoryLimiter(1, time.Hour, 100)
	var seenKeys []string
	recordingLimiter := limiterFunc(func(ctx context.Context, key string) (bool, error) {
		seenKeys = append(seenKeys, key)
		return limiter.Allow(ctx, key)
	})
	sender := new(recordingSender)
	var outcomes []Outcome
	service, err := NewService(Config{
		Products:                 []Product{{Origin: "https://datatug.app", Brand: "DataTug"}},
		LinkGenerator:            new(testLinkGenerator),
		EmailSignInLinkGenerator: new(testSignInLinkGenerator),
		Sender:                   sender,
		Limiter:                  recordingLimiter,
		TrustedClientIP:          func(*http.Request) string { return "203.0.113.42" },
		Observer:                 ObserverFunc(func(_ context.Context, o Outcome) { outcomes = append(outcomes, o) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	routes := registerAllTestRoutes(t, service)

	// 1st password reset succeeds and consumes ip: + email: buckets.
	if resp := postReset(t, routes[RequestPasswordResetPath], "https://datatug.app", `{"email":"person@example.com"}`); resp.Code != http.StatusAccepted {
		t.Fatalf("reset status=%d", resp.Code)
	}
	// 1st email sign-in link for the same IP + email succeeds using signin-ip: + signin-email: buckets.
	if resp := postSignInLink(t, routes[RequestEmailSignInLinkPath], "https://datatug.app", `{"email":"person@example.com"}`); resp.Code != http.StatusAccepted {
		t.Fatalf("signin status=%d", resp.Code)
	}
	// 2nd email sign-in link from the same IP is rate limited on signin-ip: before hitting signin-email:.
	if resp := postSignInLink(t, routes[RequestEmailSignInLinkPath], "https://datatug.app", `{"email":"other@example.com"}`); resp.Code != http.StatusAccepted {
		t.Fatalf("2nd signin status=%d", resp.Code)
	}

	if len(sender.emails) != 2 {
		t.Fatalf("sent %d emails, want 2 (1 reset + 1 sign-in)", len(sender.emails))
	}
	if len(outcomes) != 3 || outcomes[0] != OutcomeAccepted || outcomes[1] != OutcomeAccepted || outcomes[2] != OutcomeRateLimited {
		t.Fatalf("outcomes=%v", outcomes)
	}
	if len(seenKeys) != 5 || !strings.HasPrefix(seenKeys[2], "signin-ip:") || !strings.HasPrefix(seenKeys[3], "signin-email:") || !strings.HasPrefix(seenKeys[4], "signin-ip:") {
		t.Fatalf("unexpected limiter keys: %v", seenKeys)
	}
}

func TestRequestEmailSignInLinkEmailRateLimitAndFailureOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		generator *testSignInLinkGenerator
		sender    *recordingSender
		limiter   Limiter
		want      Outcome
	}{
		{
			name:      "email rate limited",
			generator: new(testSignInLinkGenerator),
			sender:    new(recordingSender),
			limiter:   limiterFunc(func(context.Context, string) (bool, error) { return false, nil }),
			want:      OutcomeRateLimited,
		},
		{
			name:      "link generation error",
			generator: &testSignInLinkGenerator{err: errors.New("firebase error")},
			sender:    new(recordingSender),
			limiter:   allowLimiter{},
			want:      OutcomeLinkGenerationError,
		},
		{
			name:      "link validation error wrong mode",
			generator: &testSignInLinkGenerator{link: "https://project.firebaseapp.com/__/auth/action?mode=resetPassword&oobCode=code&continueUrl=https%3A%2F%2Fdatatug.app%2Fsign-in-from-email-link"},
			sender:    new(recordingSender),
			limiter:   allowLimiter{},
			want:      OutcomeLinkValidationError,
		},
		{
			name:      "link validation error missing oobCode",
			generator: &testSignInLinkGenerator{link: "https://project.firebaseapp.com/__/auth/action?mode=signIn&continueUrl=https%3A%2F%2Fdatatug.app%2Fsign-in-from-email-link"},
			sender:    new(recordingSender),
			limiter:   allowLimiter{},
			want:      OutcomeLinkValidationError,
		},
		{
			name:      "email send error",
			generator: new(testSignInLinkGenerator),
			sender:    &recordingSender{err: errors.New("smtp error")},
			limiter:   allowLimiter{},
			want:      OutcomeEmailSendError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var outcomes []Outcome
			service, err := NewService(Config{
				Products:                 []Product{{Origin: "https://datatug.app", Brand: "DataTug"}},
				LinkGenerator:            new(testLinkGenerator),
				EmailSignInLinkGenerator: tc.generator,
				Sender:                   tc.sender,
				Limiter:                  tc.limiter,
				Observer:                 ObserverFunc(func(_ context.Context, o Outcome) { outcomes = append(outcomes, o) }),
			})
			if err != nil {
				t.Fatal(err)
			}
			routes := registerAllTestRoutes(t, service)
			resp := postSignInLink(t, routes[RequestEmailSignInLinkPath], "https://datatug.app", `{"email":"person@example.com"}`)
			if resp.Code != http.StatusAccepted || resp.Body.String() != `{"ok":true}` {
				t.Fatalf("status=%d body=%q", resp.Code, resp.Body.String())
			}
			if len(outcomes) != 1 || outcomes[0] != tc.want {
				t.Fatalf("outcomes=%v, want [%q]", outcomes, tc.want)
			}
		})
	}
}

func TestFirebaseLinkGeneratorGenerateEmailSignInLinkDelegatesAndRejectsNil(t *testing.T) {
	if _, err := (*FirebaseLinkGenerator)(nil).GenerateEmailSignInLink(context.Background(), "person@example.com", nil); err == nil {
		t.Fatal("nil generator accepted")
	}
	if _, err := (&FirebaseLinkGenerator{}).GenerateEmailSignInLink(context.Background(), "person@example.com", nil); err == nil {
		t.Fatal("nil Firebase client accepted")
	}
	client := &fakeFirebaseClient{url: "https://firebase.example/action?mode=signIn"}
	settings := &auth.ActionCodeSettings{URL: "https://datatug.app/sign-in-from-email-link", HandleCodeInApp: true}
	got, err := (&FirebaseLinkGenerator{client: client}).GenerateEmailSignInLink(context.Background(), "person@example.com", settings)
	if err != nil || got != client.url || client.settings != settings {
		t.Fatalf("delegation result=%q err=%v settings=%v", got, err, client.settings)
	}
}

func TestDALLimiterAcceptsSignInKeyPrefixes(t *testing.T) {
	limiter, err := NewDALLimiter(protectedLimiterDB(t), DALLimiterConfig{
		MaxRequestsPerKey:    1,
		MaxRequestsPerWindow: 5,
		Window:               time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ip := prefixedIPKey("signin-ip:", "203.0.113.55:443")
	if allowed, err := limiter.Allow(ctx, ip); err != nil || !allowed {
		t.Fatalf("first signin-ip allowed=%v err=%v", allowed, err)
	}
	if allowed, err := limiter.Allow(ctx, ip); err != nil || allowed {
		t.Fatalf("second signin-ip allowed=%v err=%v, want denied", allowed, err)
	}
	email := prefixedEmailKey("signin-email:", "person@example.com")
	if allowed, err := limiter.Allow(ctx, email); err != nil || !allowed {
		t.Fatalf("first signin-email allowed=%v err=%v", allowed, err)
	}
	if allowed, err := limiter.Allow(ctx, email); err != nil || allowed {
		t.Fatalf("second signin-email allowed=%v err=%v, want denied", allowed, err)
	}
}

// The owner approved this sentence word for word. It stands right after the
// link, and only in the sign-in email.
func TestSignInLinkEmailSaysNotToForwardIt(t *testing.T) {
	const sentence, link = "Do not forward this email. Anyone with this link could sign in.", "https://sneat.app/sign-in"
	email := buildSignInLinkEmail("noreply@sneat.app", "person@example.com", "Sneat", link)
	if want := "\n\n" + link + "\n\n" + sentence + "\n\nIf you did not request this, you can ignore this email."; !strings.HasSuffix(email.Text, want) {
		t.Errorf("text = %q, want it to end with %q", email.Text, want)
	}
	if want := "</a></p><p>" + sentence + "</p><p>If you did not request this, you can ignore this email.</p>"; !strings.HasSuffix(email.HTML, want) {
		t.Errorf("HTML = %q, want it to end with %q", email.HTML, want)
	}
	if reset := buildEmail("noreply@sneat.app", "person@example.com", "Sneat", link); strings.Contains(reset.Text+reset.HTML, "forward") {
		t.Errorf("the password reset email has changed: %+v", reset)
	}
}
