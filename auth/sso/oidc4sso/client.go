// Copyright 2026 Sneat.app

package oidc4sso

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

type ProviderConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
}

type Identity struct {
	Issuer               string
	Subject              string
	Email                string
	EmailVerified        bool
	EmailVerifiedPresent bool
	Name                 string
	TenantID             string
}

type Client interface {
	AuthorizationURL(state, nonce, pkceVerifier string) string
	ExchangeAndVerify(ctx context.Context, code, pkceVerifier, expectedNonce string) (Identity, error)
}

type Factory interface {
	New(ctx context.Context, config ProviderConfig) (Client, error)
}

type DiscoveryFactory struct {
	// AllowPrivateNetworks exists only for loopback-based local tests. Production
	// discovery and token/JWKS requests reject local, private, link-local, and
	// reserved destinations to prevent a configured issuer becoming an SSRF
	// primitive.
	AllowPrivateNetworks bool
	HTTPClient           *http.Client
}

func (f DiscoveryFactory) New(ctx context.Context, config ProviderConfig) (Client, error) {
	if config.Issuer == "" || config.ClientID == "" || config.ClientSecret == "" || config.RedirectURL == "" {
		return nil, errors.New("OIDC provider configuration is incomplete")
	}
	httpClient := f.HTTPClient
	if httpClient == nil {
		httpClient = discoveryHTTPClient(f.AllowPrivateNetworks)
	}
	ctx = oidc.ClientContext(ctx, httpClient)
	provider, err := oidc.NewProvider(ctx, config.Issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery failed: %w", err)
	}
	endpoint := provider.Endpoint()
	if err = validateDiscoveredEndpoint(endpoint.AuthURL, f.AllowPrivateNetworks); err != nil {
		return nil, fmt.Errorf("invalid OIDC authorization endpoint: %w", err)
	}
	if err = validateDiscoveredEndpoint(endpoint.TokenURL, f.AllowPrivateNetworks); err != nil {
		return nil, fmt.Errorf("invalid OIDC token endpoint: %w", err)
	}
	return &discoveryClient{
		oauth2: oauth2.Config{
			ClientID:     config.ClientID,
			ClientSecret: config.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  config.RedirectURL,
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		},
		verifier:   provider.Verifier(&oidc.Config{ClientID: config.ClientID}),
		httpClient: httpClient,
	}, nil
}

type discoveryClient struct {
	oauth2     oauth2.Config
	verifier   *oidc.IDTokenVerifier
	httpClient *http.Client
}

func GeneratePKCEVerifier() string {
	return oauth2.GenerateVerifier()
}

func (c *discoveryClient) AuthorizationURL(state, nonce, pkceVerifier string) string {
	return c.oauth2.AuthCodeURL(
		state,
		oauth2.SetAuthURLParam("nonce", nonce),
		oauth2.S256ChallengeOption(pkceVerifier),
	)
}

func (c *discoveryClient) ExchangeAndVerify(ctx context.Context, code, pkceVerifier, expectedNonce string) (Identity, error) {
	ctx = oidc.ClientContext(ctx, c.httpClient)
	token, err := c.oauth2.Exchange(ctx, code, oauth2.VerifierOption(pkceVerifier))
	if err != nil {
		return Identity{}, fmt.Errorf("exchange OIDC authorization code: %w", err)
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return Identity{}, errors.New("OIDC token response did not contain an ID token")
	}
	idToken, err := c.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return Identity{}, fmt.Errorf("verify OIDC ID token: %w", err)
	}
	var claims struct {
		Nonce             string `json:"nonce"`
		Email             string `json:"email"`
		EmailVerified     *bool  `json:"email_verified"`
		PreferredUsername string `json:"preferred_username"`
		Name              string `json:"name"`
		TenantID          string `json:"tid"`
	}
	if err = idToken.Claims(&claims); err != nil {
		return Identity{}, fmt.Errorf("decode verified OIDC claims: %w", err)
	}
	if expectedNonce == "" || claims.Nonce != expectedNonce {
		return Identity{}, errors.New("OIDC nonce mismatch")
	}
	email := claims.Email
	if email == "" {
		email = claims.PreferredUsername
	}
	identity := Identity{
		Issuer:   idToken.Issuer,
		Subject:  idToken.Subject,
		Email:    email,
		Name:     claims.Name,
		TenantID: claims.TenantID,
	}
	if claims.EmailVerified != nil {
		identity.EmailVerifiedPresent = true
		identity.EmailVerified = *claims.EmailVerified
	}
	if identity.Subject == "" || identity.Email == "" {
		return Identity{}, errors.New("OIDC identity is missing subject or email")
	}
	return identity, nil
}

func discoveryHTTPClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid OIDC endpoint address: %w", err)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("resolve OIDC endpoint: %w", err)
		}
		var lastErr error
		for _, ip := range ips {
			if !allowPrivate && !publicOIDCAddress(ip) {
				continue
			}
			connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errors.New("OIDC endpoint resolves only to a prohibited network")
	}
	return &http.Client{
		Transport: transport,
		Timeout:   20 * time.Second,
		CheckRedirect: func(request *http.Request, _ []*http.Request) error {
			return validateDiscoveredEndpoint(request.URL.String(), allowPrivate)
		},
	}
}

func validateDiscoveredEndpoint(value string, allowPrivate bool) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return errors.New("absolute provider URL required")
	}
	if parsed.Scheme == "https" {
		if !allowPrivate && isLoopbackName(parsed.Hostname()) {
			return errors.New("provider URL cannot target a loopback network")
		}
		if ip := net.ParseIP(parsed.Hostname()); ip != nil && !allowPrivate {
			address, ok := netip.AddrFromSlice(ip)
			if !ok || !publicOIDCAddress(address) {
				return errors.New("provider URL cannot target a private or reserved network")
			}
		}
		return nil
	}
	if allowPrivate && parsed.Scheme == "http" && isLoopbackName(parsed.Hostname()) {
		return nil
	}
	return errors.New("HTTPS provider URL required")
}

func publicOIDCAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() {
		return false
	}
	for _, prefix := range prohibitedOIDCPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

func isLoopbackName(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

var prohibitedOIDCPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}
