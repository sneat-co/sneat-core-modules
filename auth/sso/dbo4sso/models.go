// Copyright 2026 Sneat.app

package dbo4sso

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
)

type Config struct {
	SpaceID               string              `json:"spaceID" firestore:"spaceID"`
	Protocol              string              `json:"protocol" firestore:"protocol"`
	ProviderPreset        string              `json:"providerPreset,omitempty" firestore:"providerPreset,omitempty"`
	Status                string              `json:"status" firestore:"status"`
	EmailDomains          []string            `json:"emailDomains" firestore:"emailDomains"`
	LoginHosts            []string            `json:"loginHosts,omitempty" firestore:"loginHosts,omitempty"`
	Issuer                string              `json:"issuer" firestore:"issuer"`
	ClientID              string              `json:"clientID" firestore:"clientID"`
	EncryptedClientSecret string              `json:"encryptedClientSecret" firestore:"encryptedClientSecret"`
	SAMLIDPEntityID       string              `json:"samlIdpEntityID,omitempty" firestore:"samlIdpEntityID,omitempty"`
	SAMLIDPMetadataXML    string              `json:"samlIdpMetadataXML,omitempty" firestore:"samlIdpMetadataXML,omitempty"`
	DomainVerification    *DomainVerification `json:"domainVerification,omitempty" firestore:"domainVerification,omitempty"`
	ProviderKind          string              `json:"providerKind,omitempty" firestore:"providerKind,omitempty"`
	TenantID              string              `json:"tenantID,omitempty" firestore:"tenantID,omitempty"`
	TrustEvidence         string              `json:"trustEvidence,omitempty" firestore:"trustEvidence,omitempty"`
	Version               int                 `json:"version" firestore:"version"`
	UpdatedAt             time.Time           `json:"updatedAt" firestore:"updatedAt"`
	UpdatedByUserID       string              `json:"updatedByUserID" firestore:"updatedByUserID"`
	VerifiedAt            *time.Time          `json:"verifiedAt,omitempty" firestore:"verifiedAt,omitempty"`
	VerifiedByUserID      string              `json:"verifiedByUserID,omitempty" firestore:"verifiedByUserID,omitempty"`
	DisabledAt            *time.Time          `json:"disabledAt,omitempty" firestore:"disabledAt,omitempty"`
	DisabledByUserID      string              `json:"disabledByUserID,omitempty" firestore:"disabledByUserID,omitempty"`
}

type DomainVerification struct {
	RecordName       string     `json:"recordName" firestore:"recordName"`
	RecordValue      string     `json:"recordValue" firestore:"recordValue"`
	RequestedAt      time.Time  `json:"requestedAt" firestore:"requestedAt"`
	VerifiedAt       *time.Time `json:"verifiedAt,omitempty" firestore:"verifiedAt,omitempty"`
	VerifiedByUserID string     `json:"verifiedByUserID,omitempty" firestore:"verifiedByUserID,omitempty"`
}

func (v *DomainVerification) ValidFor(domain string) bool {
	return v != nil && v.RecordName == "_sneat-sso."+domain && v.RecordValue != "" && !v.RequestedAt.IsZero()
}

func (v *DomainVerification) IsVerifiedFor(domain string) bool {
	return v.ValidFor(domain) && v.VerifiedAt != nil && !v.VerifiedAt.IsZero() && v.VerifiedByUserID != ""
}

func (v *Config) Validate() error {
	if v == nil {
		return errors.New("SSO config is nil")
	}
	if v.SpaceID == "" || !slices.Contains([]string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML}, v.Protocol) || len(v.EmailDomains) != 1 ||
		v.EmailDomains[0] == "" ||
		v.Version < 1 || v.UpdatedAt.IsZero() || v.UpdatedByUserID == "" {
		return errors.New("SSO config is missing required fields")
	}
	if v.DomainVerification != nil && !v.DomainVerification.ValidFor(v.EmailDomains[0]) {
		return errors.New("SSO config has an invalid domain verification challenge")
	}
	if v.Status != const4sso.StatusDraft {
		switch v.Protocol {
		case const4sso.ProtocolOIDC:
			if v.Issuer == "" || v.ClientID == "" || v.EncryptedClientSecret == "" {
				return errors.New("OIDC config is missing required fields")
			}
		case const4sso.ProtocolSAML:
			if v.SAMLIDPEntityID == "" || v.SAMLIDPMetadataXML == "" {
				return errors.New("SAML config is missing required fields")
			}
		}
	}
	if len(v.LoginHosts) > 1 || len(v.LoginHosts) == 1 && strings.TrimSpace(v.LoginHosts[0]) == "" {
		return errors.New("SSO config supports at most one non-empty login host")
	}
	if !slices.Contains([]string{
		const4sso.StatusDraft,
		const4sso.StatusConfigured,
		const4sso.StatusVerificationPending,
		const4sso.StatusActive,
		const4sso.StatusDisabled,
	}, v.Status) {
		return fmt.Errorf("unknown SSO status %q", v.Status)
	}
	if v.Status == const4sso.StatusActive && (v.VerifiedAt == nil || v.VerifiedAt.IsZero() || v.VerifiedByUserID == "") {
		return errors.New("active SSO config is missing verification evidence")
	}
	return nil
}

type HostRoute struct {
	Host          string    `json:"host" firestore:"host"`
	Domain        string    `json:"domain" firestore:"domain"`
	SpaceID       string    `json:"spaceID" firestore:"spaceID"`
	Status        string    `json:"status" firestore:"status"`
	Issuer        string    `json:"issuer" firestore:"issuer"`
	Protocol      string    `json:"protocol,omitempty" firestore:"protocol,omitempty"`
	ConfigVersion int       `json:"configVersion" firestore:"configVersion"`
	ActivatedAt   time.Time `json:"activatedAt" firestore:"activatedAt"`
}

func (v *HostRoute) Validate() error {
	if v == nil || v.Host == "" || v.Domain == "" || v.SpaceID == "" || v.Status != const4sso.StatusActive ||
		v.Issuer == "" || v.ConfigVersion < 1 || v.ActivatedAt.IsZero() {
		return errors.New("invalid SSO login-host route")
	}
	return nil
}

type DomainRoute struct {
	Domain        string    `json:"domain" firestore:"domain"`
	SpaceID       string    `json:"spaceID" firestore:"spaceID"`
	Status        string    `json:"status" firestore:"status"`
	Issuer        string    `json:"issuer" firestore:"issuer"`
	Protocol      string    `json:"protocol,omitempty" firestore:"protocol,omitempty"`
	ConfigVersion int       `json:"configVersion" firestore:"configVersion"`
	ActivatedAt   time.Time `json:"activatedAt" firestore:"activatedAt"`
}

func (v *DomainRoute) Validate() error {
	if v == nil || v.Domain == "" || v.SpaceID == "" || v.Status != const4sso.StatusActive ||
		v.Issuer == "" || v.ConfigVersion < 1 || v.ActivatedAt.IsZero() {
		return errors.New("invalid SSO domain route")
	}
	return nil
}

type Flow struct {
	StateHash          string    `json:"stateHash" firestore:"stateHash"`
	Kind               string    `json:"kind" firestore:"kind"`
	Protocol           string    `json:"protocol" firestore:"protocol"`
	SpaceID            string    `json:"spaceID" firestore:"spaceID"`
	ExpectedDomain     string    `json:"expectedDomain" firestore:"expectedDomain"`
	ActorUserID        string    `json:"actorUserID,omitempty" firestore:"actorUserID,omitempty"`
	BrowserBindingHash string    `json:"browserBindingHash" firestore:"browserBindingHash"`
	Nonce              string    `json:"nonce" firestore:"nonce"`
	PKCEVerifier       string    `json:"pkceVerifier" firestore:"pkceVerifier"`
	ProviderRequestID  string    `json:"providerRequestID,omitempty" firestore:"providerRequestID,omitempty"`
	ConfigVersion      int       `json:"configVersion" firestore:"configVersion"`
	ApplicationBaseURL string    `json:"applicationBaseURL" firestore:"applicationBaseURL"`
	CreatedAt          time.Time `json:"createdAt" firestore:"createdAt"`
	ExpiresAt          time.Time `json:"expiresAt" firestore:"expiresAt"`
}

func (v *Flow) Validate() error {
	if v == nil || v.StateHash == "" || v.SpaceID == "" || v.ExpectedDomain == "" || v.BrowserBindingHash == "" ||
		v.ConfigVersion < 1 || v.ApplicationBaseURL == "" || v.CreatedAt.IsZero() || !v.ExpiresAt.After(v.CreatedAt) {
		return errors.New("invalid SSO flow")
	}
	if v.Protocol == const4sso.ProtocolOIDC && (v.Nonce == "" || v.PKCEVerifier == "") {
		return errors.New("invalid OIDC flow")
	}
	if v.Protocol == const4sso.ProtocolSAML && v.ProviderRequestID == "" {
		return errors.New("invalid SAML flow")
	}
	if v.Protocol != const4sso.ProtocolOIDC && v.Protocol != const4sso.ProtocolSAML {
		return errors.New("invalid SSO flow protocol")
	}
	if v.Kind != const4sso.FlowKindActivation && v.Kind != const4sso.FlowKindLogin {
		return errors.New("invalid SSO flow kind")
	}
	if v.Kind == const4sso.FlowKindActivation && v.ActorUserID == "" {
		return errors.New("activation flow actor is required")
	}
	return nil
}

type ExternalIdentity struct {
	Key             string    `json:"key" firestore:"key"`
	Provider        string    `json:"provider" firestore:"provider"`
	Issuer          string    `json:"issuer" firestore:"issuer"`
	Subject         string    `json:"subject" firestore:"subject"`
	UserID          string    `json:"userID" firestore:"userID"`
	SpaceIDs        []string  `json:"spaceIDs" firestore:"spaceIDs"`
	EmailAtLinkTime string    `json:"emailAtLinkTime" firestore:"emailAtLinkTime"`
	LinkedAt        time.Time `json:"linkedAt" firestore:"linkedAt"`
}

func (v *ExternalIdentity) Validate() error {
	if v == nil || v.Key == "" || !slices.Contains([]string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML}, v.Provider) || v.Issuer == "" ||
		v.Subject == "" || v.UserID == "" || len(v.SpaceIDs) == 0 || v.LinkedAt.IsZero() {
		return errors.New("invalid external identity")
	}
	for _, spaceID := range v.SpaceIDs {
		if strings.TrimSpace(spaceID) == "" {
			return errors.New("external identity contains empty space ID")
		}
	}
	return nil
}

type Exchange struct {
	ConfigVersion      int       `json:"configVersion,omitempty" firestore:"configVersion,omitempty"`
	CodeHash           string    `json:"codeHash" firestore:"codeHash"`
	UserID             string    `json:"userID" firestore:"userID"`
	SpaceID            string    `json:"spaceID" firestore:"spaceID"`
	Issuer             string    `json:"issuer" firestore:"issuer"`
	Protocol           string    `json:"protocol" firestore:"protocol"`
	BrowserBindingHash string    `json:"browserBindingHash" firestore:"browserBindingHash"`
	CreatedAt          time.Time `json:"createdAt" firestore:"createdAt"`
	ExpiresAt          time.Time `json:"expiresAt" firestore:"expiresAt"`
}

func (v *Exchange) Validate() error {
	if v == nil || v.ConfigVersion < 0 || v.CodeHash == "" || v.UserID == "" || v.SpaceID == "" || v.Issuer == "" ||
		!slices.Contains([]string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML}, v.Protocol) || v.BrowserBindingHash == "" ||
		v.CreatedAt.IsZero() || !v.ExpiresAt.After(v.CreatedAt) {
		return errors.New("invalid SSO exchange")
	}
	return nil
}

type AuditEvent struct {
	ID          string    `json:"id" firestore:"id"`
	SpaceID     string    `json:"spaceID" firestore:"spaceID"`
	Type        string    `json:"type" firestore:"type"`
	Outcome     string    `json:"outcome" firestore:"outcome"`
	ActorUserID string    `json:"actorUserID,omitempty" firestore:"actorUserID,omitempty"`
	UserID      string    `json:"userID,omitempty" firestore:"userID,omitempty"`
	Protocol    string    `json:"protocol,omitempty" firestore:"protocol,omitempty"`
	Domain      string    `json:"domain,omitempty" firestore:"domain,omitempty"`
	CreatedAt   time.Time `json:"createdAt" firestore:"createdAt"`
}

func (v *AuditEvent) Validate() error {
	if v == nil || v.ID == "" || v.SpaceID == "" || v.Type == "" || v.Outcome == "" || v.CreatedAt.IsZero() {
		return errors.New("invalid SSO audit event")
	}
	return nil
}
