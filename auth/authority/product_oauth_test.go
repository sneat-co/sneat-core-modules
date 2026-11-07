// Copyright 2026 Sneat.app

package authority

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/api4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

func ownedOAuthConfig() ProductOAuthConfig {
	return ProductOAuthConfig{Pepper: bytes.Repeat([]byte{42}, 32), Web: api4oauth.FirebaseWebConfig{
		APIKey: "owned-api-config", AuthDomain: "auth.example", ProjectID: "owned-fixture", AppID: "owned-app", MessagingSenderID: "owned-sender", OriginSecret: bytes.Repeat([]byte{43}, 32),
	}}
}

func authorityOAuthRequest(t *testing.T, p *ProductOAuth, method, path, mediaType, bearer string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "https://auth.example"+sneatauth.ProductDelegationPath+path, body)
	if mediaType != "" {
		req.Header.Set("Content-Type", mediaType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	p.Handler().ServeHTTP(w, req)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	return w
}

func ownedDeviceToken(t *testing.T, p *ProductOAuth) facade4oauth.TokenResponse {
	return ownedDeviceTokenScopes(t, p, "")
}

func ownedDeviceTokenScopes(t *testing.T, p *ProductOAuth, scopes string) facade4oauth.TokenResponse {
	t.Helper()
	return ownedDeviceTokenClientScopes(t, p, const4oauth.ClientIDDataTugAuthorityCLI, scopes)
}

func ownedDeviceTokenClientScopes(t *testing.T, p *ProductOAuth, client, scopes string) facade4oauth.TokenResponse {
	t.Helper()
	w := authorityOAuthRequest(t, p, http.MethodPost, "/oauth/device/code", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"client_id": {client}, "scope": {scopes}}.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var start facade4oauth.DeviceStartResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &start))
	decision, err := json.Marshal(map[string]string{"user_code": start.UserCode, "decision": "approve"})
	require.NoError(t, err)
	w = authorityOAuthRequest(t, p, http.MethodPost, "/oauth/device/decision", "application/json", "owned.fixture.token", bytes.NewReader(decision))
	require.Equal(t, http.StatusOK, w.Code)
	w = authorityOAuthRequest(t, p, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"grant_type": {const4oauth.DeviceGrantType}, "client_id": {client}, "device_code": {start.DeviceCode}}.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var token facade4oauth.TokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &token))
	require.Equal(t, sneatauth.ProductDelegationFamily, token.CredentialFamily)
	require.Equal(t, "Bearer", token.TokenType)
	return token
}

func TestAuthorityProductOAuthHTTPBothGrantsAndScopedRead(t *testing.T) {
	s, db, native := fixture(t)
	now := native.AuthTime
	s.config.Now = func() time.Time { return now }
	nativeCalls := 0
	verifierPort := s.config.Verifier
	s.config.Verifier = verifierFunc(func(ctx context.Context, bearer string) (NativeIdentity, error) {
		nativeCalls++
		return verifierPort.VerifyNativeIdentity(ctx, bearer)
	})
	contributor(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	created, err := s.CreateSpace(context.Background(), a, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeCompany, Title: "Owned product Space", RequestID: "owned-product-space"})
	require.NoError(t, err)
	created.Space.Data.Modules = []string{"datatug"}
	put(t, db, created.Space.Key, created.Space.Data)
	p, err := s.NewProductOAuth(ownedOAuthConfig())
	require.NoError(t, err)
	for _, old := range []string{const4oauth.ClientIDDataTugCLI, const4oauth.ClientIDDataTugWeb, const4oauth.ClientIDSneatCLI, const4oauth.ClientIDSneatWeb} {
		w := authorityOAuthRequest(t, p, http.MethodPost, "/oauth/device/code", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"client_id": {old}}.Encode()))
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
	token := ownedDeviceToken(t, p)
	digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
	require.NoError(t, err)
	principal, err := p.Lookup(context.Background(), digest)
	require.NoError(t, err)
	require.Equal(t, a.AuthorityID(), principal.UserID)
	require.NotEqual(t, native.FirebaseUID, principal.UserID)
	require.Equal(t, const4oauth.ClientIDDataTugAuthorityCLI, principal.Audience)
	w := authorityOAuthRequest(t, p, http.MethodGet, "/oauth/userinfo", "", token.AccessToken, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var info facade4oauth.UserInfoResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &info))
	require.Equal(t, a.AuthorityID(), info.Subject)

	verifier := strings.Repeat("v", 43)
	hash := sha256.Sum256([]byte(verifier))
	redirect := "https://datatug.app/auth/callback"
	form := url.Values{"client_id": {const4oauth.ClientIDDataTugAuthorityWeb}, "redirect_uri": {redirect}, "state": {"owned-state"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"}}
	w = authorityOAuthRequest(t, p, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "owned.fixture.token", strings.NewReader(form.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var code facade4oauth.AuthorizeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &code))
	w = authorityOAuthRequest(t, p, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"grant_type": {const4oauth.AuthorizationGrant}, "client_id": {const4oauth.ClientIDDataTugAuthorityWeb}, "code": {code.Code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var webToken facade4oauth.TokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &webToken))
	webDigest, err := sneatauth.ProductDelegationDigest(webToken.AccessToken)
	require.NoError(t, err)
	webPrincipal, err := p.Lookup(context.Background(), webDigest)
	require.NoError(t, err)
	require.Equal(t, a.AuthorityID(), webPrincipal.UserID)
	require.Equal(t, const4oauth.ClientIDDataTugAuthorityWeb, webPrincipal.ClientID)
	before := nativeCalls
	for _, path := range []string{"/oauth/device/decision", "/oauth/authorize"} {
		w = authorityOAuthRequest(t, p, http.MethodPost, path, "application/json", token.AccessToken, strings.NewReader("{}"))
		require.Equal(t, http.StatusUnauthorized, w.Code)
	}
	for _, path := range []string{"/v0/users/link_auth_account", "/api4debtus/auth/sign-in", "/v0/users/merge"} {
		w = authorityOAuthRequest(t, p, http.MethodPost, path, "application/json", token.AccessToken, strings.NewReader("{}"))
		require.Equal(t, http.StatusNotFound, w.Code)
	}
	require.Equal(t, before, nativeCalls, "product credential must not reach native verification or generic minting routes")

	// Read evidence has no ambient native/generic identity and becomes unusable
	// when the callback ends. Namespace and actual membership share its session.
	input := sneatauth.NewContextWithAuthToken(contract4authority.WithAdmission(context.Background(), a), &sneatauth.Token{UID: native.FirebaseUID})
	var escaped ReadAuthority
	err = p.Read(input, token.AccessToken, func(ctx context.Context, reader dal.ReadSession, read ReadAuthority) error {
		escaped = read
		require.Equal(t, a.AuthorityID(), read.AuthorityID())
		require.Equal(t, principal.ExpiresAt, read.ValidUntil())
		require.Nil(t, sneatauth.AuthTokenFromContext(ctx))
		_, hasNative := contract4authority.FromContext(ctx)
		require.False(t, hasNative)
		require.NoError(t, read.VerifySpaceRealm(created.Space.ID))
		require.Equal(t, ErrDenied, read.VerifySpaceRealm("invalid/space"))
		require.Equal(t, ErrDenied, read.VerifySpaceRealm("unknownspace"))
		return new(facade4spaceus.CurrentSpaceAccessAuthority).VerifyCurrentMemberInSession(ctx, reader, created.Space.ID, "datatug", read.AuthorityID())
	})
	require.NoError(t, err)
	require.Empty(t, escaped.AuthorityID())
	require.True(t, escaped.ValidUntil().IsZero())
	require.Equal(t, ErrDenied, escaped.VerifySpaceRealm(created.Space.ID))
	_, remainsNative := contract4authority.FromContext(input)
	require.True(t, remainsNative)
	require.Equal(t, native.FirebaseUID, sneatauth.AuthTokenFromContext(input).UID)

	// Moving past native freshness does not turn a product read into native
	// admission or impose a five-minute navigation lifetime.
	now = native.AuthTime.Add(6 * time.Minute)
	require.NoError(t, p.Read(context.Background(), webToken.AccessToken, func(_ context.Context, _ dal.ReadSession, read ReadAuthority) error {
		require.Equal(t, a.AuthorityID(), read.AuthorityID())
		return nil
	}))
	_, _, err = s.AuthenticateBrowserAuthority(context.Background(), "owned.fixture.token")
	require.Equal(t, ErrDenied, err)
}
