// Copyright 2026 Sneat.app

package api4sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeOIDCClient struct{}

func (fakeOIDCClient) AuthorizationURL(state, nonce, pkce string) string {
	return "https://idp.test/auth?state=" + state
}

func (fakeOIDCClient) ExchangeAndVerify(context.Context, string, string, string) (oidc4sso.Identity, error) {
	return oidc4sso.Identity{
		Issuer: "https://idp.test", Subject: "sub-1", Email: "alice@acme.test", EmailVerified: true, EmailVerifiedPresent: true,
	}, nil
}

type fakeOIDC struct{}

func (fakeOIDC) New(context.Context, oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	return fakeOIDCClient{}, nil
}

type fakeSAMLClient struct{}

func (fakeSAMLClient) AuthorizationURL(state string) (string, string, error) {
	return "https://idp.test/saml/auth?state=" + state, "req-1", nil
}

func (fakeSAMLClient) VerifyResponse(*http.Request, string) (saml4sso.Identity, error) {
	return saml4sso.Identity{
		Issuer: "https://idp.test", Subject: "sub-saml", Email: "alice@acme.test",
	}, nil
}

type fakeSAML struct {
	metadata []byte
	err      error
}

func (fakeSAML) ValidateMetadata(string) (string, error) {
	return "https://idp.test", nil
}

func (fakeSAML) New(saml4sso.ProviderConfig) (saml4sso.Client, error) {
	return fakeSAMLClient{}, nil
}

func (f fakeSAML) Metadata() ([]byte, error) {
	return f.metadata, f.err
}

type fakeTrust struct{}

func (fakeTrust) ValidateConfiguration(dbo4sso.Config, string) error {
	return nil
}

func (fakeTrust) Verify(context.Context, dbo4sso.Config, oidc4sso.Identity, string, string) (oidc4sso.TrustEvidence, error) {
	return oidc4sso.TrustEvidence{EmailTrusted: true}, nil
}

type fakeAccess struct{}

func (fakeAccess) RequireAdmin(context.Context, string, string) error {
	return nil
}

type fakeUsers struct{}

func (fakeUsers) FindByEmail(context.Context, string) (string, bool, error) {
	return "u1", true, nil
}

func (fakeUsers) Create(context.Context, string, string) (string, error) {
	return "u1", nil
}

func (fakeUsers) CustomToken(context.Context, string, string) (string, error) {
	return "tok", nil
}

type fakeSneatUsers struct{}

func (fakeSneatUsers) Ensure(context.Context, string, facade4sso.Identity) error {
	return nil
}

type fakeMemberships struct{}

func (fakeMemberships) EnsureMember(context.Context, string, string, facade4sso.Identity) error {
	return nil
}

type mockAuth struct {
	userID string
	err    error
}

func (m mockAuth) Authenticate(_ *http.Request) (string, error) {
	return m.userID, m.err
}

type mockLimiter struct {
	allowClient bool
	retryClient time.Duration
	allowGlobal bool
	retryGlobal time.Duration
}

func (m mockLimiter) Allow(_, key string, _ int, _ time.Duration) (bool, time.Duration) {
	if key == "all" {
		return m.allowGlobal, m.retryGlobal
	}
	return m.allowClient, m.retryClient
}

func testSSOServiceWithStore(t *testing.T, store *facade4sso.MemoryStore, mutators ...func(opts *facade4sso.Options)) *facade4sso.Service {
	t.Helper()
	cipher, err := secret4sso.NewAESGCM(make([]byte, 32))
	require.NoError(t, err)

	opts := facade4sso.Options{
		Store:                      store,
		Cipher:                     cipher,
		OIDC:                       fakeOIDC{},
		SAML:                       fakeSAML{metadata: []byte("<metadata/>")},
		Trust:                      fakeTrust{},
		Access:                     fakeAccess{},
		Users:                      fakeUsers{},
		SneatUsers:                 fakeSneatUsers{},
		Memberships:                fakeMemberships{},
		CallbackURL:                "https://app.test/v0/sso/callback",
		ApplicationBaseURL:         "https://app.test",
		AllowedApplicationBaseURLs: []string{"https://app.test"},
		AllowedLoginHostSuffixes:   []string{"app.test"},
	}
	for _, m := range mutators {
		m(&opts)
	}
	svc, err := facade4sso.NewService(opts)
	require.NoError(t, err)
	return svc
}

func testSSOService(t *testing.T, mutators ...func(opts *facade4sso.Options)) *facade4sso.Service {
	return testSSOServiceWithStore(t, facade4sso.NewMemoryStore(), mutators...)
}

func TestRegisterHTTPRoutes(t *testing.T) {
	svc := testSSOService(t)
	auth := mockAuth{userID: "u1"}

	// Failure when service is nil
	err := RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {}, nil, auth)
	assert.Error(t, err)

	// Success
	routes := make(map[string]bool)
	err = RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {
		routes[method+" "+path] = true
	}, svc, auth)
	require.NoError(t, err)
	assert.Equal(t, 13, len(routes))
}

func TestNewHandler_Validation(t *testing.T) {
	svc := testSSOService(t)
	auth := mockAuth{userID: "u1"}

	_, err := NewHandler(nil, auth)
	assert.Error(t, err)

	_, err = NewHandler(svc, nil)
	assert.Error(t, err)

	_, err = NewHandlerWithLimiter(svc, auth, nil)
	assert.Error(t, err)

	h, err := NewHandler(svc, auth)
	require.NoError(t, err)
	assert.NotNil(t, h)
}

func TestPublicEndpointLimit(t *testing.T) {
	tests := []struct {
		method, path string
		wantLimit    int
		wantPublic   bool
	}{
		{http.MethodPost, "/v0/sso/discover", 60, true},
		{http.MethodPost, "/v0/sso/login/start", 20, true},
		{http.MethodGet, "/v0/sso/callback", 30, true},
		{http.MethodPost, "/v0/sso/saml/acs", 30, true},
		{http.MethodPost, "/v0/sso/session/exchange", 30, true},
		{http.MethodGet, "/v0/sso/saml/metadata", 120, true},
		{http.MethodGet, "/v0/sso/config", 0, false},
		{http.MethodPost, "/unknown", 0, false},
	}
	for _, tt := range tests {
		limit, public := publicEndpointLimit(tt.method, tt.path)
		assert.Equal(t, tt.wantLimit, limit)
		assert.Equal(t, tt.wantPublic, public)
	}
}

func TestHashedClientKey(t *testing.T) {
	r1 := httptest.NewRequest(http.MethodGet, "/", nil)
	r1.Header.Set("X-Forwarded-For", "192.0.2.1, 192.0.2.2")
	k1 := hashedClientKey(r1)
	assert.NotEmpty(t, k1)

	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.Header.Set("X-Forwarded-For", "192.0.2.1")
	k2 := hashedClientKey(r2)
	assert.Equal(t, k1, k2)

	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.RemoteAddr = "192.0.2.1:1234"
	k3 := hashedClientKey(r3)
	assert.Equal(t, k1, k3)

	r4 := httptest.NewRequest(http.MethodGet, "/", nil)
	r4.RemoteAddr = "192.0.2.1"
	k4 := hashedClientKey(r4)
	assert.Equal(t, k1, k4)
}

func TestServeHTTP_RateLimiting(t *testing.T) {
	svc := testSSOService(t)
	auth := mockAuth{userID: "u1"}

	// Client limit rejection
	limiter1 := mockLimiter{allowClient: false, retryClient: 5 * time.Second, allowGlobal: true}
	h1, err := NewHandlerWithLimiter(svc, auth, limiter1)
	require.NoError(t, err)

	req1 := httptest.NewRequest(http.MethodPost, "/v0/sso/discover", strings.NewReader(`{}`))
	rec1 := httptest.NewRecorder()
	h1.ServeHTTP(rec1, req1)
	assert.Equal(t, http.StatusTooManyRequests, rec1.Code)
	assert.Equal(t, "5", rec1.Header().Get("Retry-After"))

	// Global limit rejection
	limiter2 := mockLimiter{allowClient: true, allowGlobal: false, retryGlobal: 10 * time.Second}
	h2, err := NewHandlerWithLimiter(svc, auth, limiter2)
	require.NoError(t, err)

	req2 := httptest.NewRequest(http.MethodPost, "/v0/sso/discover", strings.NewReader(`{}`))
	rec2 := httptest.NewRecorder()
	h2.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusTooManyRequests, rec2.Code)
	assert.Equal(t, "10", rec2.Header().Get("Retry-After"))
}

func TestWriteErrorAndSafeError(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
	}{
		{facade4sso.ErrInvalidInput, http.StatusBadRequest},
		{facade4sso.ErrInvalidFlow, http.StatusBadRequest},
		{facade4sso.ErrNotFound, http.StatusNotFound},
		{facade4sso.ErrForbidden, http.StatusForbidden},
		{facade4sso.ErrDomainClaimed, http.StatusConflict},
		{facade4sso.ErrIdentityClaimed, http.StatusConflict},
		{errors.New("generic"), http.StatusInternalServerError},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		writeError(rec, tt.err)
		assert.Equal(t, tt.wantStatus, rec.Code)
	}

	assert.Equal(t, facade4sso.ErrInvalidFlow.Error(), safeError(facade4sso.ErrInvalidFlow))
	assert.Equal(t, "account email is not confirmed", safeError(facade4sso.ErrAccountEmailUnconfirmed))
	assert.Equal(t, "enterprise identity validation failed", safeError(errors.New("other")))
}

func TestRequireUser(t *testing.T) {
	svc := testSSOService(t)

	// Auth error
	h1, _ := NewHandler(svc, mockAuth{err: errors.New("auth fail")})
	rec1 := httptest.NewRecorder()
	uid, ok := h1.requireUser(rec1, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.False(t, ok)
	assert.Empty(t, uid)
	assert.Equal(t, http.StatusUnauthorized, rec1.Code)

	// Whitespace userID
	h2, _ := NewHandler(svc, mockAuth{userID: "   "})
	rec2 := httptest.NewRecorder()
	uid, ok = h2.requireUser(rec2, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.False(t, ok)
	assert.Empty(t, uid)
	assert.Equal(t, http.StatusUnauthorized, rec2.Code)

	// Valid user
	h3, _ := NewHandler(svc, mockAuth{userID: "u1"})
	rec3 := httptest.NewRecorder()
	uid, ok = h3.requireUser(rec3, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.True(t, ok)
	assert.Equal(t, "u1", uid)
}

func TestDecode(t *testing.T) {
	// Not JSON content type
	req1 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	req1.Header.Set("Content-Type", "text/plain")
	rec1 := httptest.NewRecorder()
	var val struct{}
	assert.False(t, decode(rec1, req1, &val))
	assert.Equal(t, http.StatusUnsupportedMediaType, rec1.Code)

	// Bad JSON
	req2 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`invalid json`))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	assert.False(t, decode(rec2, req2, &val))
	assert.Equal(t, http.StatusBadRequest, rec2.Code)

	// Valid JSON
	req3 := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`))
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	assert.True(t, decode(rec3, req3, &val))
}

func TestHandler_Endpoints(t *testing.T) {
	store := facade4sso.NewMemoryStore()
	svc := testSSOServiceWithStore(t, store)
	auth := mockAuth{userID: "uid-owner"}
	h, err := NewHandler(svc, auth)
	require.NoError(t, err)

	unauthH, err := NewHandler(svc, mockAuth{err: errors.New("unauth")})
	require.NoError(t, err)

	// getConfig
	t.Run("getConfig", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodGet, "/v0/sso/config?spaceID=s1", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.getConfig(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		req := httptest.NewRequest(http.MethodGet, "/v0/sso/config?spaceID=s1", nil)
		rec := httptest.NewRecorder()
		h.getConfig(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	// saveConfig
	t.Run("saveConfig", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodPost, "/v0/sso/config", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.saveConfig(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/config", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.saveConfig(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/config", strings.NewReader(`{"spaceID":"s1"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.saveConfig(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	// domainChallenge
	t.Run("domainChallenge", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/challenge", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.domainChallenge(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/challenge", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.domainChallenge(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/challenge", strings.NewReader(`{"spaceID":"s1","emailDomain":"acme.test","protocol":"oidc"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.domainChallenge(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	// verifyDomain
	t.Run("verifyDomain", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/verify", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.verifyDomain(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/verify", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.verifyDomain(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/domain/verify", strings.NewReader(`{"spaceID":"s1"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.verifyDomain(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	// disableConfig
	t.Run("disableConfig", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodPost, "/v0/sso/config/disable", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.disableConfig(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/config/disable", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.disableConfig(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		hFresh, _ := NewHandler(testSSOService(t), auth)
		req := httptest.NewRequest(http.MethodPost, "/v0/sso/config/disable", strings.NewReader(`{"spaceID":"space_clean"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		hFresh.disableConfig(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	// deleteConfig
	t.Run("deleteConfig", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodDelete, "/v0/sso/config?spaceID=space_clean", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.deleteConfig(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		hFresh, _ := NewHandler(testSSOService(t), auth)
		req := httptest.NewRequest(http.MethodDelete, "/v0/sso/config?spaceID=space_clean", nil)
		rec := httptest.NewRecorder()
		hFresh.deleteConfig(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	// startActivation
	t.Run("startActivation", func(t *testing.T) {
		reqUnauth := httptest.NewRequest(http.MethodPost, "/v0/sso/activation/start", nil)
		recUnauth := httptest.NewRecorder()
		unauthH.startActivation(recUnauth, reqUnauth)
		assert.Equal(t, http.StatusUnauthorized, recUnauth.Code)

		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/activation/start", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.startActivation(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/activation/start", strings.NewReader(`{"spaceID":"space_clean","applicationBaseURL":"https://app.test"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.startActivation(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	// startLogin
	t.Run("startLogin", func(t *testing.T) {
		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/login/start", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.startLogin(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/login/start", strings.NewReader(`{"email":"alice@acme.test"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.startLogin(rec, req)
		assert.Equal(t, http.StatusNotFound, rec.Code)
	})

	// callback
	t.Run("callback", func(t *testing.T) {
		hFresh, _ := NewHandler(svc, auth)
		// Valid flow
		_, err := svc.SaveConfig(context.Background(), "uid-owner", dto4sso.ConfigRequest{
			SpaceID: "s_call", EmailDomain: "acme.test", Issuer: "https://idp.test", ClientID: "cid", ClientSecret: "sec",
		})
		require.NoError(t, err)
		started, err := svc.StartActivation(context.Background(), "uid-owner", "s_call")
		require.NoError(t, err)
		state := strings.TrimPrefix(started.AuthorizationURL, "https://idp.test/auth?state=")

		reqOk := httptest.NewRequest(http.MethodGet, "/v0/sso/callback?state="+state+"&code=abc", nil)
		recOk := httptest.NewRecorder()
		hFresh.callback(recOk, reqOk)
		assert.Equal(t, http.StatusSeeOther, recOk.Code)

		// Invalid flow
		reqErr := httptest.NewRequest(http.MethodGet, "/v0/sso/callback?state=invalid&code=abc", nil)
		recErr := httptest.NewRecorder()
		hFresh.callback(recErr, reqErr)
		assert.Equal(t, http.StatusBadRequest, recErr.Code)
	})

	// samlMetadata
	t.Run("samlMetadata", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v0/sso/saml/metadata", nil)
		rec := httptest.NewRecorder()
		h.samlMetadata(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "application/samlmetadata+xml", rec.Header().Get("Content-Type"))

		// With error
		svcErr := testSSOService(t, func(opts *facade4sso.Options) {
			opts.SAML = fakeSAML{err: errors.New("saml metadata error")}
		})
		hErr, _ := NewHandler(svcErr, auth)
		recErr := httptest.NewRecorder()
		hErr.samlMetadata(recErr, req)
		assert.Equal(t, http.StatusInternalServerError, recErr.Code)
	})

	// samlACS
	t.Run("samlACS", func(t *testing.T) {
		storeFresh := facade4sso.NewMemoryStore()
		svcFresh := testSSOServiceWithStore(t, storeFresh)
		hFresh, err := NewHandler(svcFresh, auth)
		require.NoError(t, err)

		now := time.Now()
		cfg := dbo4sso.Config{
			SpaceID: "s_saml", Protocol: const4sso.ProtocolSAML, Status: const4sso.StatusConfigured,
			EmailDomains: []string{"acme.test"}, Version: 1, SAMLIDPEntityID: "https://idp.test",
			SAMLIDPMetadataXML: "<metadata/>",
			UpdatedAt:          now, UpdatedByUserID: "uid-owner",
			DomainVerification: &dbo4sso.DomainVerification{
				RecordName:       "_sneat-sso.acme.test",
				RecordValue:      "val",
				RequestedAt:      now,
				VerifiedAt:       &now,
				VerifiedByUserID: "uid-owner",
			},
		}
		require.NoError(t, storeFresh.SaveConfig(context.Background(), cfg))
		startedSAML, err := svcFresh.StartActivation(context.Background(), "uid-owner", "s_saml")
		require.NoError(t, err)
		stateSAML := strings.TrimPrefix(startedSAML.AuthorizationURL, "https://idp.test/saml/auth?state=")

		// Valid SAML ACS
		reqOk := httptest.NewRequest(http.MethodPost, "/v0/sso/saml/acs", strings.NewReader("RelayState="+stateSAML))
		reqOk.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recOk := httptest.NewRecorder()
		hFresh.samlACS(recOk, reqOk)
		assert.Equal(t, http.StatusSeeOther, recOk.Code)

		// Invalid SAML ACS
		reqErr := httptest.NewRequest(http.MethodPost, "/v0/sso/saml/acs", strings.NewReader("SAMLResponse=invalid"))
		reqErr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recErr := httptest.NewRecorder()
		hFresh.samlACS(recErr, reqErr)
		assert.Equal(t, http.StatusBadRequest, recErr.Code)
	})

	// exchange
	t.Run("exchange", func(t *testing.T) {
		reqBad := httptest.NewRequest(http.MethodPost, "/v0/sso/session/exchange", strings.NewReader("bad"))
		reqBad.Header.Set("Content-Type", "text/plain")
		recBad := httptest.NewRecorder()
		h.exchange(recBad, reqBad)
		assert.Equal(t, http.StatusUnsupportedMediaType, recBad.Code)

		req := httptest.NewRequest(http.MethodPost, "/v0/sso/session/exchange", strings.NewReader(`{"code":"abc"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.exchange(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	// writeResult success
	t.Run("writeResult_success", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeResult(rec, dto4sso.DiscoverResponse{}, nil)
		assert.Equal(t, http.StatusOK, rec.Code)
	})
}
