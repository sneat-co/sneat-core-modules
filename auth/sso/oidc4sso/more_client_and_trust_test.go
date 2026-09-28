// Copyright 2026 Sneat.app

package oidc4sso

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(req *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGeneratePKCEVerifier(t *testing.T) {
	v := GeneratePKCEVerifier()
	assert.NotEmpty(t, v)
	assert.GreaterOrEqual(t, len(v), 43)
}

func TestDiscoveryFactory_New_Validation(t *testing.T) {
	ctx := context.Background()
	f := DiscoveryFactory{}

	// Missing fields
	_, err := f.New(ctx, ProviderConfig{})
	assert.ErrorContains(t, err, "OIDC provider configuration is incomplete")

	// Discovery failed
	_, err = f.New(ctx, ProviderConfig{
		Issuer: "https://127.0.0.1:65534", ClientID: "c", ClientSecret: "s", RedirectURL: "https://app.test",
	})
	assert.ErrorContains(t, err, "OIDC discovery failed")

	// Invalid auth endpoint
	var pAuthErr *httptest.Server
	pAuthErr = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{
			"issuer": pAuthErr.URL, "authorization_endpoint": "http://attacker.com/auth",
			"token_endpoint": pAuthErr.URL + "/token", "jwks_uri": pAuthErr.URL + "/jwks",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	defer pAuthErr.Close()

	_, err = (DiscoveryFactory{AllowPrivateNetworks: true}).New(ctx, ProviderConfig{
		Issuer: pAuthErr.URL, ClientID: "c", ClientSecret: "s", RedirectURL: "https://app.test",
	})
	assert.ErrorContains(t, err, "invalid OIDC authorization endpoint")

	// Invalid token endpoint
	var pTokenErr *httptest.Server
	pTokenErr = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, map[string]any{
			"issuer": pTokenErr.URL, "authorization_endpoint": pTokenErr.URL + "/auth",
			"token_endpoint": "http://attacker.com/token", "jwks_uri": pTokenErr.URL + "/jwks",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	defer pTokenErr.Close()

	_, err = (DiscoveryFactory{AllowPrivateNetworks: true}).New(ctx, ProviderConfig{
		Issuer: pTokenErr.URL, ClientID: "c", ClientSecret: "s", RedirectURL: "https://app.test",
	})
	assert.ErrorContains(t, err, "invalid OIDC token endpoint")
}

func TestExchangeAndVerify_EdgeCases(t *testing.T) {
	ctx := context.Background()

	// 1. Exchange failure (token endpoint returns 400)
	{
		p := newOIDCTestProvider(t)
		p.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				http.Error(w, "invalid_grant", http.StatusBadRequest)
				return
			}
			p.serveHTTP(w, r)
		})
		client := p.client(t)
		_, err := client.ExchangeAndVerify(ctx, "bad-code", "v", "expected-nonce")
		assert.ErrorContains(t, err, "exchange OIDC authorization code")
	}

	// 2. Token response missing id_token
	{
		p := newOIDCTestProvider(t)
		p.server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token" {
				writeTestJSON(w, map[string]any{
					"access_token": "token", "token_type": "Bearer", "expires_in": 3600,
				})
				return
			}
			p.serveHTTP(w, r)
		})
		client := p.client(t)
		_, err := client.ExchangeAndVerify(ctx, "code", "v", "expected-nonce")
		assert.ErrorContains(t, err, "did not contain an ID token")
	}

	// 3. Fallback to preferred_username when email is empty
	{
		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		p := &oidcTestProvider{
			key: key, wrongKey: key, audience: "datatug", nonce: "nonce1", expiresAt: time.Now().Add(time.Hour),
		}
		p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				writeTestJSON(w, map[string]any{
					"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
					"token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/jwks",
					"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
					"id_token_signing_alg_values_supported": []string{"RS256"},
				})
			case "/jwks":
				writeTestJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
					Key: &p.key.PublicKey, KeyID: "test-key", Algorithm: string(jose.RS256), Use: "sig",
				}}})
			case "/token":
				signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test-key"))
				rawTok, _ := jwt.Signed(signer).Claims(map[string]any{
					"iss": p.server.URL, "sub": "sub-1", "aud": "datatug",
					"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": "nonce1",
					"preferred_username": "pref-user@acme.test", "name": "Pref",
				}).Serialize()
				writeTestJSON(w, map[string]any{
					"access_token": "tok", "token_type": "Bearer", "expires_in": 3600, "id_token": rawTok,
				})
			}
		}))
		defer p.server.Close()
		p.tokenIssuer = p.server.URL

		client, err := (DiscoveryFactory{AllowPrivateNetworks: true}).New(ctx, ProviderConfig{
			Issuer: p.server.URL, ClientID: "datatug", ClientSecret: "secret", RedirectURL: "https://app.test/cb",
		})
		require.NoError(t, err)

		id, err := client.ExchangeAndVerify(ctx, "code", "v", "nonce1")
		require.NoError(t, err)
		assert.Equal(t, "pref-user@acme.test", id.Email)
	}

	// 4. Missing subject or email
	{
		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		p := &oidcTestProvider{
			key: key, wrongKey: key, audience: "datatug", nonce: "nonce1", expiresAt: time.Now().Add(time.Hour),
		}
		p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				writeTestJSON(w, map[string]any{
					"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
					"token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/jwks",
					"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
					"id_token_signing_alg_values_supported": []string{"RS256"},
				})
			case "/jwks":
				writeTestJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
					Key: &p.key.PublicKey, KeyID: "test-key", Algorithm: string(jose.RS256), Use: "sig",
				}}})
			case "/token":
				signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test-key"))
				rawTok, _ := jwt.Signed(signer).Claims(map[string]any{
					"iss": p.server.URL, "aud": "datatug",
					"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": "nonce1",
				}).Serialize()
				writeTestJSON(w, map[string]any{
					"access_token": "tok", "token_type": "Bearer", "expires_in": 3600, "id_token": rawTok,
				})
			}
		}))
		defer p.server.Close()
		p.tokenIssuer = p.server.URL

		client, err := (DiscoveryFactory{AllowPrivateNetworks: true}).New(ctx, ProviderConfig{
			Issuer: p.server.URL, ClientID: "datatug", ClientSecret: "secret", RedirectURL: "https://app.test/cb",
		})
		require.NoError(t, err)

		_, err = client.ExchangeAndVerify(ctx, "code", "v", "nonce1")
		assert.ErrorContains(t, err, "missing subject or email")
	}

	// 5. Claims decoding failure (e.g. email_verified is not a boolean)
	{
		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		p := &oidcTestProvider{
			key: key, wrongKey: key, audience: "datatug", nonce: "nonce1", expiresAt: time.Now().Add(time.Hour),
		}
		p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/openid-configuration":
				writeTestJSON(w, map[string]any{
					"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
					"token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/jwks",
					"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
					"id_token_signing_alg_values_supported": []string{"RS256"},
				})
			case "/jwks":
				writeTestJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
					Key: &p.key.PublicKey, KeyID: "test-key", Algorithm: string(jose.RS256), Use: "sig",
				}}})
			case "/token":
				signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test-key"))
				rawTok, _ := jwt.Signed(signer).Claims(map[string]any{
					"iss": p.server.URL, "sub": "sub-1", "aud": "datatug",
					"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(time.Hour).Unix(), "nonce": "nonce1",
					"email_verified": "not-a-bool",
				}).Serialize()
				writeTestJSON(w, map[string]any{
					"access_token": "tok", "token_type": "Bearer", "expires_in": 3600, "id_token": rawTok,
				})
			}
		}))
		defer p.server.Close()
		p.tokenIssuer = p.server.URL

		client, err := (DiscoveryFactory{AllowPrivateNetworks: true}).New(ctx, ProviderConfig{
			Issuer: p.server.URL, ClientID: "datatug", ClientSecret: "secret", RedirectURL: "https://app.test/cb",
		})
		require.NoError(t, err)

		_, err = client.ExchangeAndVerify(ctx, "code", "v", "nonce1")
		assert.ErrorContains(t, err, "decode verified OIDC claims")
	}
}

func TestDiscoveryHTTPClient_DialAndValidation(t *testing.T) {
	ctx := context.Background()

	// publicOIDCAddress
	assert.True(t, publicOIDCAddress(netip.MustParseAddr("8.8.8.8")))
	assert.False(t, publicOIDCAddress(netip.MustParseAddr("127.0.0.1")))
	assert.False(t, publicOIDCAddress(netip.MustParseAddr("10.0.0.1")))
	assert.False(t, publicOIDCAddress(netip.MustParseAddr("100.64.0.1")))

	// validateDiscoveredEndpoint edge cases
	assert.ErrorContains(t, validateDiscoveredEndpoint("://invalid-url", false), "absolute provider URL required")
	assert.ErrorContains(t, validateDiscoveredEndpoint("https://user:pass@host/path", false), "absolute provider URL required")

	// discoveryHTTPClient DialContext
	client := discoveryHTTPClient(false)
	transport := client.Transport.(*http.Transport)

	// Invalid address (split host port error)
	_, err := transport.DialContext(ctx, "tcp", "invalid-port")
	assert.ErrorContains(t, err, "invalid OIDC endpoint address")

	// Resolve error
	_, err = transport.DialContext(ctx, "tcp", "nonexistent.test.domain.invalid:443")
	assert.ErrorContains(t, err, "resolve OIDC endpoint")

	// Prohibited network (allowPrivate = false, address = 127.0.0.1)
	_, err = transport.DialContext(ctx, "tcp", "127.0.0.1:80")
	assert.ErrorContains(t, err, "OIDC endpoint resolves only to a prohibited network")

	// CheckRedirect
	req, _ := http.NewRequest(http.MethodGet, "https://idp.example.com", nil)
	assert.NoError(t, client.CheckRedirect(req, nil))

	reqBad, _ := http.NewRequest(http.MethodGet, "http://idp.example.com", nil)
	assert.Error(t, client.CheckRedirect(reqBad, nil))

	// AllowPrivate dial error (dialing a closed port on 127.0.0.1)
	clientPrivate := discoveryHTTPClient(true)
	transportPrivate := clientPrivate.Transport.(*http.Transport)
	_, err = transportPrivate.DialContext(ctx, "tcp", "127.0.0.1:1")
	assert.Error(t, err) // connection refused
}

func TestTrust_ParsingAndComposite(t *testing.T) {
	ctx := context.Background()

	// ParseTrustedPairs with whitespace and empty entries
	pairs, err := ParseTrustedPairs(" , https://idp1.test|acme.test,  , https://idp2.test|corp.test , ")
	require.NoError(t, err)
	assert.Len(t, pairs, 2)

	// ParseTrustedPairs invalid
	_, err = ParseTrustedPairs("invalid-no-pipe")
	assert.Error(t, err)

	_, err = ParseTrustedPairs("|domain.test")
	assert.Error(t, err)

	_, err = ParseTrustedPairs("https://idp.test|")
	assert.Error(t, err)

	// CompositeTrustVerifier.ValidateConfiguration
	cv := CompositeTrustVerifier{
		Generic: pairs,
	}

	// Entra issuer with Entra == nil
	entraCfg := dbo4sso.Config{Issuer: "https://login.microsoftonline.com/tenant-123/v2.0"}
	assert.ErrorContains(t, cv.ValidateConfiguration(entraCfg, "acme.test"), "microsoft Entra domain verifier is not configured")

	// Entra issuer with Entra != nil
	cv.Entra = &EntraDomainVerifier{}
	assert.NoError(t, cv.ValidateConfiguration(entraCfg, "acme.test"))

	// DNS-verified domain
	now := time.Now()
	dnsVerifiedCfg := dbo4sso.Config{
		Issuer: "https://idp-other.test",
		DomainVerification: &dbo4sso.DomainVerification{
			RecordName: "_sneat-sso.acme.test", RecordValue: "v", RequestedAt: now,
			VerifiedAt: &now, VerifiedByUserID: "u1",
		},
	}
	assert.NoError(t, cv.ValidateConfiguration(dnsVerifiedCfg, "acme.test"))

	// CompositeTrustVerifier.Verify
	// Entra with Entra == nil
	cvNilEntra := CompositeTrustVerifier{}
	_, err = cvNilEntra.Verify(ctx, entraCfg, Identity{}, "acme.test", "sec")
	assert.ErrorContains(t, err, "microsoft Entra domain verifier is not configured")

	// Entra tenant mismatch
	_, err = cv.Verify(ctx, entraCfg, Identity{TenantID: "wrong-tenant"}, "acme.test", "sec")
	assert.ErrorContains(t, err, "microsoft Entra tenant claim does not match")

	// DNS verified domain - unverified email
	_, err = cv.Verify(ctx, dnsVerifiedCfg, Identity{EmailVerifiedPresent: false}, "acme.test", "sec")
	assert.ErrorContains(t, err, "DNS-verified generic OIDC login requires email_verified=true")

	// DNS verified domain - verified email
	ev, err := cv.Verify(ctx, dnsVerifiedCfg, Identity{EmailVerifiedPresent: true, EmailVerified: true}, "acme.test", "sec")
	require.NoError(t, err)
	assert.Equal(t, "generic_oidc", ev.ProviderKind)
	assert.True(t, ev.EmailTrusted)

	// Fallback to Generic in ValidateConfiguration
	assert.NoError(t, cv.ValidateConfiguration(dbo4sso.Config{Issuer: "https://idp1.test"}, "acme.test"))

	// Fallback to Generic in Verify
	genericCfg := dbo4sso.Config{Issuer: "https://idp1.test"}
	evGeneric, err := cv.Verify(ctx, genericCfg, Identity{EmailVerifiedPresent: true, EmailVerified: true}, "acme.test", "sec")
	require.NoError(t, err)
	assert.Equal(t, "trusted_generic", evGeneric.ProviderKind)

	// Entra verify delegation
	cv.Entra = &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":"acme.test","isVerified":true}`)),
				}, nil
			}),
		},
	}
	evEntra, err := cv.Verify(ctx, entraCfg, Identity{TenantID: "tenant-123"}, "acme.test", "sec")
	require.NoError(t, err)
	assert.Equal(t, "entra", evEntra.ProviderKind)
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func TestEntraDomainVerifier_Verify(t *testing.T) {
	ctx := context.Background()
	tenantID := "11111111-2222-3333-4444-555555555555"
	issuer := "https://login.microsoftonline.com/" + tenantID + "/v2.0"
	cfg := dbo4sso.Config{
		Issuer:   issuer,
		ClientID: "client-id-1",
	}
	identity := Identity{TenantID: tenantID}

	// Invalid issuer or tenant
	v := &EntraDomainVerifier{}
	_, err := v.Verify(ctx, dbo4sso.Config{Issuer: "https://bad.issuer"}, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "invalid Microsoft Entra tenant identity")

	// Network error on token
	vErrToken := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return nil, errors.New("network token error")
			}),
		},
	}
	_, err = vErrToken.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "request Microsoft Graph token")

	// Token response non-200
	vToken401 := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Body:       io.NopCloser(strings.NewReader("unauthorized")),
				}, nil
			}),
		},
	}
	_, err = vToken401.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "token request returned HTTP 401")

	// Token response invalid JSON
	vTokenBadJSON := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("invalid-json")),
				}, nil
			}),
		},
	}
	_, err = vTokenBadJSON.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "microsoft Graph token response is invalid")

	// Graph domain network error
	vGraphErr := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return nil, errors.New("network graph error")
			}),
		},
	}
	_, err = vGraphErr.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "request Microsoft Graph domain")

	// Graph domain non-200
	vGraph404 := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}),
		},
	}
	_, err = vGraph404.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "microsoft Graph domain request returned HTTP 404")

	// Graph domain bad JSON
	vGraphBadJSON := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("bad-json")),
				}, nil
			}),
		},
	}
	_, err = vGraphBadJSON.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "decode Microsoft Graph domain")

	// Graph domain unverified or domain mismatch
	vGraphUnverified := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"id":"acme.test","isVerified":false}`)),
				}, nil
			}),
		},
	}
	_, err = vGraphUnverified.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "does not report the claimed domain as verified")

	// Graph domain success
	vSuccess := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if strings.Contains(req.URL.Path, "oauth2/v2.0/token") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
					}, nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(bytes.NewBufferString(`{"id":"acme.test","isVerified":true}`)),
				}, nil
			}),
		},
	}
	ev, err := vSuccess.Verify(ctx, cfg, identity, "acme.test", "sec")
	require.NoError(t, err)
	assert.Equal(t, "entra", ev.ProviderKind)
	assert.Equal(t, tenantID, ev.TenantID)
	assert.True(t, ev.EmailTrusted)

	// Default HTTPClient (HTTPClient == nil)
	vNilClient := &EntraDomainVerifier{HTTPClient: nil}
	_, err = vNilClient.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.Error(t, err)

	// Nil context in token request
	_, err = vSuccess.Verify(nil, cfg, identity, "acme.test", "sec") //nolint:staticcheck
	assert.Error(t, err)

	// Body read error in token response
	vErrBody := &EntraDomainVerifier{
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(errReader{}),
				}, nil
			}),
		},
	}
	_, err = vErrBody.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.ErrorContains(t, err, "read Microsoft Graph token response")

	// Graph URL with invalid control character
	vGraphBadURL := &EntraDomainVerifier{
		GraphURL: "http://bad\x7furl",
		HTTPClient: &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"token-xyz"}`)),
				}, nil
			}),
		},
	}
	_, err = vGraphBadURL.Verify(ctx, cfg, identity, "acme.test", "sec")
	assert.Error(t, err)
}
