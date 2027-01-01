// Copyright 2027 Sneat.app

package api4sso

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
)

type unconfirmedUsers struct{ fakeUsers }

func (unconfirmedUsers) FindByEmail(context.Context, string) (string, bool, error) {
	return "", false, fmt.Errorf("private host detail: %w", facade4sso.ErrAccountEmailUnconfirmed)
}

// loginTrust also returns the evidence that a login, unlike an activation, needs.
type loginTrust struct{ fakeTrust }

func (loginTrust) Verify(context.Context, dbo4sso.Config, oidc4sso.Identity, string, string) (oidc4sso.TrustEvidence, error) {
	return oidc4sso.TrustEvidence{Evidence: "test", EmailTrusted: true}, nil
}

// Both ways back from a company's identity provider must answer with the coded
// refusal and must not send the browser on to the app.
func TestCallbacksRefuseUnconfirmedAccountEmail(t *testing.T) {
	now := time.Now()
	for protocol, request := range map[string]func(state string) *http.Request{
		const4sso.ProtocolOIDC: func(state string) *http.Request {
			return httptest.NewRequest(http.MethodGet, "/v0/sso/callback?state="+url.QueryEscape(state)+"&code=abc", nil)
		},
		const4sso.ProtocolSAML: func(state string) *http.Request {
			r := httptest.NewRequest(http.MethodPost, "/v0/sso/saml/acs", strings.NewReader(url.Values{"RelayState": {state}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			return r
		},
	} {
		t.Run(protocol, func(t *testing.T) {
			ctx := context.Background()
			store := facade4sso.NewMemoryStore()
			service := testSSOServiceWithStore(t, store, func(opts *facade4sso.Options) {
				opts.Users, opts.Trust = unconfirmedUsers{}, loginTrust{}
			})
			handler, err := NewHandler(service, mockAuth{userID: "uid-owner"})
			require.NoError(t, err)
			serve := func(authorizationURL string) *httptest.ResponseRecorder {
				parsed, parseErr := url.Parse(authorizationURL)
				require.NoError(t, parseErr)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request(parsed.Query().Get("state")))
				return response
			}
			if protocol == const4sso.ProtocolSAML {
				require.NoError(t, store.SaveConfig(ctx, dbo4sso.Config{
					SpaceID: "s1", Protocol: protocol, Status: const4sso.StatusConfigured, EmailDomains: []string{"acme.test"},
					Version: 1, SAMLIDPEntityID: "https://idp.test", SAMLIDPMetadataXML: "<metadata/>",
					UpdatedAt: now, UpdatedByUserID: "uid-owner",
					DomainVerification: &dbo4sso.DomainVerification{
						RecordName: "_sneat-sso.acme.test", RecordValue: "val",
						RequestedAt: now, VerifiedAt: &now, VerifiedByUserID: "uid-owner",
					},
				}))
			} else {
				_, err = service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
					SpaceID: "s1", EmailDomain: "acme.test", Issuer: "https://idp.test", ClientID: "cid", ClientSecret: "sec",
				})
				require.NoError(t, err)
			}
			activation, err := service.StartActivation(ctx, "uid-owner", "s1")
			require.NoError(t, err)
			require.Equal(t, http.StatusSeeOther, serve(activation.AuthorizationURL).Code)
			login, err := service.StartLogin(ctx, "alice@acme.test")
			require.NoError(t, err)

			response := serve(login.AuthorizationURL)

			assert.Equal(t, http.StatusConflict, response.Code)
			assert.Empty(t, response.Header().Get("Location"))
			assert.NotContains(t, response.Body.String(), "private")
			assert.Contains(t, response.Body.String(), "sso_account_email_unconfirmed")
			assert.Contains(t, response.Body.String(), "contact support")
		})
	}
}
