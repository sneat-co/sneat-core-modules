// Copyright 2026 Sneat.app

package api4oauth

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

const testOriginSecret = "0123456789abcdef0123456789abcdef"

func newSplitHostHandler(t *testing.T) *Handler {
	t.Helper()
	store, err := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper: []byte(testOriginSecret), PublicOrigin: "https://oauth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	web := testFirebaseWebConfig()
	web.OAuthHost = "oauth.sneat.co"
	handler, err := NewHandler(service, web)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func TestFirebaseWebConfigValidatesOAuthHost(t *testing.T) {
	for _, host := range []string{"", "oauth.sneat.co", "localhost"} {
		web := testFirebaseWebConfig()
		web.OAuthHost = host
		if err := web.Validate(); err != nil {
			t.Fatalf("OAuthHost %q: unexpected error %v", host, err)
		}
	}
	for _, host := range []string{
		"https://oauth.sneat.co", "oauth.sneat.co:443", "oauth.sneat.co/", "oauth.sneat.co/x",
		"OAuth.sneat.co", "user@oauth.sneat.co", "oauth.sneat.co?x=1", "oauth.sneat.co#x", " oauth.sneat.co", "%zz",
	} {
		web := testFirebaseWebConfig()
		web.OAuthHost = host
		if err := web.Validate(); err == nil || !strings.Contains(err.Error(), "OAuth host") {
			t.Fatalf("OAuthHost %q: error=%v, want an OAuth host error", host, err)
		}
	}
}

func TestFirebaseWebConfigPublicAndServedHosts(t *testing.T) {
	for _, tc := range []struct {
		name, oauthHost, public string
		served                  []string
	}{
		{name: "unset keeps the single-host layout", public: "auth.sneat.co", served: []string{"auth.sneat.co"}},
		{name: "same as auth domain", oauthHost: "auth.sneat.co", public: "auth.sneat.co", served: []string{"auth.sneat.co"}},
		{name: "split hosts", oauthHost: "oauth.sneat.co", public: "oauth.sneat.co", served: []string{"oauth.sneat.co", "auth.sneat.co"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			web := testFirebaseWebConfig()
			web.OAuthHost = tc.oauthHost
			if got := web.PublicHost(); got != tc.public {
				t.Fatalf("PublicHost()=%q, want %q", got, tc.public)
			}
			if got := web.ServedHosts(); !reflect.DeepEqual(got, tc.served) {
				t.Fatalf("ServedHosts()=%v, want %v", got, tc.served)
			}
		})
	}
}

func TestSplitHostHandlerKeepsFirebaseAuthDomainInPublicConfig(t *testing.T) {
	handler := newSplitHostHandler(t)
	request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
	request.Host = "oauth.sneat.co"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if raw["authDomain"] != "auth.sneat.co" {
		t.Fatalf("authDomain=%v, want auth.sneat.co", raw["authDomain"])
	}
	for key := range raw {
		if !map[string]bool{"apiKey": true, "authDomain": true, "projectId": true, "appId": true, "messagingSenderId": true}[key] {
			t.Fatalf("firebase-config leaks server-side field %q: %s", key, response.Body.String())
		}
	}
}

func TestSplitHostHandlerEnforcesServedHostsWithOriginSecret(t *testing.T) {
	handler := newSplitHostHandler(t)
	const runApp = "sneat-app-354fvnqbaa-ey.a.run.app"
	for _, tc := range []struct {
		name, host, forwardedHost, secret string
		want                              int
	}{
		{name: "oauth host direct", host: "oauth.sneat.co", want: http.StatusOK},
		{name: "oauth host with port", host: "oauth.sneat.co:443", want: http.StatusOK},
		{name: "auth domain direct", host: "auth.sneat.co", want: http.StatusOK},
		{name: "proxied oauth host", host: runApp, forwardedHost: "oauth.sneat.co", secret: testOriginSecret, want: http.StatusOK},
		{name: "proxied auth domain", host: runApp, forwardedHost: "auth.sneat.co", secret: testOriginSecret, want: http.StatusOK},
		{name: "proxied oauth host without secret", host: runApp, forwardedHost: "oauth.sneat.co", want: http.StatusBadRequest},
		{name: "proxied oauth host wrong secret", host: runApp, forwardedHost: "oauth.sneat.co", secret: "wrong", want: http.StatusBadRequest},
		{name: "proxied auth domain without secret", host: runApp, forwardedHost: "auth.sneat.co", want: http.StatusBadRequest},
		{name: "proxied unknown host", host: runApp, forwardedHost: "evil.example", secret: testOriginSecret, want: http.StatusBadRequest},
		{name: "unknown host", host: "evil.example", want: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
			request.Host = tc.host
			if tc.forwardedHost != "" {
				request.Header.Set("X-Forwarded-Host", tc.forwardedHost)
			}
			if tc.secret != "" {
				request.Header.Set(OriginSecretHeader, tc.secret)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestSplitHostHandlerTreatsOAuthHostAsSameOrigin(t *testing.T) {
	handler := newSplitHostHandler(t)
	for _, tc := range []struct {
		origin string
		want   int
	}{
		{origin: "https://oauth.sneat.co", want: http.StatusOK},
		{origin: "https://auth.sneat.co", want: http.StatusOK},
		{origin: "http://oauth.sneat.co", want: http.StatusForbidden},
		{origin: "https://oauth.sneat.co.evil.example", want: http.StatusForbidden},
	} {
		request := httptest.NewRequest(http.MethodGet, "/oauth/firebase-config", nil)
		request.Host = "oauth.sneat.co"
		request.Header.Set("Origin", tc.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.want {
			t.Fatalf("origin %q: status=%d, want %d", tc.origin, response.Code, tc.want)
		}
		if got := response.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("origin %q: unexpected CORS grant %q", tc.origin, got)
		}
	}
}

func TestPagesAllowTheFirebaseAuthDomainIframe(t *testing.T) {
	for name, handler := range map[string]*Handler{"single host": newTestHandler(t), "split hosts": newSplitHostHandler(t)} {
		request := httptest.NewRequest(http.MethodGet, "/device", nil)
		request.Host = handler.web.PublicHost()
		request.Header.Set("Accept", "text/html")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		csp := response.Header().Get("Content-Security-Policy")
		if response.Code != http.StatusOK || !strings.Contains(csp, "frame-src 'self' https://auth.sneat.co https://accounts.google.com https://*.firebaseapp.com;") {
			t.Fatalf("%s: status=%d CSP=%q", name, response.Code, csp)
		}
	}
}

func TestSplitHostDeviceLinkUsesOAuthHost(t *testing.T) {
	handler := newSplitHostHandler(t)
	form := url.Values{"client_id": {const4oauth.ClientIDSneatCLI}}
	request := httptest.NewRequest(http.MethodPost, "/oauth/device/code", strings.NewReader(form.Encode()))
	request.Host = "oauth.sneat.co"
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var started facade4oauth.DeviceStartResponse
	if err := json.Unmarshal(response.Body.Bytes(), &started); err != nil || response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s err=%v", response.Code, response.Body.String(), err)
	}
	if !strings.HasPrefix(started.VerificationURI, "https://oauth.sneat.co/device") ||
		!strings.HasPrefix(started.VerificationURIComplete, "https://oauth.sneat.co/device") {
		t.Fatalf("device links=%q %q, want them on oauth.sneat.co", started.VerificationURI, started.VerificationURIComplete)
	}
}
