// Copyright 2026 Sneat.app

package oidc4sso

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
)

type oidcTestProvider struct {
	server       *httptest.Server
	key          *rsa.PrivateKey
	wrongKey     *rsa.PrivateKey
	audience     string
	nonce        string
	expiresAt    time.Time
	tokenIssuer  string
	wrongSigning bool
	verifierSeen bool
}

func newOIDCTestProvider(t *testing.T) *oidcTestProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcTestProvider{key: key, wrongKey: wrongKey, audience: "datatug", nonce: "expected-nonce", expiresAt: time.Now().Add(time.Hour)}
	p.server = httptest.NewServer(http.HandlerFunc(p.serveHTTP))
	p.tokenIssuer = p.server.URL
	t.Cleanup(p.server.Close)
	return p
}

func (p *oidcTestProvider) serveHTTP(response http.ResponseWriter, request *http.Request) {
	switch request.URL.Path {
	case "/.well-known/openid-configuration":
		writeTestJSON(response, map[string]any{
			"issuer": p.server.URL, "authorization_endpoint": p.server.URL + "/authorize",
			"token_endpoint": p.server.URL + "/token", "jwks_uri": p.server.URL + "/jwks",
			"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	case "/jwks":
		writeTestJSON(response, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
			Key: &p.key.PublicKey, KeyID: "test-key", Algorithm: string(jose.RS256), Use: "sig",
		}}})
	case "/token":
		_ = request.ParseForm()
		p.verifierSeen = request.Form.Get("code_verifier") != ""
		writeTestJSON(response, map[string]any{
			"access_token": "not-logged-access-token", "token_type": "Bearer", "expires_in": 3600, "id_token": p.idToken(),
		})
	default:
		http.NotFound(response, request)
	}
}

func (p *oidcTestProvider) idToken() string {
	key := p.key
	if p.wrongSigning {
		key = p.wrongKey
	}
	signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "test-key"))
	token, _ := jwt.Signed(signer).Claims(map[string]any{
		"iss": p.tokenIssuer, "sub": "alice-subject", "aud": p.audience,
		"iat": time.Now().Add(-time.Minute).Unix(), "exp": p.expiresAt.Unix(), "nonce": p.nonce,
		"email": "alice@acme.test", "email_verified": true, "name": "Alice",
	}).Serialize()
	return token
}

func (p *oidcTestProvider) client(t *testing.T) Client {
	t.Helper()
	client, err := (DiscoveryFactory{AllowPrivateNetworks: true}).New(context.Background(), ProviderConfig{
		Issuer: p.server.URL, ClientID: "datatug", ClientSecret: "secret", RedirectURL: "https://datatug.test/v0/sso/callback",
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestDiscoveryNetworkPolicy(t *testing.T) {
	for _, value := range []string{
		"https://127.0.0.1/authorize",
		"https://localhost/authorize",
		"https://169.254.169.254/metadata",
		"https://10.1.2.3/authorize",
		"https://100.64.0.1/authorize",
		"http://idp.example.com/authorize",
	} {
		if err := validateDiscoveredEndpoint(value, false); err == nil {
			t.Fatalf("unsafe OIDC endpoint accepted: %s", value)
		}
	}
	if err := validateDiscoveredEndpoint("https://idp.example.com/authorize", false); err != nil {
		t.Fatalf("public HTTPS OIDC endpoint rejected: %v", err)
	}
	if err := validateDiscoveredEndpoint("http://127.0.0.1:8080/authorize", true); err != nil {
		t.Fatalf("local test OIDC endpoint rejected: %v", err)
	}
}

func TestDiscoveryClientUsesPKCEAndValidatesToken(t *testing.T) {
	p := newOIDCTestProvider(t)
	client := p.client(t)
	authorizationURL, err := url.Parse(client.AuthorizationURL("state", "expected-nonce", "pkce-verifier"))
	if err != nil {
		t.Fatal(err)
	}
	if authorizationURL.Query().Get("code_challenge_method") != "S256" || authorizationURL.Query().Get("nonce") != "expected-nonce" {
		t.Fatalf("authorization URL does not contain PKCE and nonce: %s", authorizationURL)
	}
	identity, err := client.ExchangeAndVerify(context.Background(), "code", "pkce-verifier", "expected-nonce")
	if err != nil || identity.Subject != "alice-subject" || identity.Email != "alice@acme.test" || !identity.EmailVerified || !p.verifierSeen {
		t.Fatalf("valid ID token rejected: %+v, %v verifierSeen=%v", identity, err, p.verifierSeen)
	}
}

func TestDiscoveryClientRejectsBadNonceExpiredWrongAudienceIssuerAndSignature(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*oidcTestProvider)
	}{
		{name: "bad nonce", mutate: func(p *oidcTestProvider) { p.nonce = "wrong" }},
		{name: "expired", mutate: func(p *oidcTestProvider) { p.expiresAt = time.Now().Add(-time.Hour) }},
		{name: "wrong audience", mutate: func(p *oidcTestProvider) { p.audience = "another-client" }},
		{name: "wrong issuer", mutate: func(p *oidcTestProvider) { p.tokenIssuer = "https://evil.test" }},
		{name: "invalid signature", mutate: func(p *oidcTestProvider) { p.wrongSigning = true }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			p := newOIDCTestProvider(t)
			test.mutate(p)
			_, err := p.client(t).ExchangeAndVerify(context.Background(), "code", "verifier", "expected-nonce")
			if err == nil {
				t.Fatalf("%s token was accepted", test.name)
			}
		})
	}
}

func TestTrustedGenericPolicyAndEntraIssuerParsing(t *testing.T) {
	pairs, err := ParseTrustedPairs("https://idp.acme.test|acme.test")
	if err != nil {
		t.Fatal(err)
	}
	identity := Identity{EmailVerified: true, EmailVerifiedPresent: true}
	if err = pairs.ValidateConfiguration(testConfig("https://idp.acme.test"), "acme.test"); err != nil {
		t.Fatal(err)
	}
	if err = pairs.ValidateConfiguration(testConfig("https://attacker.test"), "acme.test"); err == nil {
		t.Fatal("untrusted generic issuer/domain configuration was accepted")
	}
	if _, err = pairs.Verify(context.Background(), testConfig("https://idp.acme.test"), identity, "acme.test", "secret"); err != nil {
		t.Fatal(err)
	}
	if _, err = pairs.Verify(context.Background(), testConfig("https://attacker.test"), identity, "acme.test", "secret"); err == nil {
		t.Fatal("untrusted generic issuer/domain pair was accepted")
	}
	identity.EmailVerified = false
	if _, err = pairs.Verify(context.Background(), testConfig("https://idp.acme.test"), identity, "acme.test", "secret"); err == nil {
		t.Fatal("unverified generic email was accepted")
	}
	if tenant, ok := EntraTenantID("https://login.microsoftonline.com/tenant-123/v2.0"); !ok || tenant != "tenant-123" {
		t.Fatalf("valid Entra issuer rejected: %q %v", tenant, ok)
	}
	for _, issuer := range []string{
		"https://login.microsoftonline.com/common/v2.0", "https://login.microsoftonline.com/organizations/v2.0", "http://login.microsoftonline.com/tenant/v2.0",
	} {
		if _, ok := EntraTenantID(issuer); ok {
			t.Fatalf("unsafe Entra issuer accepted: %s", issuer)
		}
	}
}

func writeTestJSON(response http.ResponseWriter, value any) {
	response.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(response).Encode(value)
}

func testConfig(issuer string) dbo4sso.Config {
	return dbo4sso.Config{Issuer: strings.TrimRight(issuer, "/")}
}
