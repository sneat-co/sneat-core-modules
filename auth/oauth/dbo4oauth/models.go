// Copyright 2026 Sneat.app

// Package dbo4oauth defines durable shared OAuth authorization records.
package dbo4oauth

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

type Status string

const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusDenied   Status = "denied"
	StatusConsumed Status = "consumed"
	StatusRevoked  Status = "revoked"
)

type DeviceInfo struct {
	Name          string `json:"name,omitempty" firestore:"name,omitempty"`
	OS            string `json:"os,omitempty" firestore:"os,omitempty"`
	Arch          string `json:"arch,omitempty" firestore:"arch,omitempty"`
	ClientVersion string `json:"clientVersion,omitempty" firestore:"clientVersion,omitempty"`
}

func (v DeviceInfo) Validate() error {
	for name, value := range map[string]struct {
		text string
		max  int
	}{
		"name": {v.Name, 120}, "os": {v.OS, 32}, "arch": {v.Arch, 32}, "client version": {v.ClientVersion, 64},
	} {
		if utf8.RuneCountInString(value.text) > value.max || strings.IndexFunc(value.text, unicode.IsControl) >= 0 {
			return fmt.Errorf("invalid device %s", name)
		}
	}
	return nil
}

type DeviceAuthorization struct {
	AuthorityBindingVersion  int64                      `json:"authorityBindingVersion,omitempty" firestore:"authorityBindingVersion,omitempty"`
	AuthorityBindingID       string                     `json:"authorityBindingID,omitempty" firestore:"authorityBindingID,omitempty"`
	AuthorityBindingRevision int64                      `json:"authorityBindingRevision,omitempty" firestore:"authorityBindingRevision,omitempty"`
	CredentialFamily         sneatauth.CredentialFamily `json:"credentialFamily,omitempty" firestore:"credentialFamily,omitempty"`
	CredentialIssuer         string                     `json:"credentialIssuer,omitempty" firestore:"credentialIssuer,omitempty"`
	FirebaseProject          string                     `json:"firebaseProject,omitempty" firestore:"firebaseProject,omitempty"`
	FirebaseTenant           string                     `json:"firebaseTenant,omitempty" firestore:"firebaseTenant,omitempty"`
	CredentialDigest         string                     `json:"credentialDigest,omitempty" firestore:"credentialDigest,omitempty"`
	ClientID                 string                     `json:"clientId" firestore:"clientId"`
	Audience                 string                     `json:"audience" firestore:"audience"`
	Product                  string                     `json:"product" firestore:"product"`
	Scopes                   []string                   `json:"scopes" firestore:"scopes"`
	Device                   DeviceInfo                 `json:"device,omitempty" firestore:"device,omitempty"`
	Status                   Status                     `json:"status" firestore:"status"`
	UserID                   string                     `json:"userId,omitempty" firestore:"userId,omitempty"`
	CreatedAt                time.Time                  `json:"createdAt" firestore:"createdAt"`
	ExpiresAt                time.Time                  `json:"expiresAt" firestore:"expiresAt"`
	DecidedAt                *time.Time                 `json:"decidedAt,omitempty" firestore:"decidedAt,omitempty"`
	ConsumedAt               *time.Time                 `json:"consumedAt,omitempty" firestore:"consumedAt,omitempty"`
	RevokedAt                *time.Time                 `json:"revokedAt,omitempty" firestore:"revokedAt,omitempty"`
	LastPollAt               *time.Time                 `json:"lastPollAt,omitempty" firestore:"lastPollAt,omitempty"`
	PollIntervalSeconds      int                        `json:"pollIntervalSeconds" firestore:"pollIntervalSeconds"`
}

func (v DeviceAuthorization) Validate() error {
	if strings.TrimSpace(v.ClientID) == "" || strings.TrimSpace(v.Audience) == "" || strings.TrimSpace(v.Product) == "" {
		return errors.New("OAuth client, audience, and product are required")
	}
	if len(v.Scopes) == 0 || v.CreatedAt.IsZero() || !v.ExpiresAt.After(v.CreatedAt) {
		return errors.New("OAuth scopes and a valid time window are required")
	}
	if err := v.Device.Validate(); err != nil {
		return err
	}
	if v.Status == "" || v.PollIntervalSeconds <= 0 {
		return errors.New("OAuth status and polling interval are required")
	}
	if (v.Status == StatusApproved || v.Status == StatusConsumed || v.Status == StatusRevoked) && strings.TrimSpace(v.UserID) == "" {
		return errors.New("approved OAuth authorization requires a user")
	}
	return nil
}

type UserCodeRef struct {
	AuthorizationID string    `json:"authorizationId" firestore:"authorizationId"`
	ExpiresAt       time.Time `json:"expiresAt" firestore:"expiresAt"`
}

func (v UserCodeRef) Validate() error {
	if strings.TrimSpace(v.AuthorizationID) == "" || v.ExpiresAt.IsZero() {
		return errors.New("OAuth user-code reference is incomplete")
	}
	return nil
}

type AuthorizationCode struct {
	AuthorityBindingVersion  int64                      `json:"authorityBindingVersion,omitempty" firestore:"authorityBindingVersion,omitempty"`
	AuthorityBindingID       string                     `json:"authorityBindingID,omitempty" firestore:"authorityBindingID,omitempty"`
	AuthorityBindingRevision int64                      `json:"authorityBindingRevision,omitempty" firestore:"authorityBindingRevision,omitempty"`
	CredentialFamily         sneatauth.CredentialFamily `json:"credentialFamily,omitempty" firestore:"credentialFamily,omitempty"`
	CredentialIssuer         string                     `json:"credentialIssuer,omitempty" firestore:"credentialIssuer,omitempty"`
	FirebaseProject          string                     `json:"firebaseProject,omitempty" firestore:"firebaseProject,omitempty"`
	FirebaseTenant           string                     `json:"firebaseTenant,omitempty" firestore:"firebaseTenant,omitempty"`
	CredentialDigest         string                     `json:"credentialDigest,omitempty" firestore:"credentialDigest,omitempty"`
	ClientID                 string                     `json:"clientId" firestore:"clientId"`
	Audience                 string                     `json:"audience" firestore:"audience"`
	Product                  string                     `json:"product" firestore:"product"`
	UserID                   string                     `json:"userId" firestore:"userId"`
	RedirectURI              string                     `json:"redirectUri" firestore:"redirectUri"`
	Scopes                   []string                   `json:"scopes" firestore:"scopes"`
	CodeChallenge            string                     `json:"codeChallenge" firestore:"codeChallenge"`
	CreatedAt                time.Time                  `json:"createdAt" firestore:"createdAt"`
	ExpiresAt                time.Time                  `json:"expiresAt" firestore:"expiresAt"`
	ConsumedAt               *time.Time                 `json:"consumedAt,omitempty" firestore:"consumedAt,omitempty"`
	RevokedAt                *time.Time                 `json:"revokedAt,omitempty" firestore:"revokedAt,omitempty"`
}

func (v AuthorizationCode) Validate() error {
	if strings.TrimSpace(v.ClientID) == "" || strings.TrimSpace(v.UserID) == "" || strings.TrimSpace(v.RedirectURI) == "" {
		return errors.New("OAuth authorization code identity is incomplete")
	}
	if strings.TrimSpace(v.CodeChallenge) == "" || len(v.Scopes) == 0 || v.CreatedAt.IsZero() || !v.ExpiresAt.After(v.CreatedAt) {
		return errors.New("OAuth authorization code binding is incomplete")
	}
	return nil
}
