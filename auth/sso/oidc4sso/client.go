// Copyright 2026 Sneat.app

package oidc4sso

import (
	"context"
	"errors"
	"fmt"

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

type DiscoveryFactory struct{}

func (DiscoveryFactory) New(ctx context.Context, config ProviderConfig) (Client, error) {
	if config.Issuer == "" || config.ClientID == "" || config.ClientSecret == "" || config.RedirectURL == "" {
		return nil, errors.New("OIDC provider configuration is incomplete")
	}
	provider, err := oidc.NewProvider(ctx, config.Issuer)
	if err != nil {
		return nil, fmt.Errorf("OIDC discovery failed: %w", err)
	}
	return &discoveryClient{
		oauth2: oauth2.Config{
			ClientID:     config.ClientID,
			ClientSecret: config.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  config.RedirectURL,
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: config.ClientID}),
	}, nil
}

type discoveryClient struct {
	oauth2   oauth2.Config
	verifier *oidc.IDTokenVerifier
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
