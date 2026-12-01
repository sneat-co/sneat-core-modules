// Copyright 2026 Sneat.app

package oidc4sso

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
)

type TrustEvidence struct {
	ProviderKind string
	TenantID     string
	Evidence     string
	EmailTrusted bool
}

type TrustVerifier interface {
	ValidateConfiguration(config dbo4sso.Config, domain string) error
	Verify(ctx context.Context, config dbo4sso.Config, identity Identity, domain, clientSecret string) (TrustEvidence, error)
}

type TrustedPairs map[string][]string

func (pairs TrustedPairs) ValidateConfiguration(config dbo4sso.Config, domain string) error {
	if !slices.Contains(pairs[config.Issuer], domain) {
		return errors.New("generic OIDC issuer/domain pair is not trusted by the Sneat operator")
	}
	return nil
}

func (pairs TrustedPairs) Verify(_ context.Context, config dbo4sso.Config, identity Identity, domain, _ string) (TrustEvidence, error) {
	if err := pairs.ValidateConfiguration(config, domain); err != nil {
		return TrustEvidence{}, err
	}
	if !identity.EmailVerifiedPresent || !identity.EmailVerified {
		return TrustEvidence{}, errors.New("trusted generic OIDC login requires email_verified=true")
	}
	return TrustEvidence{ProviderKind: "trusted_generic", Evidence: "operator_allowlist", EmailTrusted: true}, nil
}

func ParseTrustedPairs(value string) (TrustedPairs, error) {
	pairs := TrustedPairs{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		issuer, domain, ok := strings.Cut(item, "|")
		issuer = strings.TrimSpace(issuer)
		domain = strings.ToLower(strings.TrimSpace(domain))
		if !ok || issuer == "" || domain == "" {
			return nil, fmt.Errorf("invalid trusted OIDC pair %q; expected issuer|domain", item)
		}
		pairs[issuer] = append(pairs[issuer], domain)
	}
	return pairs, nil
}

type CompositeTrustVerifier struct {
	Generic TrustedPairs
	Entra   *EntraDomainVerifier
}

func (v CompositeTrustVerifier) ValidateConfiguration(config dbo4sso.Config, domain string) error {
	if _, ok := EntraTenantID(config.Issuer); ok {
		if v.Entra == nil {
			return errors.New("microsoft Entra domain verifier is not configured")
		}
		return nil
	}
	if config.DomainVerification.IsVerifiedFor(domain) {
		return nil
	}
	return v.Generic.ValidateConfiguration(config, domain)
}

func (v CompositeTrustVerifier) Verify(ctx context.Context, config dbo4sso.Config, identity Identity, domain, clientSecret string) (TrustEvidence, error) {
	if tenantID, ok := EntraTenantID(config.Issuer); ok {
		if v.Entra == nil {
			return TrustEvidence{}, errors.New("microsoft Entra domain verifier is not configured")
		}
		if identity.TenantID == "" || !strings.EqualFold(identity.TenantID, tenantID) {
			return TrustEvidence{}, errors.New("microsoft Entra tenant claim does not match configured issuer")
		}
		return v.Entra.Verify(ctx, config, identity, domain, clientSecret)
	}
	if config.DomainVerification.IsVerifiedFor(domain) {
		if !identity.EmailVerifiedPresent || !identity.EmailVerified {
			return TrustEvidence{}, errors.New("DNS-verified generic OIDC login requires email_verified=true")
		}
		return TrustEvidence{ProviderKind: "generic_oidc", Evidence: "dns_txt_and_verified_email_claim", EmailTrusted: true}, nil
	}
	return v.Generic.Verify(ctx, config, identity, domain, clientSecret)
}

func EntraTenantID(issuer string) (string, bool) {
	parsed, err := url.Parse(issuer)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || !strings.EqualFold(parsed.Hostname(), "login.microsoftonline.com") {
		return "", false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) != 2 || parts[1] != "v2.0" || parts[0] == "" || slices.Contains([]string{"common", "organizations", "consumers"}, strings.ToLower(parts[0])) {
		return "", false
	}
	return parts[0], true
}

type EntraDomainVerifier struct {
	HTTPClient *http.Client
	GraphURL   string
}

func (v *EntraDomainVerifier) Verify(ctx context.Context, config dbo4sso.Config, identity Identity, domain, clientSecret string) (TrustEvidence, error) {
	tenantID, ok := EntraTenantID(config.Issuer)
	if !ok || !strings.EqualFold(identity.TenantID, tenantID) {
		return TrustEvidence{}, errors.New("invalid Microsoft Entra tenant identity")
	}
	httpClient := v.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	tokenURL := "https://login.microsoftonline.com/" + url.PathEscape(tenantID) + "/oauth2/v2.0/token"
	form := url.Values{
		"client_id":     {config.ClientID},
		"client_secret": {clientSecret},
		"grant_type":    {"client_credentials"},
		"scope":         {"https://graph.microsoft.com/.default"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return TrustEvidence{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := httpClient.Do(req)
	if err != nil {
		return TrustEvidence{}, fmt.Errorf("request Microsoft Graph token: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return TrustEvidence{}, fmt.Errorf("read Microsoft Graph token response: %w", err)
	}
	if response.StatusCode != http.StatusOK {
		return TrustEvidence{}, fmt.Errorf("microsoft Graph token request returned HTTP %d", response.StatusCode)
	}
	var tokenResponse struct {
		AccessToken string `json:"access_token"`
	}
	if err = json.Unmarshal(body, &tokenResponse, jsonv1.DefaultOptionsV1()); err != nil || tokenResponse.AccessToken == "" {
		return TrustEvidence{}, errors.New("microsoft Graph token response is invalid")
	}
	graphURL := strings.TrimRight(v.GraphURL, "/")
	if graphURL == "" {
		graphURL = "https://graph.microsoft.com/v1.0"
	}
	domainReq, err := http.NewRequestWithContext(ctx, http.MethodGet, graphURL+"/domains/"+url.PathEscape(domain), nil)
	if err != nil {
		return TrustEvidence{}, err
	}
	domainReq.Header.Set("Authorization", "Bearer "+tokenResponse.AccessToken)
	domainResponse, err := httpClient.Do(domainReq)
	if err != nil {
		return TrustEvidence{}, fmt.Errorf("request Microsoft Graph domain: %w", err)
	}
	defer func() { _ = domainResponse.Body.Close() }()
	if domainResponse.StatusCode != http.StatusOK {
		return TrustEvidence{}, fmt.Errorf("microsoft Graph domain request returned HTTP %d", domainResponse.StatusCode)
	}
	var graphDomain struct {
		ID         string `json:"id"`
		IsVerified bool   `json:"isVerified"`
	}
	if err = json.UnmarshalDecode(jsontext.NewDecoder(io.LimitReader(domainResponse.Body, 1<<20)), &graphDomain, jsonv1.DefaultOptionsV1()); err != nil {
		return TrustEvidence{}, fmt.Errorf("decode Microsoft Graph domain: %w", err)
	}
	if !graphDomain.IsVerified || !strings.EqualFold(graphDomain.ID, domain) {
		return TrustEvidence{}, errors.New("microsoft Entra tenant does not report the claimed domain as verified")
	}
	return TrustEvidence{ProviderKind: "entra", TenantID: tenantID, Evidence: "microsoft_graph_verified_domain", EmailTrusted: true}, nil
}
