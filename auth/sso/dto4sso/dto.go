// Copyright 2026 Sneat.app

package dto4sso

import "time"

type DiscoverRequest struct {
	Email     string `json:"email"`
	LoginHost string `json:"loginHost,omitempty"`
}

type DiscoverResponse struct {
	Domain      string `json:"domain"`
	Configured  bool   `json:"configured"`
	FixedDomain bool   `json:"fixedDomain"`
}

type ConfigRequest struct {
	SpaceID      string `json:"spaceID"`
	EmailDomain  string `json:"emailDomain"`
	Issuer       string `json:"issuer"`
	ClientID     string `json:"clientID"`
	ClientSecret string `json:"clientSecret"`
	LoginHost    string `json:"loginHost,omitempty"`
}

type ConfigResponse struct {
	SpaceID         string     `json:"spaceID"`
	Protocol        string     `json:"protocol"`
	Status          string     `json:"status"`
	EmailDomains    []string   `json:"emailDomains"`
	Issuer          string     `json:"issuer"`
	ClientID        string     `json:"clientID"`
	HasClientSecret bool       `json:"hasClientSecret"`
	VerifiedAt      *time.Time `json:"verifiedAt,omitempty"`
	VerifiedByUID   string     `json:"verifiedByUserID,omitempty"`
	LoginHosts      []string   `json:"loginHosts,omitempty"`
}

type ActivationStartRequest struct {
	SpaceID            string `json:"spaceID"`
	ApplicationBaseURL string `json:"applicationBaseURL,omitempty"`
}

type LoginStartRequest struct {
	Email              string `json:"email"`
	LoginHost          string `json:"loginHost,omitempty"`
	ApplicationBaseURL string `json:"applicationBaseURL,omitempty"`
}

type StartResponse struct {
	AuthorizationURL string `json:"authorizationURL"`
	BrowserBinding   string `json:"browserBinding"`
}

type ExchangeRequest struct {
	Code           string `json:"code"`
	BrowserBinding string `json:"browserBinding"`
}

type ExchangeResponse struct {
	FirebaseCustomToken string `json:"firebaseCustomToken"`
	UserID              string `json:"userID"`
	SpaceID             string `json:"spaceID"`
}
