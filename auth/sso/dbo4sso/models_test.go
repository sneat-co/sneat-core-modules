// Copyright 2026 Sneat.app

package dbo4sso

import (
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
)

func TestDomainVerification(t *testing.T) {
	var nilDV *DomainVerification
	if nilDV.ValidFor("example.com") {
		t.Fatal("expected false for nil")
	}
	if nilDV.IsVerifiedFor("example.com") {
		t.Fatal("expected false for nil")
	}

	now := time.Now().UTC()
	dv := &DomainVerification{
		RecordName:  "_sneat-sso.example.com",
		RecordValue: "val123",
		RequestedAt: now,
	}
	if !dv.ValidFor("example.com") {
		t.Fatal("expected true for valid")
	}
	if dv.ValidFor("other.com") {
		t.Fatal("expected false for wrong domain")
	}
	if dv.IsVerifiedFor("example.com") {
		t.Fatal("expected false when not verified")
	}

	dv.RecordValue = ""
	if dv.ValidFor("example.com") {
		t.Fatal("expected false for empty value")
	}
	dv.RecordValue = "val"

	dv.RequestedAt = time.Time{}
	if dv.ValidFor("example.com") {
		t.Fatal("expected false for zero RequestedAt")
	}
	dv.RequestedAt = now

	// IsVerifiedFor branches
	zeroTime := time.Time{}
	dv.VerifiedAt = &zeroTime
	if dv.IsVerifiedFor("example.com") {
		t.Fatal("expected false for zero VerifiedAt")
	}

	dv.VerifiedAt = &now
	dv.VerifiedByUserID = ""
	if dv.IsVerifiedFor("example.com") {
		t.Fatal("expected false for empty VerifiedByUserID")
	}

	dv.VerifiedByUserID = "admin1"
	if !dv.IsVerifiedFor("example.com") {
		t.Fatal("expected true when fully verified")
	}
}

func validTestConfig() *Config {
	now := time.Now().UTC()
	return &Config{
		SpaceID:         "space1",
		Protocol:        const4sso.ProtocolOIDC,
		Status:          const4sso.StatusDraft,
		EmailDomains:    []string{"example.com"},
		Version:         1,
		UpdatedAt:       now,
		UpdatedByUserID: "user1",
	}
}

func TestConfig_Validate(t *testing.T) {
	var nilCfg *Config
	if err := nilCfg.Validate(); err == nil || !strings.Contains(err.Error(), "nil") {
		t.Fatalf("expected nil config error, got %v", err)
	}

	cfg := validTestConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}

	// Missing fields
	tests := []struct {
		name    string
		mutate  func(c *Config)
		wantErr string
	}{
		{"empty spaceID", func(c *Config) { c.SpaceID = "" }, "missing required fields"},
		{"invalid protocol", func(c *Config) { c.Protocol = "oauth1" }, "missing required fields"},
		{"no email domains", func(c *Config) { c.EmailDomains = nil }, "missing required fields"},
		{"too many email domains", func(c *Config) { c.EmailDomains = []string{"a.com", "b.com"} }, "missing required fields"},
		{"empty email domain", func(c *Config) { c.EmailDomains = []string{""} }, "missing required fields"},
		{"version < 1", func(c *Config) { c.Version = 0 }, "missing required fields"},
		{"zero updatedAt", func(c *Config) { c.UpdatedAt = time.Time{} }, "missing required fields"},
		{"empty updatedByUserID", func(c *Config) { c.UpdatedByUserID = "" }, "missing required fields"},
		{"invalid domain verification", func(c *Config) {
			c.DomainVerification = &DomainVerification{RecordName: "wrong"}
		}, "invalid domain verification challenge"},
		{"too many login hosts", func(c *Config) {
			c.LoginHosts = []string{"host1.com", "host2.com"}
		}, "supports at most one non-empty login host"},
		{"empty login host in slice", func(c *Config) {
			c.LoginHosts = []string{"   "}
		}, "supports at most one non-empty login host"},
		{"unknown status", func(c *Config) {
			c.Status = "unknown-status"
			c.Issuer = "https://idp.example.com"
			c.ClientID = "cid"
			c.EncryptedClientSecret = "sec"
		}, "unknown SSO status"},
		{"active without verifiedAt", func(c *Config) {
			c.Status = const4sso.StatusActive
			c.Issuer = "https://idp.example.com"
			c.ClientID = "cid"
			c.EncryptedClientSecret = "secret"
			c.VerifiedAt = nil
		}, "active SSO config is missing verification evidence"},
		{"active with zero verifiedAt", func(c *Config) {
			c.Status = const4sso.StatusActive
			c.Issuer = "https://idp.example.com"
			c.ClientID = "cid"
			c.EncryptedClientSecret = "secret"
			zero := time.Time{}
			c.VerifiedAt = &zero
		}, "active SSO config is missing verification evidence"},
		{"active with empty verifiedByUserID", func(c *Config) {
			c.Status = const4sso.StatusActive
			c.Issuer = "https://idp.example.com"
			c.ClientID = "cid"
			c.EncryptedClientSecret = "secret"
			now := time.Now().UTC()
			c.VerifiedAt = &now
			c.VerifiedByUserID = ""
		}, "active SSO config is missing verification evidence"},
		{"non-draft OIDC missing issuer", func(c *Config) {
			c.Status = const4sso.StatusConfigured
			c.Protocol = const4sso.ProtocolOIDC
			c.ClientID = "cid"
			c.EncryptedClientSecret = "sec"
		}, "OIDC config is missing required fields"},
		{"non-draft OIDC missing clientID", func(c *Config) {
			c.Status = const4sso.StatusConfigured
			c.Protocol = const4sso.ProtocolOIDC
			c.Issuer = "https://idp.example.com"
			c.EncryptedClientSecret = "sec"
		}, "OIDC config is missing required fields"},
		{"non-draft OIDC missing secret", func(c *Config) {
			c.Status = const4sso.StatusConfigured
			c.Protocol = const4sso.ProtocolOIDC
			c.Issuer = "https://idp.example.com"
			c.ClientID = "cid"
		}, "OIDC config is missing required fields"},
		{"non-draft SAML missing entityID", func(c *Config) {
			c.Status = const4sso.StatusConfigured
			c.Protocol = const4sso.ProtocolSAML
			c.SAMLIDPMetadataXML = "<xml/>"
		}, "SAML config is missing required fields"},
		{"non-draft SAML missing metadata", func(c *Config) {
			c.Status = const4sso.StatusConfigured
			c.Protocol = const4sso.ProtocolSAML
			c.SAMLIDPEntityID = "entity-id"
		}, "SAML config is missing required fields"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := validTestConfig()
			tc.mutate(c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}

	// Valid fully active OIDC
	activeOidc := validTestConfig()
	activeOidc.Status = const4sso.StatusActive
	activeOidc.Issuer = "https://idp.example.com"
	activeOidc.ClientID = "cid"
	activeOidc.EncryptedClientSecret = "secret"
	now := time.Now().UTC()
	activeOidc.VerifiedAt = &now
	activeOidc.VerifiedByUserID = "admin1"
	activeOidc.LoginHosts = []string{"login.example.com"}
	activeOidc.DomainVerification = &DomainVerification{
		RecordName:  "_sneat-sso.example.com",
		RecordValue: "val",
		RequestedAt: now,
	}
	if err := activeOidc.Validate(); err != nil {
		t.Fatalf("expected active OIDC config to be valid, got %v", err)
	}

	// Valid SAML configured
	samlCfg := validTestConfig()
	samlCfg.Protocol = const4sso.ProtocolSAML
	samlCfg.Status = const4sso.StatusConfigured
	samlCfg.SAMLIDPEntityID = "entity1"
	samlCfg.SAMLIDPMetadataXML = "<xml/>"
	if err := samlCfg.Validate(); err != nil {
		t.Fatalf("expected SAML config to be valid, got %v", err)
	}
}

func TestHostRoute_Validate(t *testing.T) {
	var nilRoute *HostRoute
	if err := nilRoute.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	valid := &HostRoute{
		Host:          "login.example.com",
		Domain:        "example.com",
		SpaceID:       "s1",
		Status:        const4sso.StatusActive,
		Issuer:        "https://idp.example.com",
		ConfigVersion: 1,
		ActivatedAt:   time.Now().UTC(),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	bad := *valid
	bad.Host = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Host")
	}

	bad = *valid
	bad.Domain = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Domain")
	}

	bad = *valid
	bad.SpaceID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty SpaceID")
	}

	bad = *valid
	bad.Status = const4sso.StatusDraft
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for non-active Status")
	}

	bad = *valid
	bad.Issuer = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Issuer")
	}

	bad = *valid
	bad.ConfigVersion = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for ConfigVersion < 1")
	}

	bad = *valid
	bad.ActivatedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero ActivatedAt")
	}
}

func TestDomainRoute_Validate(t *testing.T) {
	var nilRoute *DomainRoute
	if err := nilRoute.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	valid := &DomainRoute{
		Domain:        "example.com",
		SpaceID:       "s1",
		Status:        const4sso.StatusActive,
		Issuer:        "https://idp.example.com",
		ConfigVersion: 1,
		ActivatedAt:   time.Now().UTC(),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	bad := *valid
	bad.Domain = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Domain")
	}

	bad = *valid
	bad.SpaceID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty SpaceID")
	}

	bad = *valid
	bad.Status = const4sso.StatusDraft
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for non-active Status")
	}

	bad = *valid
	bad.Issuer = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Issuer")
	}

	bad = *valid
	bad.ConfigVersion = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for ConfigVersion < 1")
	}

	bad = *valid
	bad.ActivatedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero ActivatedAt")
	}
}

func TestFlow_Validate(t *testing.T) {
	var nilFlow *Flow
	if err := nilFlow.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	now := time.Now().UTC()
	valid := &Flow{
		StateHash:          "hash",
		Kind:               const4sso.FlowKindLogin,
		Protocol:           const4sso.ProtocolOIDC,
		SpaceID:            "s1",
		ExpectedDomain:     "example.com",
		BrowserBindingHash: "bind",
		Nonce:              "nonce",
		PKCEVerifier:       "verifier",
		ConfigVersion:      1,
		ApplicationBaseURL: "https://app.example.com",
		CreatedAt:          now,
		ExpiresAt:          now.Add(10 * time.Minute),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid OIDC login flow, got %v", err)
	}

	// Missing base fields
	bad := *valid
	bad.StateHash = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty StateHash")
	}

	bad = *valid
	bad.SpaceID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty SpaceID")
	}

	bad = *valid
	bad.ExpectedDomain = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty ExpectedDomain")
	}

	bad = *valid
	bad.BrowserBindingHash = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty BrowserBindingHash")
	}

	bad = *valid
	bad.ConfigVersion = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for ConfigVersion < 1")
	}

	bad = *valid
	bad.ApplicationBaseURL = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty ApplicationBaseURL")
	}

	bad = *valid
	bad.CreatedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero CreatedAt")
	}

	bad = *valid
	bad.ExpiresAt = now.Add(-time.Minute)
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for ExpiresAt before CreatedAt")
	}

	// Protocol specific
	bad = *valid
	bad.Nonce = ""
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "invalid OIDC flow") {
		t.Fatalf("expected invalid OIDC flow error, got %v", err)
	}

	bad = *valid
	bad.PKCEVerifier = ""
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "invalid OIDC flow") {
		t.Fatalf("expected invalid OIDC flow error, got %v", err)
	}

	samlFlow := *valid
	samlFlow.Protocol = const4sso.ProtocolSAML
	samlFlow.Nonce = ""
	samlFlow.PKCEVerifier = ""
	samlFlow.ProviderRequestID = ""
	if err := samlFlow.Validate(); err == nil || !strings.Contains(err.Error(), "invalid SAML flow") {
		t.Fatalf("expected invalid SAML flow error, got %v", err)
	}

	samlFlow.ProviderRequestID = "req1"
	if err := samlFlow.Validate(); err != nil {
		t.Fatalf("expected valid SAML flow, got %v", err)
	}

	bad = *valid
	bad.Protocol = "invalid-proto"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "invalid SSO flow protocol") {
		t.Fatalf("expected protocol error, got %v", err)
	}

	bad = *valid
	bad.Kind = "invalid-kind"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "invalid SSO flow kind") {
		t.Fatalf("expected kind error, got %v", err)
	}

	activationFlow := *valid
	activationFlow.Kind = const4sso.FlowKindActivation
	activationFlow.ActorUserID = ""
	if err := activationFlow.Validate(); err == nil || !strings.Contains(err.Error(), "activation flow actor is required") {
		t.Fatalf("expected actor required error, got %v", err)
	}
	activationFlow.ActorUserID = "actor1"
	if err := activationFlow.Validate(); err != nil {
		t.Fatalf("expected valid activation flow, got %v", err)
	}
}

func TestExternalIdentity_Validate(t *testing.T) {
	var nilIdent *ExternalIdentity
	if err := nilIdent.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	valid := &ExternalIdentity{
		Key:      "k1",
		Provider: const4sso.ProtocolOIDC,
		Issuer:   "https://idp.example.com",
		Subject:  "sub1",
		UserID:   "u1",
		SpaceIDs: []string{"space1"},
		LinkedAt: time.Now().UTC(),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	bad := *valid
	bad.Key = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Key")
	}

	bad = *valid
	bad.Provider = "oauth"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for invalid Provider")
	}

	bad = *valid
	bad.Issuer = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Issuer")
	}

	bad = *valid
	bad.Subject = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Subject")
	}

	bad = *valid
	bad.UserID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty UserID")
	}

	bad = *valid
	bad.SpaceIDs = nil
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for nil SpaceIDs")
	}

	bad = *valid
	bad.LinkedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero LinkedAt")
	}

	bad = *valid
	bad.SpaceIDs = []string{"space1", "  "}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "empty space ID") {
		t.Fatalf("expected empty space ID error, got %v", err)
	}

	validSAML := *valid
	validSAML.Provider = const4sso.ProtocolSAML
	if err := validSAML.Validate(); err != nil {
		t.Fatalf("expected valid SAML identity, got %v", err)
	}
}

func TestExchange_Validate(t *testing.T) {
	var nilEx *Exchange
	if err := nilEx.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	now := time.Now().UTC()
	valid := &Exchange{
		CodeHash:           "codehash",
		UserID:             "u1",
		SpaceID:            "s1",
		Issuer:             "https://idp.example.com",
		Protocol:           const4sso.ProtocolOIDC,
		BrowserBindingHash: "bind",
		CreatedAt:          now,
		ExpiresAt:          now.Add(5 * time.Minute),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	bad := *valid
	bad.CodeHash = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty CodeHash")
	}

	bad = *valid
	bad.UserID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty UserID")
	}

	bad = *valid
	bad.SpaceID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty SpaceID")
	}

	bad = *valid
	bad.Issuer = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Issuer")
	}

	bad = *valid
	bad.Protocol = "saml2"
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for invalid Protocol")
	}

	bad = *valid
	bad.BrowserBindingHash = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty BrowserBindingHash")
	}

	bad = *valid
	bad.CreatedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero CreatedAt")
	}

	bad = *valid
	bad.ExpiresAt = now.Add(-time.Minute)
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for ExpiresAt before CreatedAt")
	}

	validSAML := *valid
	validSAML.Protocol = const4sso.ProtocolSAML
	if err := validSAML.Validate(); err != nil {
		t.Fatalf("expected valid SAML exchange, got %v", err)
	}
}

func TestAuditEvent_Validate(t *testing.T) {
	var nilEvent *AuditEvent
	if err := nilEvent.Validate(); err == nil {
		t.Fatal("expected error for nil")
	}

	valid := &AuditEvent{
		ID:        "id1",
		SpaceID:   "s1",
		Type:      "login",
		Outcome:   "success",
		CreatedAt: time.Now().UTC(),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got %v", err)
	}

	bad := *valid
	bad.ID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty ID")
	}

	bad = *valid
	bad.SpaceID = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty SpaceID")
	}

	bad = *valid
	bad.Type = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Type")
	}

	bad = *valid
	bad.Outcome = ""
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for empty Outcome")
	}

	bad = *valid
	bad.CreatedAt = time.Time{}
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for zero CreatedAt")
	}
}
