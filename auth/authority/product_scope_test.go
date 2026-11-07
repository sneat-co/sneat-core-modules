// Copyright 2026 Sneat.app

package authority

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

func TestAuthorityReadDeniesProfileOnlyTokensForBothBoundClients(t *testing.T) {
	s, _, _ := fixture(t)
	a, err := s.Enroll(context.Background(), "owned.fixture.token")
	require.NoError(t, err)
	p, err := s.NewProductOAuth(ownedOAuthConfig())
	require.NoError(t, err)
	device := ownedDeviceTokenScopes(t, p, "openid profile")
	verifier := strings.Repeat("p", 43)
	hash := sha256.Sum256([]byte(verifier))
	redirect := "https://datatug.app/auth/callback"
	form := url.Values{"client_id": {const4oauth.ClientIDDataTugAuthorityWeb}, "scope": {"openid profile"}, "redirect_uri": {redirect}, "state": {"owned-profile-only"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"}}
	w := authorityOAuthRequest(t, p, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "owned.fixture.token", strings.NewReader(form.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var code facade4oauth.AuthorizeResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &code))
	w = authorityOAuthRequest(t, p, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"grant_type": {const4oauth.AuthorizationGrant}, "client_id": {const4oauth.ClientIDDataTugAuthorityWeb}, "code": {code.Code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}.Encode()))
	require.Equal(t, http.StatusOK, w.Code)
	var web facade4oauth.TokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &web))
	for _, token := range []facade4oauth.TokenResponse{device, web} {
		digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
		require.NoError(t, err)
		principal, err := p.Lookup(context.Background(), digest)
		require.NoError(t, err)
		require.Equal(t, a.AuthorityID(), principal.UserID)
		require.ElementsMatch(t, []string{"openid", "profile"}, principal.Scopes)
		userinfo := authorityOAuthRequest(t, p, http.MethodGet, "/oauth/userinfo", "", token.AccessToken, nil)
		require.Equal(t, http.StatusOK, userinfo.Code)
		called := false
		err = p.Read(context.Background(), token.AccessToken, func(context.Context, dal.ReadSession, ReadAuthority) error { called = true; return nil })
		require.Equal(t, ErrDenied, err)
		require.False(t, called, "profile consent cannot authorize a domain read")
	}
}

func TestAuthorityDefaultScopesDoNotIssueUnrequestedWrite(t *testing.T) {
	for _, grant := range []string{"cli-device", "web-device", "web-code"} {
		client := const4oauth.ClientIDDataTugAuthorityCLI
		if grant != "cli-device" {
			client = const4oauth.ClientIDDataTugAuthorityWeb
		}
		for _, explicitWrite := range []bool{false, true} {
			t.Run(grant+map[bool]string{false: "/default", true: "/explicit-write"}[explicitWrite], func(t *testing.T) {
				s, _, _ := fixture(t)
				_, err := s.Enroll(t.Context(), "owned.fixture.token")
				require.NoError(t, err)
				product, err := s.NewProductOAuth(ownedOAuthConfig())
				require.NoError(t, err)
				var requested string
				if explicitWrite {
					requested = "openid profile datatug:projects:read datatug:projects:write"
				}
				var token facade4oauth.TokenResponse
				if grant != "web-code" {
					token = ownedDeviceTokenClientScopes(t, product, client, requested)
				} else {
					verifier := strings.Repeat("q", 43)
					hash := sha256.Sum256([]byte(verifier))
					redirect := "https://datatug.app/auth/callback"
					form := url.Values{"client_id": {client}, "redirect_uri": {redirect}, "state": {"owned-default-scope"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"}}
					if requested != "" {
						form.Set("scope", requested)
					}
					w := authorityOAuthRequest(t, product, http.MethodPost, "/oauth/authorize", "application/x-www-form-urlencoded", "owned.fixture.token", strings.NewReader(form.Encode()))
					require.Equal(t, http.StatusOK, w.Code)
					var code facade4oauth.AuthorizeResponse
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &code))
					w = authorityOAuthRequest(t, product, http.MethodPost, "/oauth/token", "application/x-www-form-urlencoded", "", strings.NewReader(url.Values{"grant_type": {const4oauth.AuthorizationGrant}, "client_id": {client}, "code": {code.Code}, "redirect_uri": {redirect}, "code_verifier": {verifier}}.Encode()))
					require.Equal(t, http.StatusOK, w.Code)
					require.NoError(t, json.Unmarshal(w.Body.Bytes(), &token))
				}
				expected := []string{"openid", "profile", "datatug:projects:read"}
				if explicitWrite {
					expected = append(expected, "datatug:projects:write")
				}
				require.ElementsMatch(t, expected, strings.Fields(token.Scope), "serialized token response changed requested consent")
				digest, err := sneatauth.ProductDelegationDigest(token.AccessToken)
				require.NoError(t, err)
				principal, err := product.Lookup(t.Context(), digest)
				require.NoError(t, err)
				require.ElementsMatch(t, expected, principal.Scopes, "stored token disagrees with serialized scope")
			})
		}
	}
}
