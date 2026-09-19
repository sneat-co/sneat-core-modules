// Copyright 2026 Sneat.app

package api4oauth

import (
	"context"
	"encoding/json"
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

func testFirebaseWebConfig() FirebaseWebConfig {
	return FirebaseWebConfig{
		APIKey: "public-api-key", AuthDomain: "auth.sneat.co", ProjectID: "sneat-eur3-1",
		AppID: "public-app-id", MessagingSenderID: "588648831063",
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
		for _, forbidden := range []string{"id_token=", "access_token=", "refresh_token="} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("page %s contains forbidden token URL pattern %q", path, forbidden)
			}
		}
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
