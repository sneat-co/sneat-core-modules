// Copyright 2026 Sneat.app

package api4oauth

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type handlerIssuer struct{}

func (handlerIssuer) IssueCustomToken(context.Context, string, map[string]any) (string, error) {
	return "custom-token", nil
}

type handlerVerifier struct{}

func (handlerVerifier) VerifyIDToken(context.Context, string) (facade4oauth.VerifiedIdentity, error) {
	return facade4oauth.VerifiedIdentity{UserID: "uid"}, nil
}

type captureIssuer struct{ claims map[string]any }

func (v *captureIssuer) IssueCustomToken(_ context.Context, _ string, claims map[string]any) (string, error) {
	v.claims = claims
	return "custom-token", nil
}

type fixedVerifier struct{ identity facade4oauth.VerifiedIdentity }

func (v fixedVerifier) VerifyIDToken(context.Context, string) (facade4oauth.VerifiedIdentity, error) {
	return v.identity, nil
}

func testFirebaseWebConfig() FirebaseWebConfig {
	return FirebaseWebConfig{
		APIKey: "public-api-key", AuthDomain: "auth.sneat.co", ProjectID: "sneat-eur3-1",
		AppID: "public-app-id", MessagingSenderID: "588648831063",
		OriginSecret: []byte("0123456789abcdef0123456789abcdef"),
	}
}

func newTestRequest(method, target string, body io.Reader) *http.Request {
	request := httptest.NewRequest(method, target, body)
	request.Host = "auth.sneat.co"
	return request
}

func TestHandlerDeviceStartAndPendingTokenContract(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(service, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}
	form := url.Values{"client_id": {const4oauth.ClientIDDataTugCLI}, "device_name": {"CI runner"}}
	request := newTestRequest(http.MethodPost, "/oauth/device/code", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("start status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	var started facade4oauth.DeviceStartResponse
	if err = json.Unmarshal(response.Body.Bytes(), &started); err != nil || started.DeviceCode == "" {
		t.Fatalf("start response=%+v err=%v", started, err)
	}
	tokenForm := url.Values{
		"grant_type": {const4oauth.DeviceGrantType}, "client_id": {const4oauth.ClientIDDataTugCLI}, "device_code": {started.DeviceCode},
	}
	request = newTestRequest(http.MethodPost, "/oauth/token", strings.NewReader(tokenForm.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "authorization_pending") {
		t.Fatalf("pending status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestAuthorizeRejectsUnregisteredRedirect(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, _ := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	handler, _ := NewHandler(service, testFirebaseWebConfig())
	request := newTestRequest(http.MethodGet, "/oauth/authorize?client_id=sneat-web&redirect_uri=https%3A%2F%2Fevil.test%2Fcallback", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "redirect_uri") {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func TestBrowserPagesUseFirebaseWithoutPuttingTokensInURLs(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, _ := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	handler, _ := NewHandler(service, testFirebaseWebConfig())
	for _, path := range []string{"/device?user_code=ABCD-EFGH", "/oauth/authorize?client_id=sneat-web"} {
		request := newTestRequest(http.MethodGet, path, nil)
		request.Header.Set("Accept", "text/html")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		body := response.Body.String()
		if response.Code != http.StatusOK || !strings.Contains(body, "/oauth/firebase-config") || !strings.Contains(body, "Authorization':'Bearer '") {
			t.Fatalf("page %s status=%d body=%s", path, response.Code, body)
		}
		if !strings.Contains(response.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") || response.Header().Get("X-Frame-Options") != "DENY" {
			t.Fatalf("page %s missing framing protections: %v", path, response.Header())
		}
		// Firebase signInWithPopup needs the gapi loader and the auth helper
		// iframe on the Firebase authDomain; without them it fails with
		// auth/internal-error.
		csp := response.Header().Get("Content-Security-Policy")
		for _, directive := range []string{"script-src 'self' 'unsafe-inline' https://www.gstatic.com https://apis.google.com;", "frame-src 'self' https://auth.sneat.co https://accounts.google.com"} {
			if !strings.Contains(csp, directive) {
				t.Fatalf("page %s CSP %q lacks %q", path, csp, directive)
			}
		}
		for _, forbidden := range []string{"id_token=", "access_token=", "refresh_token="} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("page %s contains forbidden token URL pattern %q", path, forbidden)
			}
		}
	}
}

func TestDevicePageReadsCodeFromURLFragmentWithFallbacksAndUpdatedCopy(t *testing.T) {
	if !strings.Contains(devicePageHTML, "location.hash.slice(1)") {
		t.Fatalf("device page must parse the user code from the URL fragment: %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "hashParams.get('code')") {
		t.Fatalf("device page must read the fragment param named 'code': %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "searchParams.get('code')") || !strings.Contains(devicePageHTML, "searchParams.get('user_code')") {
		t.Fatalf("device page must fall back to query 'code' then legacy query 'user_code': %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "Sign-in code") {
		t.Fatalf("device page must label the code as 'Sign-in code': %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "This sign-in code is invalid or expired") {
		t.Fatalf("device page must use the updated invalid/expired copy: %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "Open the link printed by the CLI.") {
		t.Fatalf("device page must guide a visitor with no code to the CLI-printed link: %s", devicePageHTML)
	}
	if strings.Count(devicePageHTML, ".catch(fail)") != 2 {
		t.Fatalf("device page must show preview and config load failures in the status line, not only the console: %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, "body.error_description") {
		t.Fatalf("device page must show the server's error_description when the decision fails: %s", devicePageHTML)
	}
	if strings.Contains(devicePageHTML, "history.replaceState") {
		t.Fatalf("device page must keep the code visible in the address bar: %s", devicePageHTML)
	}
	if strings.Contains(devicePageHTML, "device?format=json&user_code='+encodeURIComponent(userCode)") == false {
		t.Fatalf("device page preview fetch must keep the user_code API parameter name: %s", devicePageHTML)
	}
	if !strings.Contains(devicePageHTML, `JSON.stringify({user_code:userCode,decision})`) {
		t.Fatalf("device page decision fetch must keep the user_code API field name: %s", devicePageHTML)
	}
}

func TestDevicePageWithoutAnyCodeDoesNotFetchPreview(t *testing.T) {
	handler := newTestHandler(t)
	request := newTestRequest(http.MethodGet, "/device", nil)
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	body := response.Body.String()
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, body)
	}
	if !strings.Contains(body, "if(!userCode){titleEl.textContent='Sign-in link is incomplete'") {
		t.Fatalf("device page must guard the preview fetch behind a non-empty user code: %s", body)
	}
}

func TestHandlerServesExplicitAllowlistedFirebaseConfiguration(t *testing.T) {
	handler := newTestHandler(t)
	request := newTestRequest(http.MethodGet, "/oauth/firebase-config", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var config FirebaseWebConfig
	if err := json.Unmarshal(response.Body.Bytes(), &config); err != nil {
		t.Fatal(err)
	}
	if config.ProjectID != "sneat-eur3-1" || config.AuthDomain != "auth.sneat.co" || config.APIKey == "" {
		t.Fatalf("config=%+v", config)
	}
}

func TestHandlerEnforcesHostAndExactCORS(t *testing.T) {
	handler := newTestHandler(t)
	for _, tc := range []struct {
		name, host, origin string
		method             string
		want               int
	}{
		{name: "sneat", host: "auth.sneat.co", origin: "https://sneat.app", method: http.MethodGet, want: http.StatusOK},
		{name: "datatug preflight", host: "auth.sneat.co:443", origin: "https://datatug.app", method: http.MethodOptions, want: http.StatusNoContent},
		{name: "origin subdomain", host: "auth.sneat.co", origin: "https://evil.sneat.app", method: http.MethodGet, want: http.StatusForbidden},
		{name: "wrong host", host: "evil.example", origin: "https://sneat.app", method: http.MethodGet, want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "/oauth/firebase-config", nil)
			request.Host = tc.host
			request.Header.Set("Origin", tc.origin)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if tc.want == http.StatusOK || tc.want == http.StatusNoContent {
				if response.Header().Get("Access-Control-Allow-Origin") != tc.origin || !strings.Contains(response.Header().Get("Vary"), "Origin") {
					t.Fatalf("CORS headers=%v", response.Header())
				}
				if response.Header().Get("Access-Control-Allow-Methods") != "GET, POST, OPTIONS" || response.Header().Get("Access-Control-Allow-Headers") != "Authorization, Content-Type" {
					t.Fatalf("preflight policy=%v", response.Header())
				}
			}
		})
	}
}

func TestHandlerAllowsSameOriginRequestsFromTheAuthDomainPages(t *testing.T) {
	handler := newTestHandler(t)
	for _, origin := range []string{"https://auth.sneat.co", ""} {
		request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
		request.Host = "auth.sneat.co"
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("origin %q: status=%d body=%s", origin, response.Code, response.Body.String())
		}
		if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("origin %q: same-origin request must not get a CORS grant, got %q", origin, got)
		}
	}
	for _, origin := range []string{"http://auth.sneat.co", "https://auth.sneat.co.evil.example"} {
		request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
		request.Host = "auth.sneat.co"
		request.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("origin %q: status=%d, want 403", origin, response.Code)
		}
	}
}

func TestHandlerAcceptsOnlyAuthenticatedCloudRunProxyHost(t *testing.T) {
	handler := newTestHandler(t)
	for _, tc := range []struct {
		name, host, forwardedHost, secret string
		want                              int
	}{
		{name: "authenticated proxy", host: "sneat-app-354fvnqbaa-ey.a.run.app", forwardedHost: "auth.sneat.co", secret: "0123456789abcdef0123456789abcdef", want: http.StatusOK},
		{name: "missing secret", host: "sneat-app-354fvnqbaa-ey.a.run.app", forwardedHost: "auth.sneat.co", want: http.StatusBadRequest},
		{name: "wrong secret", host: "sneat-app-354fvnqbaa-ey.a.run.app", forwardedHost: "auth.sneat.co", secret: "wrong", want: http.StatusBadRequest},
		{name: "forwarded chain", host: "sneat-app-354fvnqbaa-ey.a.run.app", forwardedHost: "auth.sneat.co, attacker.example", secret: "0123456789abcdef0123456789abcdef", want: http.StatusBadRequest},
		{name: "non Cloud Run origin", host: "api.sneat.cloud", forwardedHost: "auth.sneat.co", secret: "0123456789abcdef0123456789abcdef", want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
			request.Host = tc.host
			request.Header.Set("X-Forwarded-Host", tc.forwardedHost)
			request.Header.Set(OriginSecretHeader, tc.secret)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestRegisterHTTPRoutesDoesNotRegisterDuplicateMethodAndPath(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	registered := make(map[string]struct{})
	err = RegisterHTTPRoutes(func(method, path string, _ http.HandlerFunc) {
		key := method + " " + path
		if _, exists := registered[key]; exists {
			t.Fatalf("duplicate route registration: %s", key)
		}
		registered[key] = struct{}{}
	}, service, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}
}

func TestHandlerRejectsNonCanonicalJSON(t *testing.T) {
	handler := newTestHandler(t)
	for _, body := range []string{
		`{"user_code":"ABCD-EFGH","decision":"approve","extra":true}`,
		`{"user_code":"ABCD-EFGH","decision":"approve"} {}`,
	} {
		request := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("body=%q status=%d response=%s", body, response.Code, response.Body.String())
		}
	}
}

func TestHandlerRevokeAcceptsSharedClientFormContract(t *testing.T) {
	handler, service := newRevokeTestHandler(t)
	form := url.Values{
		"token": {"firebase-id-token"}, "token_type_hint": {"access_token"},
	}
	request := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if _, err := service.UserInfo(context.Background(), "firebase-id-token"); !errors.Is(err, facade4oauth.ErrRevoked) {
		t.Fatalf("grant remains active: %v", err)
	}
}

func TestHandlerRevokeRejectsAmbiguousOrMismatchedRequests(t *testing.T) {
	tests := []struct {
		name, bearer, clientID, formToken string
		want                              int
	}{
		{name: "both token locations", bearer: "firebase-id-token", clientID: const4oauth.ClientIDSneatCLI, formToken: "firebase-id-token", want: http.StatusBadRequest},
		{name: "wrong client", clientID: const4oauth.ClientIDDataTugCLI, formToken: "firebase-id-token", want: http.StatusUnauthorized},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handler, _ := newRevokeTestHandler(t)
			form := url.Values{}
			if tc.clientID != "" {
				form.Set("client_id", tc.clientID)
			}
			if tc.formToken != "" {
				form.Set("token", tc.formToken)
			}
			request := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.bearer != "" {
				request.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", response.Code, tc.want, response.Body.String())
			}
		})
	}
}

func TestHandlerRevokeAcceptsBearerWithClientBinding(t *testing.T) {
	handler, _ := newRevokeTestHandler(t)
	form := url.Values{"client_id": {const4oauth.ClientIDSneatCLI}, "token_type_hint": {"access_token"}}
	request := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Authorization", "Bearer firebase-id-token")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
}

func newRevokeTestHandler(t *testing.T) (*Handler, *facade4oauth.Service) {
	t.Helper()
	store, err := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	issuer := new(captureIssuer)
	service, err := facade4oauth.NewService(store, issuer, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	started, err := service.StartDevice(context.Background(), facade4oauth.DeviceStartRequest{ClientID: const4oauth.ClientIDSneatCLI})
	if err != nil {
		t.Fatal(err)
	}
	if err = service.DecideDevice(context.Background(), started.UserCode, "uid", true); err != nil {
		t.Fatal(err)
	}
	if _, err = service.ExchangeDevice(context.Background(), const4oauth.ClientIDSneatCLI, started.DeviceCode); err != nil {
		t.Fatal(err)
	}
	grantID, _ := issuer.claims["auth_grant_id"].(string)
	service, err = facade4oauth.NewService(store, handlerIssuer{}, fixedVerifier{identity: facade4oauth.VerifiedIdentity{
		UserID: "uid", ClientID: const4oauth.ClientIDSneatCLI, Audience: const4oauth.ClientIDSneatCLI,
		Product: "sneat", Scopes: []string{"openid", "profile", "sneat:spaces:read", "sneat:spaces:write"}, GrantID: grantID,
	}}, facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co"})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(service, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}
	return handler, service
}

func newTestHandler(t *testing.T) *Handler {
	t.Helper()
	store, err := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(service, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
