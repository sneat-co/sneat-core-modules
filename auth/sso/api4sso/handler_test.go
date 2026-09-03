// Copyright 2026 Sneat.app

package api4sso_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/sso/testoidc"
)

func TestHTTPBoundaryRequiresJSONAndAuthentication(t *testing.T) {
	server, err := testoidc.New("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		method      string
		path        string
		contentType string
		body        string
		wantStatus  int
	}{
		{
			name: "configuration requires Firebase authentication", method: http.MethodPost, path: "/v0/sso/config",
			contentType: "application/json", body: `{}`, wantStatus: http.StatusUnauthorized,
		},
		{
			name: "anonymous discovery requires JSON", method: http.MethodPost, path: "/v0/sso/discover",
			contentType: "text/plain", body: `{}`, wantStatus: http.StatusUnsupportedMediaType,
		},
		{
			name: "unknown request fields are rejected", method: http.MethodPost, path: "/v0/sso/discover",
			contentType: "application/json", body: `{"email":"alice@unknown.test","unexpected":true}`, wantStatus: http.StatusBadRequest,
		},
		{
			name: "unknown domain discovery remains anonymous", method: http.MethodPost, path: "/v0/sso/discover",
			contentType: "application/json", body: `{"email":"alice@unknown.test"}`, wantStatus: http.StatusOK,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			response := httptest.NewRecorder()
			server.Handler.ServeHTTP(response, request)
			if response.Code != test.wantStatus {
				t.Fatalf("status=%d, want %d; body=%s", response.Code, test.wantStatus, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("sensitive SSO response is cacheable: %q", response.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestPublicDiscoveryIsRateLimited(t *testing.T) {
	server, err := testoidc.New("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 61; i++ {
		request := httptest.NewRequest(http.MethodPost, "/v0/sso/discover", strings.NewReader(`{"email":"alice@unknown.test"}`))
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = "192.0.2.1:1234"
		response := httptest.NewRecorder()
		server.Handler.ServeHTTP(response, request)
		want := http.StatusOK
		if i == 60 {
			want = http.StatusTooManyRequests
		}
		if response.Code != want {
			t.Fatalf("request %d status=%d, want %d; body=%s", i+1, response.Code, want, response.Body.String())
		}
		if want == http.StatusTooManyRequests && response.Header().Get("Retry-After") == "" {
			t.Fatal("rate-limit response omitted Retry-After")
		}
	}
}
