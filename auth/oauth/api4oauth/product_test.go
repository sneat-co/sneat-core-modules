package api4oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type protocolFacts struct {
	now   func() time.Time
	calls *int
}

func (v protocolFacts) VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error) {
	*v.calls++
	now := v.now()
	return sneatauth.FirebaseIdentity{UID: "uid", FirebaseProject: "sneat-eur3-1", AuthTime: now.Add(-time.Minute), IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: now.Add(time.Minute)}, nil
}

func newProductProtocol(t *testing.T) (*Handler, *facade4oauth.Service, *time.Time, *int) {
	t.Helper()
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	calls := 0
	store, err := dal4oauth.NewProductStore(sneatcoretesting.NewMemoryDB(), clock)
	if err != nil {
		t.Fatal(err)
	}
	service, err := facade4oauth.NewProductService(store, protocolFacts{clock, &calls}, facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: clock}, FirebaseProject: "sneat-eur3-1"})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewProductHandler(service, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}
	return handler, service, &now, &calls
}

func TestProductCanonicalHTTPSPortPreservesIssuerAndLegacyBoundary(t *testing.T) {
	now := time.Now().UTC()
	project := "demo-datatug-access"
	clock := func() time.Time { return now }
	store, err := dal4oauth.NewProductStore(sneatcoretesting.NewMemoryDB(), clock)
	if err != nil {
		t.Fatal(err)
	}
	service, err := facade4oauth.NewProductService(store, realmProtocolFacts{project: project, now: now}, facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://localhost:19443", Now: clock}, FirebaseProject: project})
	if err != nil {
		t.Fatal(err)
	}
	web := testFirebaseWebConfig()
	web.ProjectID = project
	web.AuthDomain = "localhost"
	web.OAuthHost = "localhost:19443"
	handler, err := NewProductHandler(service, web)
	if err != nil {
		t.Fatal("canonical configured HTTPS port refused", err)
	}
	if web.Validate() == nil {
		t.Fatal("legacy web validator was broadened")
	}
	request := httptest.NewRequest(http.MethodPost, "https://localhost:19443"+sneatauth.ProductDelegationPath+"/oauth/device/code", strings.NewReader(url.Values{"client_id": {const4oauth.ClientIDDataTugCLI}}.Encode()))
	request.Header.Set("Origin", "https://localhost:19443")
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var start facade4oauth.DeviceStartResponse
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &start) != nil || !strings.HasPrefix(start.VerificationURI, "https://localhost:19443"+sneatauth.ProductDelegationPath+"/") {
		t.Fatalf("configured issuer port lost: status=%d", response.Code)
	}
	request.Header.Set("Origin", "https://localhost:19444")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatal("different browser origin port admitted", response.Code)
	}
	for _, host := range []string{"localhost:443", "localhost:", "localhost:19443/path", "LOCALHOST:19443"} {
		bad := web
		bad.OAuthHost = host
		if bad.validateProduct() == nil {
			t.Fatal("noncanonical product host accepted", host)
		}
	}
	bad := web
	bad.OAuthHost = "localhost:19444"
	if _, err = NewProductHandler(service, bad); err == nil {
		t.Fatal("configured web and service issuers diverged")
	}
}

func productProtocolRequest(handler *Handler, method, path, contentType, bearer string, body io.Reader) *httptest.ResponseRecorder {
	req := newTestRequest(method, sneatauth.ProductDelegationPath+path, body)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	return response
}

func TestProductProtocolBothGrantsAllConfiguredClients(t *testing.T) {
	h, _, now, calls := newProductProtocol(t)
	for _, client := range []string{const4oauth.ClientIDSneatCLI, const4oauth.ClientIDDataTugCLI, const4oauth.ClientIDSneatWeb, const4oauth.ClientIDDataTugWeb} {
		t.Run(client, func(t *testing.T) {
			response := productProtocolRequest(h, http.MethodPost, "/oauth/device/code", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"client_id": {client}}.Encode()))
			var start facade4oauth.DeviceStartResponse
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &start) != nil || start.DeviceCode == "" || !strings.HasPrefix(start.VerificationURI, "https://auth.sneat.co/product-delegation/v1/") {
				t.Fatal("device start contract failed")
			}
			decision, _ := json.Marshal(map[string]string{"user_code": start.UserCode, "decision": "approve"})
			response = productProtocolRequest(h, http.MethodPost, "/oauth/device/decision", "application/json", "header.payload.signature", strings.NewReader(string(decision)))
			if response.Code != 200 {
				t.Fatal("fixture consent failed")
			}
			form := url.Values{"client_id": {client}, "grant_type": {const4oauth.DeviceGrantType}, "device_code": {start.DeviceCode}}
			response = productProtocolRequest(h, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(form.Encode()))
			var token facade4oauth.TokenResponse
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &token) != nil || token.CredentialFamily != sneatauth.ProductDelegationFamily || token.TokenType != "Bearer" || token.Audience != client || token.ExpiresIn != 3600 {
				t.Fatal("opaque exchange contract failed")
			}
			if _, err := sneatauth.ProductDelegationDigest(token.AccessToken); err != nil {
				t.Fatal("noncanonical bearer returned")
			}
			response = productProtocolRequest(h, http.MethodGet, "/oauth/userinfo", "", token.AccessToken, nil)
			var info facade4oauth.UserInfoResponse
			if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &info) != nil || info.Subject != "uid" || info.ClientID != client || info.CredentialFamily != sneatauth.ProductDelegationFamily || info.FirebaseProject != "sneat-eur3-1" {
				t.Fatal("userinfo binding lost")
			}
			before := *calls
			if response = productProtocolRequest(h, http.MethodPost, "/oauth/device/decision", "application/json", token.AccessToken, strings.NewReader(string(decision))); response.Code != 401 || *calls != before {
				t.Fatal("product token reached consent verifier")
			}
			if response = productProtocolRequest(h, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", token.AccessToken, strings.NewReader("")); response.Code != 401 {
				t.Fatal("product token reached browser authorization")
			}
			if response = productProtocolRequest(h, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(form.Encode())); response.Code != 401 {
				t.Fatal("consumed source returned another bearer")
			}
			for range 2 {
				if response = productProtocolRequest(h, http.MethodPost, "/oauth/revoke", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"token": {token.AccessToken}, "client_id": {client}}.Encode())); response.Code != 200 {
					t.Fatal("idempotent revoke failed")
				}
			}
			if response = productProtocolRequest(h, http.MethodGet, "/oauth/userinfo", "", token.AccessToken, nil); response.Code != 401 {
				t.Fatal("revoked credential retained access")
			}
		})
	}
	verifier := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	for _, client := range []string{const4oauth.ClientIDSneatWeb, const4oauth.ClientIDDataTugWeb} {
		redirect := "https://sneat.app/auth/callback"
		if client == const4oauth.ClientIDDataTugWeb {
			redirect = "https://datatug.app/auth/callback"
		}
		form := url.Values{"client_id": {client}, "redirect_uri": {redirect}, "state": {"fixture-state"}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}}
		response := productProtocolRequest(h, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "header.payload.signature", strings.NewReader(form.Encode()))
		var code facade4oauth.AuthorizeResponse
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &code) != nil || code.State != "fixture-state" {
			t.Fatal("code consent failed")
		}
		exchange := url.Values{"grant_type": {const4oauth.AuthorizationGrant}, "client_id": {client}, "code": {code.Code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}
		response = productProtocolRequest(h, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(exchange.Encode()))
		var token facade4oauth.TokenResponse
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &token) != nil || token.CredentialFamily != sneatauth.ProductDelegationFamily {
			t.Fatal("code did not exchange to product-only credential")
		}
		*now = now.Add(time.Hour)
		if response = productProtocolRequest(h, http.MethodGet, "/oauth/userinfo", "", token.AccessToken, nil); response.Code != 401 {
			t.Fatal("expiry without activity retained access")
		}
		if response = productProtocolRequest(h, http.MethodPost, "/oauth/revoke", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"token": {token.AccessToken}}.Encode())); response.Code != 200 {
			t.Fatal("expired logout failed")
		}
	}
	unknown, _, err := sneatauth.NewProductDelegationBearer(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if response := productProtocolRequest(h, http.MethodPost, "/oauth/revoke", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"token": {unknown}}.Encode())); response.Code != 200 {
		t.Fatal("unknown revoke was not safe success")
	}
}

func TestProductHTTPConstructorAndVersionedPages(t *testing.T) {
	h, service, _, _ := newProductProtocol(t)
	if _, err := NewHandler(service, testFirebaseWebConfig()); err == nil {
		t.Fatal("product service mounted under legacy constructor")
	}
	if _, err := NewProductHandler(nil, testFirebaseWebConfig()); err == nil {
		t.Fatal("nil product service accepted")
	}
	if _, err := NewProductHandler(newTestService(t), testFirebaseWebConfig()); err == nil {
		t.Fatal("legacy service mounted as product")
	}
	wrong := testFirebaseWebConfig()
	wrong.ProjectID = "other-project"
	if _, err := NewProductHandler(service, wrong); err == nil {
		t.Fatal("cross-realm HTTP config accepted")
	}
	for _, path := range []string{"/device", "/oauth/authorize"} {
		req := newTestRequest(http.MethodGet, sneatauth.ProductDelegationPath+path, nil)
		req.Header.Set("Accept", "text/html")
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		if response.Code != 200 || !strings.Contains(response.Body.String(), "'/product-delegation/v1/oauth/") || strings.Contains(response.Body.String(), "fetch('/oauth/") || strings.Contains(response.Body.String(), "fetch('/device?") {
			t.Fatal("browser page escaped versioned family")
		}
	}
	for _, path := range []string{"/oauth/token", "/v0/datatug/access/approve", sneatauth.ProductDelegationPath + "-other/oauth/token"} {
		req := newTestRequest(http.MethodPost, path, nil)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, req)
		if response.Code != 404 {
			t.Fatal("unversioned/unclassified route admitted")
		}
	}
	req := newTestRequest(http.MethodGet, sneatauth.ProductDelegationPath+"/device", nil)
	req.URL.RawPath = "/product%2Ddelegation/v1/device"
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != 404 {
		t.Fatal("encoded family path accepted")
	}
}

type realmProtocolFacts struct {
	project, tenant string
	now             time.Time
}

func (v realmProtocolFacts) VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error) {
	return sneatauth.FirebaseIdentity{UID: "fixture-user", FirebaseProject: v.project, FirebaseTenant: v.tenant,
		AuthTime: v.now.Add(-time.Minute), IssuedAt: v.now.Add(-time.Second), ExpiresAt: v.now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: v.now.Add(time.Minute)}, nil
}

func TestProductHTTPExactDisposableRealmWithoutChangingLegacy(t *testing.T) {
	const project = "demo-product-delegation"
	now := time.Now().UTC()
	store, err := dal4oauth.NewProductStore(sneatcoretesting.NewMemoryDB(), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	config := facade4oauth.ProductConfig{Config: facade4oauth.Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://oauth.fixture.test", Now: func() time.Time { return now }}, FirebaseProject: project}
	service, err := facade4oauth.NewProductService(store, realmProtocolFacts{project: project, now: now}, config)
	if err != nil {
		t.Fatal(err)
	}
	web := testFirebaseWebConfig()
	web.ProjectID, web.AuthDomain, web.OAuthHost = project, project+".firebaseapp.com", "oauth.fixture.test"
	handler, err := NewProductHandler(service, web)
	if err != nil {
		t.Fatal("configured test realm refused", err)
	}
	request := httptest.NewRequest(http.MethodGet, sneatauth.ProductDelegationPath+"/oauth/firebase-config", nil)
	request.Host = web.OAuthHost
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	var public FirebaseWebConfig
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &public) != nil || public.ProjectID != project || public.AuthDomain != web.AuthDomain {
		t.Fatal("server-configured realm was not preserved")
	}
	if web.Validate() == nil {
		t.Fatal("legacy validator was broadened")
	}
	wrong := web
	wrong.ProjectID = "another-project"
	if _, err := NewProductHandler(service, wrong); err == nil {
		t.Fatal("wrong configured realm accepted")
	}
	for _, mutate := range []func(*FirebaseWebConfig){
		func(v *FirebaseWebConfig) { v.AuthDomain = "https://not-a-bare-host" },
		func(v *FirebaseWebConfig) { v.APIKey = "" },
		func(v *FirebaseWebConfig) { v.AppID = "" },
		func(v *FirebaseWebConfig) { v.MessagingSenderID = "" },
		func(v *FirebaseWebConfig) { v.OriginSecret = nil },
	} {
		bad := web
		mutate(&bad)
		if _, err := NewProductHandler(service, bad); err == nil {
			t.Fatal("incomplete v1 web config accepted")
		}
	}
	for _, facts := range []realmProtocolFacts{{project: project, tenant: "tenant", now: now}, {project: "another-project", now: now}} {
		untrusted, err := facade4oauth.NewProductService(store, facts, config)
		if err != nil {
			t.Fatal(err)
		}
		start, err := untrusted.StartDevice(context.Background(), facade4oauth.DeviceStartRequest{ClientID: const4oauth.ClientIDDataTugCLI})
		if err != nil {
			t.Fatal(err)
		}
		if uid, err := untrusted.AuthenticateBrowser(context.Background(), "header.payload.signature"); err == nil || uid != "" {
			t.Fatal("tenant/foreign browser facts accepted")
		}
		if _, err := untrusted.ExchangeDevice(context.Background(), const4oauth.ClientIDDataTugCLI, start.DeviceCode); !errors.Is(err, facade4oauth.ErrAuthorizationPending) {
			t.Fatal("invalid identity approved a source", err)
		}
	}
}
