package api4oauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dal4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type mutableVerifier struct {
	identity facade4oauth.VerifiedIdentity
	err      error
}

func (v *mutableVerifier) VerifyIDToken(context.Context, string) (facade4oauth.VerifiedIdentity, error) {
	return v.identity, v.err
}

func newTestService(t *testing.T) *facade4oauth.Service {
	t.Helper()
	store, err := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	service, err := facade4oauth.NewService(store, handlerIssuer{}, handlerVerifier{}, facade4oauth.Config{
		Pepper:       []byte("0123456789abcdef0123456789abcdef"),
		PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestFirebaseWebConfig_Validate(t *testing.T) {
	valid := testFirebaseWebConfig()
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid config, got: %v", err)
	}

	for _, mod := range []func(*FirebaseWebConfig){
		func(c *FirebaseWebConfig) { c.ProjectID = "wrong-project" },
		func(c *FirebaseWebConfig) { c.AuthDomain = "wrong-auth.com" },
		func(c *FirebaseWebConfig) { c.APIKey = "   " },
		func(c *FirebaseWebConfig) { c.AppID = "" },
		func(c *FirebaseWebConfig) { c.MessagingSenderID = "" },
	} {
		c := valid
		mod(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "must identify the shared Sneat project") {
			t.Fatalf("expected project/domain error, got: %v", err)
		}
	}

	// OriginSecret < 32 bytes
	{
		c := valid
		c.OriginSecret = []byte("short")
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "at least 32 bytes") {
			t.Fatalf("expected origin secret length error, got: %v", err)
		}
	}
}

func TestNewHandler_And_RegisterHTTPRoutes(t *testing.T) {
	service := newTestService(t)

	// service == nil
	if _, err := NewHandler(nil, testFirebaseWebConfig()); err == nil {
		t.Fatal("expected error on nil service")
	}

	// invalid web config
	badConfig := testFirebaseWebConfig()
	badConfig.ProjectID = "wrong"
	if _, err := NewHandler(service, badConfig); err == nil {
		t.Fatal("expected error on invalid web config")
	}

	// RegisterHTTPRoutes error
	err := RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {}, nil, testFirebaseWebConfig())
	if err == nil {
		t.Fatal("expected error when service is nil")
	}

	// RegisterHTTPRoutes success
	routes := make(map[string]bool)
	err = RegisterHTTPRoutes(func(method, path string, handler http.HandlerFunc) {
		routes[method+" "+path] = true
	}, service, testFirebaseWebConfig())
	if err != nil {
		t.Fatalf("unexpected error registering routes: %v", err)
	}
	if !routes["GET /device"] || !routes["OPTIONS /device"] {
		t.Fatal("expected /device GET and OPTIONS routes registered")
	}
}

func TestHostWithoutPort(t *testing.T) {
	if got := hostWithoutPort("auth.sneat.co:443"); got != "auth.sneat.co" {
		t.Fatalf("expected auth.sneat.co, got: %q", got)
	}
	if got := hostWithoutPort("auth.sneat.co"); got != "auth.sneat.co" {
		t.Fatalf("expected auth.sneat.co, got: %q", got)
	}
}

func TestDeviceCode_FormErrors(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	// Bad Content-Type
	req := newTestRequest(http.MethodPost, "/oauth/device/code", strings.NewReader("client_id=foo"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got: %d", w.Code)
	}

	// Bad form body
	req2 := newTestRequest(http.MethodPost, "/oauth/device/code", strings.NewReader("bad=%"))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got: %d", w2.Code)
	}
}

func TestDevicePreview_JSON(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	req := newTestRequest(http.MethodGet, "/device?user_code=UNKNOWN", nil)
	req.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unknown code, got: %d body=%s", w.Code, w.Body.String())
	}
}

func TestDeviceDecision_Branches(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	// Unauthenticated
	req := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"ABCD-EFGH","decision":"approve"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got: %d", w.Code)
	}

	// Authenticated but bad decision
	req2 := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"ABCD-EFGH","decision":"maybe"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer valid-token")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest || !strings.Contains(w2.Body.String(), "decision must be approve or deny") {
		t.Fatalf("expected bad decision error, got: %d body=%s", w2.Code, w2.Body.String())
	}

	// Authenticated with deny
	req3 := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"ABCD-EFGH","decision":"deny"}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Authorization", "Bearer valid-token")
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, req3)
	// Expect 401 invalid_grant because code doesn't exist
	if w3.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unknown user code, got: %d body=%s", w3.Code, w3.Body.String())
	}

	// Content-Type not JSON
	req4 := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"ABCD-EFGH","decision":"approve"}`))
	req4.Header.Set("Content-Type", "text/plain")
	req4.Header.Set("Authorization", "Bearer valid-token")
	w4 := httptest.NewRecorder()
	handler.ServeHTTP(w4, req4)
	if w4.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got: %d", w4.Code)
	}

	// Extra JSON values
	req5 := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"ABCD-EFGH","decision":"approve"} {"extra": 1}`))
	req5.Header.Set("Content-Type", "application/json")
	req5.Header.Set("Authorization", "Bearer valid-token")
	w5 := httptest.NewRecorder()
	handler.ServeHTTP(w5, req5)
	if w5.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for multiple JSON values, got: %d", w5.Code)
	}
}

func TestAuthorize_Branches(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	// Unauthenticated
	req := newTestRequest(http.MethodPost, "/oauth/authorize", strings.NewReader("client_id=sneat-web"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got: %d", w.Code)
	}

	// Authenticated with bad form
	req2 := newTestRequest(http.MethodPost, "/oauth/authorize", strings.NewReader("client_id=%"))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2.Header.Set("Authorization", "Bearer valid-token")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on bad form, got: %d", w2.Code)
	}
}

func TestToken_GrantTypes(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	// Unsupported grant type
	form := url.Values{"grant_type": {"password"}}
	req := newTestRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "unsupported_grant_type") {
		t.Fatalf("expected unsupported_grant_type, got: %d body=%s", w.Code, w.Body.String())
	}

	// Authorization code grant (with invalid code)
	form2 := url.Values{
		"grant_type":    {const4oauth.AuthorizationGrant},
		"client_id":     {"sneat-web"},
		"code":          {"invalid-code"},
		"redirect_uri":  {"https://sneat.co/callback"},
		"code_verifier": {"verifier"},
	}
	req2 := newTestRequest(http.MethodPost, "/oauth/token", strings.NewReader(form2.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid code, got: %d body=%s", w2.Code, w2.Body.String())
	}
}

func TestUserInfo(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	req := newTestRequest(http.MethodGet, "/oauth/userinfo", nil)
	req.Header.Set("Authorization", "Bearer invalid-access-token")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on invalid token, got: %d body=%s", w.Code, w.Body.String())
	}
}

func TestRevoke_Branches(t *testing.T) {
	service := newTestService(t)
	handler, _ := NewHandler(service, testFirebaseWebConfig())

	// Bad Content-Type
	req := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader("token=abc"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("expected 415, got: %d", w.Code)
	}

	// Unknown keys in form
	form1 := url.Values{"token": {"t1"}, "unknown": {"u1"}}
	req1 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form1.Encode()))
	req1.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, req1)
	if w1.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown keys, got: %d", w1.Code)
	}

	// Multi-value key
	form2 := url.Values{"token": {"t1", "t2"}}
	req2 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form2.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, req2)
	if w2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on multi-value key, got: %d", w2.Code)
	}

	// Invalid token_type_hint
	form3 := url.Values{"token": {"t1"}, "token_type_hint": {"refresh_token"}}
	req3 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form3.Encode()))
	req3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, req3)
	if w3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid token_type_hint, got: %d", w3.Code)
	}

	// Non-bearer authorization header
	form4 := url.Values{"token": {"t1"}}
	req4 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form4.Encode()))
	req4.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req4.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	w4 := httptest.NewRecorder()
	handler.ServeHTTP(w4, req4)
	if w4.Code != http.StatusBadRequest || !strings.Contains(w4.Body.String(), "authorization header is invalid") {
		t.Fatalf("expected authorization header invalid, got: %d body=%s", w4.Code, w4.Body.String())
	}

	// Token in both form and header
	req5 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(form4.Encode()))
	req5.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req5.Header.Set("Authorization", "Bearer header-token")
	w5 := httptest.NewRecorder()
	handler.ServeHTTP(w5, req5)
	if w5.Code != http.StatusBadRequest || !strings.Contains(w5.Body.String(), "exactly one location") {
		t.Fatalf("expected exactly one location error, got: %d body=%s", w5.Code, w5.Body.String())
	}

	// Token in neither
	emptyForm := url.Values{"client_id": {"c1"}}
	req6 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader(emptyForm.Encode()))
	req6.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w6 := httptest.NewRecorder()
	handler.ServeHTTP(w6, req6)
	if w6.Code != http.StatusBadRequest || !strings.Contains(w6.Body.String(), "exactly one location") {
		t.Fatalf("expected exactly one location error, got: %d body=%s", w6.Code, w6.Body.String())
	}

	// Token in header only (formToken == "") with valid grant, succeeds
	verifier := &mutableVerifier{}
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	svc, _ := facade4oauth.NewService(store, handlerIssuer{}, verifier, facade4oauth.Config{
		Pepper:       []byte("0123456789abcdef0123456789abcdef"),
		PublicOrigin: "https://auth.sneat.co",
	})
	ctx := context.Background()
	now := time.Now().UTC()
	codeID := "code123"
	_ = store.PutAuthorizationCode(ctx, codeID, dbo4oauth.AuthorizationCode{
		ClientID:      const4oauth.ClientIDDataTugCLI,
		Audience:      const4oauth.ClientIDDataTugCLI,
		Product:       "datatug",
		UserID:        "uid",
		RedirectURI:   "https://datatug.app/auth/callback",
		Scopes:        []string{"openid"},
		CodeChallenge: "challenge",
		CreatedAt:     now,
		ExpiresAt:     now.Add(10 * time.Minute),
		ConsumedAt:    &now,
	})
	verifier.identity = facade4oauth.VerifiedIdentity{
		UserID:   "uid",
		ClientID: const4oauth.ClientIDDataTugCLI,
		Audience: const4oauth.ClientIDDataTugCLI,
		Product:  "datatug",
		GrantID:  "web:" + codeID,
	}

	h, _ := NewHandler(svc, testFirebaseWebConfig())
	req7 := newTestRequest(http.MethodPost, "/oauth/revoke", strings.NewReader("client_id="+const4oauth.ClientIDDataTugCLI))
	req7.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req7.Header.Set("Authorization", "Bearer token-to-revoke")
	w7 := httptest.NewRecorder()
	h.ServeHTTP(w7, req7)
	if w7.Code != http.StatusOK {
		t.Fatalf("expected 200 on revoke, got: %d body=%s", w7.Code, w7.Body.String())
	}
}

func TestWriteResult_Errors(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
		wantCode   string
	}{
		{facade4oauth.ErrInvalidClient, http.StatusUnauthorized, "invalid_client"},
		{facade4oauth.ErrInvalidScope, http.StatusBadRequest, "invalid_scope"},
		{facade4oauth.ErrInvalidRedirectURI, http.StatusBadRequest, "invalid_request"},
		{facade4oauth.ErrAuthorizationPending, http.StatusBadRequest, "authorization_pending"},
		{facade4oauth.ErrSlowDown, http.StatusBadRequest, "slow_down"},
		{facade4oauth.ErrAuthorizationDenied, http.StatusBadRequest, "access_denied"},
		{facade4oauth.ErrExpired, http.StatusBadRequest, "expired_token"},
		{facade4oauth.ErrInvalidGrant, http.StatusUnauthorized, "invalid_grant"},
		{facade4oauth.ErrConflict, http.StatusConflict, "invalid_grant"},
		{errors.New("unexpected error"), http.StatusServiceUnavailable, "temporarily_unavailable"},
	}

	for _, tc := range tests {
		t.Run(tc.wantCode, func(t *testing.T) {
			w := httptest.NewRecorder()
			writeResult(w, nil, tc.err)
			if w.Code != tc.wantStatus {
				t.Fatalf("expected status %d, got: %d", tc.wantStatus, w.Code)
			}
			if !strings.Contains(w.Body.String(), tc.wantCode) {
				t.Fatalf("expected error code %s in body: %s", tc.wantCode, w.Body.String())
			}
		})
	}
}

func TestHandler_EdgeBranches(t *testing.T) {
	store, _ := dal4oauth.NewStore(sneatcoretesting.NewMemoryDB())
	svc, err := facade4oauth.NewService(store, handlerIssuer{}, &mutableVerifier{err: errors.New("unauthorized")}, facade4oauth.Config{
		Pepper:       []byte("0123456789abcdef0123456789abcdef"),
		PublicOrigin: "https://auth.sneat.co",
	})
	if err != nil {
		t.Fatal(err)
	}
	h, err := NewHandler(svc, testFirebaseWebConfig())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("deviceDecision_unauthorized", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/oauth/device/decision", strings.NewReader(`{"user_code":"123","decision":"approve"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("authorize_unauthorized", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/oauth/authorize", strings.NewReader("client_id=test"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", w.Code)
		}
	})

	t.Run("token_invalid_form", func(t *testing.T) {
		req := newTestRequest(http.MethodPost, "/oauth/token", strings.NewReader("client_id=test"))
		req.Header.Set("Content-Type", "text/plain")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("expected 415, got %d", w.Code)
		}
	})
}
