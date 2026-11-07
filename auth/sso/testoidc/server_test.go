// Copyright 2026 Sneat.app

package testoidc

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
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

	"github.com/sneat-co/sneat-core-modules/auth/sso/api4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewServer(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)
	assert.NotNil(t, s)
	assert.NotNil(t, s.Handler)
}

func TestServer_Healthz(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	var body map[string]bool
	err = json.Unmarshal(rec.Body.Bytes(), &body)
	require.NoError(t, err)
	assert.True(t, body["ok"])
}

func TestServer_TestSAMLMetadata(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/__test/saml-metadata", nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/samlmetadata+xml", rec.Header().Get("Content-Type"))
	assert.Contains(t, rec.Body.String(), "<EntityDescriptor")
}

func TestServer_Seed(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	// 1. Invalid payload
	req := httptest.NewRequest(http.MethodPost, "/__test/seed", strings.NewReader("bad-json"))
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// Missing fields
	req = httptest.NewRequest(http.MethodPost, "/__test/seed", strings.NewReader(`{"userID": "u1"}`))
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 2. Valid seed
	validJSON := `{"userID": "u1", "email": "test@acme.test", "spaceID": "sp1"}`
	req = httptest.NewRequest(http.MethodPost, "/__test/seed", strings.NewReader(validJSON))
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	s.state.mu.Lock()
	assert.Equal(t, "u1", s.state.usersByEmail["test@acme.test"])
	assert.Equal(t, "u1", s.state.admins["sp1"])
	s.state.mu.Unlock()
}

func TestServer_TestState(t *testing.T) {
	ctx := context.Background()
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	now := time.Now().UTC()

	// Initial test state without identity
	req := httptest.NewRequest(http.MethodGet, "/__test/state", nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Seed with Keycloak identity
	keycloakKey := externalIdentityKey(const4sso.ProtocolOIDC, KeycloakIssuer, KeycloakAlice)
	require.NoError(t, s.store.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{
		Key: keycloakKey, Provider: const4sso.ProtocolOIDC, Issuer: KeycloakIssuer, Subject: KeycloakAlice,
		UserID: "keycloak-user", SpaceIDs: []string{DefaultSpaceID}, LinkedAt: now,
	}))

	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var stateMap map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &stateMap))
	assert.Equal(t, "keycloak-user", stateMap["linkedUserID"])

	// Now seed with AliceSubject identity (which takes precedence over Keycloak)
	aliceKey := externalIdentityKey(const4sso.ProtocolOIDC, Issuer, AliceSubject)
	require.NoError(t, s.store.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{
		Key: aliceKey, Provider: const4sso.ProtocolOIDC, Issuer: Issuer, Subject: AliceSubject,
		UserID: "alice-user", SpaceIDs: []string{DefaultSpaceID}, LinkedAt: now,
	}))

	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &stateMap))
	assert.Equal(t, "alice-user", stateMap["linkedUserID"])
}

func TestTestDNSResolver(t *testing.T) {
	ctx := context.Background()
	store := facade4sso.NewMemoryStore()
	resolver := testDNSResolver{store: store}

	// 1. Config not found
	_, err := resolver.LookupTXT(ctx, "_sneat-sso.acme.test")
	assert.Error(t, err)

	// 2. Config has nil DomainVerification
	now := time.Now().UTC()
	cfg := dbo4sso.Config{
		SpaceID: DefaultSpaceID, Protocol: const4sso.ProtocolOIDC, Status: const4sso.StatusConfigured,
		EmailDomains: []string{"acme.test"}, Issuer: "https://idp.test", ClientID: "c", EncryptedClientSecret: "s",
		Version: 1, UpdatedAt: now, UpdatedByUserID: "u1",
	}
	require.NoError(t, store.SaveConfig(ctx, cfg))

	_, err = resolver.LookupTXT(ctx, "_sneat-sso.acme.test")
	assert.Error(t, err)

	// 3. DomainVerification name mismatch
	cfg.DomainVerification = &dbo4sso.DomainVerification{
		RecordName: "_sneat-sso.acme.test", RecordValue: "challenge-token", RequestedAt: now,
	}
	cfg.Version = 2
	require.NoError(t, store.SaveConfig(ctx, cfg))

	_, err = resolver.LookupTXT(ctx, "_sneat-sso.different.test")
	assert.Error(t, err)

	// 4. DomainVerification match
	vals, err := resolver.LookupTXT(ctx, "_sneat-sso.acme.test")
	require.NoError(t, err)
	assert.Equal(t, []string{"challenge-token"}, vals)
}

func TestAccess_RequireAdmin(t *testing.T) {
	ctx := context.Background()
	st := &state{admins: map[string]string{"sp1": "owner-1"}}
	acc := access{state: st}

	assert.NoError(t, acc.RequireAdmin(ctx, "owner-1", "sp1"))
	assert.EqualError(t, acc.RequireAdmin(ctx, "other-user", "sp1"), "owner or admin required")
	assert.EqualError(t, acc.RequireAdmin(ctx, "owner-1", "other-space"), "owner or admin required")
}

func TestUsers(t *testing.T) {
	ctx := context.Background()
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	u := users{state: s.state, key: s.key}

	// 1. FindByEmail
	uid, found, err := u.FindByEmail(ctx, "unknown@test.com")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, uid)

	// 2. Create user (new)
	createdUID, err := u.Create(ctx, "test@test.com", "Test User")
	require.NoError(t, err)
	assert.Equal(t, "sso-created-1", createdUID)

	// 3. FindByEmail after create
	uid, found, err = u.FindByEmail(ctx, "TEST@test.com") // case insensitive
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, createdUID, uid)

	// 4. Create user (existing)
	existingUID, err := u.Create(ctx, "test@test.com", "Test User")
	require.NoError(t, err)
	assert.Equal(t, createdUID, existingUID)

	// 5. CustomToken success
	token, err := u.CustomToken(ctx, createdUID, "https://idp.test")
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.Equal(t, createdUID, s.state.lastTokenUID)

	// 6. CustomToken error when key is uninitialized
	badUsers := users{state: s.state, key: &rsa.PrivateKey{}}
	_, err = badUsers.CustomToken(ctx, createdUID, "https://idp.test")
	assert.Error(t, err)
}

func TestSneatUsersAndMemberships(t *testing.T) {
	ctx := context.Background()
	st := &state{sneatUsers: map[string]int{}, memberships: map[string]int{}}

	su := sneatUsers{state: st}
	require.NoError(t, su.Ensure(ctx, "u1", facade4sso.Identity{}))
	assert.Equal(t, 1, st.sneatUsers["u1"])
	require.NoError(t, su.Ensure(ctx, "u1", facade4sso.Identity{}))
	assert.Equal(t, 2, st.sneatUsers["u1"])

	mem := memberships{state: st}
	require.NoError(t, mem.EnsureMember(ctx, "u1", "sp1", facade4sso.Identity{}))
	assert.Equal(t, 1, st.memberships["u1/sp1"])
	require.NoError(t, mem.EnsureMember(ctx, "u1", "sp1", facade4sso.Identity{}))
	assert.Equal(t, 1, st.memberships["u1/sp1"])
}

func TestEmulatorAuthenticator(t *testing.T) {
	// 1. Missing or invalid Authorization header
	auth := emulatorAuthenticator{baseURL: "http://emulator.test"}
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	_, err := auth.Authenticate(req)
	assert.EqualError(t, err, "bearer token required")

	req.Header.Set("Authorization", "Basic xyz")
	_, err = auth.Authenticate(req)
	assert.EqualError(t, err, "bearer token required")

	// 2. Emulator server mock
	var mockStatus int
	var mockResponse string
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(mockStatus)
		_, _ = w.Write([]byte(mockResponse))
	}))
	defer mockServer.Close()

	auth = emulatorAuthenticator{baseURL: mockServer.URL}
	req.Header.Set("Authorization", "Bearer valid-token")

	// 2a. Emulator returns 400
	mockStatus = http.StatusBadRequest
	mockResponse = `{"error": "invalid"}`
	_, err = auth.Authenticate(req)
	assert.EqualError(t, err, "firebase emulator rejected bearer token")

	// 2b. Emulator returns non-JSON 200
	mockStatus = http.StatusOK
	mockResponse = `not-json`
	_, err = auth.Authenticate(req)
	assert.EqualError(t, err, "firebase emulator rejected bearer token")

	// 2c. Emulator returns 0 users
	mockResponse = `{"users": []}`
	_, err = auth.Authenticate(req)
	assert.EqualError(t, err, "firebase emulator rejected bearer token")

	// 2d. Emulator returns 2 users
	mockResponse = `{"users": [{"localId": "u1"}, {"localId": "u2"}]}`
	_, err = auth.Authenticate(req)
	assert.EqualError(t, err, "firebase emulator rejected bearer token")

	// 2e. Emulator returns 1 user
	mockResponse = `{"users": [{"localId": "u-emulator-1"}]}`
	uid, err := auth.Authenticate(req)
	require.NoError(t, err)
	assert.Equal(t, "u-emulator-1", uid)

	// 2f. Client request failure (e.g. invalid URL)
	badAuth := emulatorAuthenticator{baseURL: "http://invalid:::port"}
	_, err = badAuth.Authenticate(req)
	assert.Error(t, err)

	// 2g. Client execution failure (Do error with canceled context)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	reqCanceled := httptest.NewRequest(http.MethodGet, "/test", nil).WithContext(canceledCtx)
	reqCanceled.Header.Set("Authorization", "Bearer valid-token")
	_, err = auth.Authenticate(reqCanceled)
	assert.Error(t, err)
}

func TestWithCORS(t *testing.T) {
	innerCalled := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		w.WriteHeader(http.StatusOK)
	})
	handler := withCORS(inner)

	// 1. Non-matching Origin
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Origin", "http://evil.test")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.True(t, innerCalled)
	assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))

	// 2. Matching Origin
	innerCalled = false
	req = httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set("Origin", defaultApplication)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.True(t, innerCalled)
	assert.Equal(t, defaultApplication, rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "authorization,content-type", rec.Header().Get("Access-Control-Allow-Headers"))
	assert.Equal(t, "GET,POST,DELETE,OPTIONS", rec.Header().Get("Access-Control-Allow-Methods"))

	// 3. OPTIONS method
	innerCalled = false
	req = httptest.NewRequest(http.MethodOptions, "/test", nil)
	req.Header.Set("Origin", defaultApplication)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assert.False(t, innerCalled)
	assert.Equal(t, http.StatusNoContent, rec.Code)
}

func TestProvider_DiscoveryAndJWKS(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	// Discovery
	req := httptest.NewRequest(http.MethodGet, "/oidc/.well-known/openid-configuration", nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var disc map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &disc))
	assert.Equal(t, Issuer, disc["issuer"])
	assert.Equal(t, Issuer+"/authorize", disc["authorization_endpoint"])

	// JWKS
	req = httptest.NewRequest(http.MethodGet, "/oidc/jwks", nil)
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	var jwks map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &jwks))
	keys := jwks["keys"].([]any)
	assert.Len(t, keys, 1)
}

func TestProvider_AuthorizeFlowAndToken(t *testing.T) {
	s, err := New("http://127.0.0.1:9099")
	require.NoError(t, err)

	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	// 1. Authorize form - Invalid requests
	invalidURLs := []string{
		"/oidc/authorize",
		"/oidc/authorize?response_type=token",
		"/oidc/authorize?response_type=code&code_challenge_method=plain",
		"/oidc/authorize?response_type=code&code_challenge_method=S256&client_id=wrong",
		"/oidc/authorize?response_type=code&code_challenge_method=S256&client_id=" + ClientID + "&redirect_uri=wrong",
		"/oidc/authorize?response_type=code&code_challenge_method=S256&client_id=" + ClientID + "&redirect_uri=" + url.QueryEscape(BaseURL+"/v0/sso/callback"),
	}
	for _, u := range invalidURLs {
		req := httptest.NewRequest(http.MethodGet, u, nil)
		rec := httptest.NewRecorder()
		s.Handler.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	}

	extractRequestID := func(body string) string {
		needle := `value="`
		idx := strings.Index(body, needle)
		if idx == -1 {
			return ""
		}
		rest := body[idx+len(needle):]
		end := strings.Index(rest, `"`)
		if end == -1 {
			return ""
		}
		return rest[:end]
	}

	// 2. Authorize form - Valid request
	validAuthURL := "/oidc/authorize?response_type=code&code_challenge_method=S256" +
		"&client_id=" + ClientID +
		"&redirect_uri=" + url.QueryEscape(BaseURL+"/v0/sso/callback") +
		"&state=test-state&nonce=test-nonce&code_challenge=" + challenge

	req := httptest.NewRequest(http.MethodGet, validAuthURL, nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Acme test identity provider")
	reqID1 := extractRequestID(rec.Body.String())
	assert.NotEmpty(t, reqID1)

	// 3. Authorize submit - Invalid credentials
	postForm := func(form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/oidc/authorize", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Handler.ServeHTTP(w, r)
		return w
	}

	rec = postForm(url.Values{"username": {"wrong@acme.test"}, "password": {"bad"}})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// 4. Authorize submit - Request ID not found
	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {"nonexistent-req"},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 5. Authorize submit - Valid credentials and request_id
	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {reqID1},
	})
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	redirectURL := rec.Header().Get("Location")
	parsedURL, err := url.Parse(redirectURL)
	require.NoError(t, err)
	assert.Equal(t, "test-state", parsedURL.Query().Get("state"))
	code := parsedURL.Query().Get("code")
	assert.NotEmpty(t, code)

	// 6. Token - Invalid client or grant type
	postToken := func(form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/oidc/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Handler.ServeHTTP(w, r)
		return w
	}

	rec = postToken(url.Values{"grant_type": {"password"}})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {"wrong"}, "client_secret": {ClientSecret},
	})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {"wrong"},
	})
	assert.Equal(t, http.StatusUnauthorized, rec.Code)

	// 7. Token - Unknown code or invalid grant
	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {ClientSecret},
		"code": {"unknown-code"}, "redirect_uri": {BaseURL + "/v0/sso/callback"}, "code_verifier": {verifier},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 8. Re-authorize to test redirect_uri and verifier mismatches
	req = httptest.NewRequest(http.MethodGet, validAuthURL, nil)
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	reqID2 := extractRequestID(rec.Body.String())

	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {reqID2},
	})
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	parsedURL, _ = url.Parse(rec.Header().Get("Location"))
	code2 := parsedURL.Query().Get("code")

	// Token with redirect_uri mismatch
	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {ClientSecret},
		"code": {code2}, "redirect_uri": {"wrong-redirect"}, "code_verifier": {verifier},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 9. Re-authorize for code verifier mismatch
	req = httptest.NewRequest(http.MethodGet, validAuthURL, nil)
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	reqID3 := extractRequestID(rec.Body.String())

	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {reqID3},
	})
	parsedURL, _ = url.Parse(rec.Header().Get("Location"))
	code3 := parsedURL.Query().Get("code")

	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {ClientSecret},
		"code": {code3}, "redirect_uri": {BaseURL + "/v0/sso/callback"}, "code_verifier": {"wrong-verifier"},
	})
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// 10. Valid token request
	req = httptest.NewRequest(http.MethodGet, validAuthURL, nil)
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	reqID4 := extractRequestID(rec.Body.String())

	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {reqID4},
	})
	parsedURL, _ = url.Parse(rec.Header().Get("Location"))
	code4 := parsedURL.Query().Get("code")

	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {ClientSecret},
		"code": {code4}, "redirect_uri": {BaseURL + "/v0/sso/callback"}, "code_verifier": {verifier},
	})
	assert.Equal(t, http.StatusOK, rec.Code)
	var tokenResponse map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &tokenResponse))
	assert.Equal(t, "opaque-e2e-access-token", tokenResponse["access_token"])
	assert.Equal(t, "Bearer", tokenResponse["token_type"])
	assert.NotEmpty(t, tokenResponse["id_token"])

	// 11. Token signing error (when key is invalid)
	req = httptest.NewRequest(http.MethodGet, validAuthURL, nil)
	rec = httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	reqID5 := extractRequestID(rec.Body.String())

	rec = postForm(url.Values{
		"username": {AliceEmail}, "password": {AlicePassword}, "request_id": {reqID5},
	})
	parsedURL, _ = url.Parse(rec.Header().Get("Location"))
	code5 := parsedURL.Query().Get("code")

	s.provider.key = &rsa.PrivateKey{}
	rec = postToken(url.Values{
		"grant_type": {"authorization_code"}, "client_id": {ClientID}, "client_secret": {ClientSecret},
		"code": {code5}, "redirect_uri": {BaseURL + "/v0/sso/callback"}, "code_verifier": {verifier},
	})
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
}

func TestNew_Errors(t *testing.T) {
	failErr := errors.New("injected failure")

	// 1. rsaGenerateKey error
	origRSA := rsaGenerateKey
	rsaGenerateKey = func(io.Reader, int) (*rsa.PrivateKey, error) { return nil, failErr }
	_, err := New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	rsaGenerateKey = origRSA

	// 2. newAESGCM error
	origAES := newAESGCM
	newAESGCM = func([]byte) (*secret4sso.AESGCM, error) { return nil, failErr }
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	newAESGCM = origAES

	// 3. signingMaterial error
	origSigning := signingMaterial
	signingMaterial = func(string) ([]byte, []byte, *rsa.PrivateKey, *x509.Certificate, error) {
		return nil, nil, nil, nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	signingMaterial = origSigning

	// 4. newLocalFactory error
	origFactory := newLocalFactory
	newLocalFactory = func([]byte, []byte, string, string, string) (*saml4sso.Factory, error) {
		return nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	newLocalFactory = origFactory

	// 5. getSPMetadata error
	origMeta := getSPMetadata
	getSPMetadata = func(*saml4sso.Factory) ([]byte, error) {
		return nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	getSPMetadata = origMeta

	// 6. newIDP error
	origIDP := newIDP
	newIDP = func(string, []byte) (http.Handler, []byte, error) {
		return nil, nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	newIDP = origIDP

	// 7. newService error
	origService := newService
	newService = func(facade4sso.Options) (*facade4sso.Service, error) {
		return nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	newService = origService

	// 8. newHandler error
	origHandler := newHandler
	newHandler = func(*facade4sso.Service, facade4sso.Authenticator) (*api4sso.Handler, error) {
		return nil, failErr
	}
	_, err = New("http://127.0.0.1:9099")
	assert.ErrorIs(t, err, failErr)
	newHandler = origHandler
}
