// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMoreEmailDomainAndNormalize(t *testing.T) {
	_, err := NormalizeDomain("")
	assert.ErrorIs(t, err, ErrInvalidInput)

	_, err = NormalizeDomain("admin@acme.test")
	assert.ErrorIs(t, err, ErrInvalidInput)

	d, err := NormalizeDomain("ACME.test.")
	assert.NoError(t, err)
	assert.Equal(t, "acme.test", d)

	_, err = EmailDomain("invalid")
	assert.Error(t, err)

	_, err = EmailDomain("admin@bad domain.com")
	assert.Error(t, err)

	_, err = EmailDomain("admin@nodot")
	assert.Error(t, err)
}

func TestMoreMemoryStore(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore()

	// GetConfig not found
	_, err := s.GetConfig(ctx, "space_none")
	assert.ErrorIs(t, err, ErrNotFound)

	// SaveConfig invalid
	err = s.SaveConfig(ctx, dbo4sso.Config{})
	assert.Error(t, err)

	// SaveConfig version != 1 when no previous
	now := time.Now().UTC()
	cfg := dbo4sso.Config{
		SpaceID:         "space_1",
		Version:         2,
		Status:          const4sso.StatusDraft,
		Protocol:        const4sso.ProtocolOIDC,
		EmailDomains:    []string{"acme.test"},
		UpdatedAt:       now,
		UpdatedByUserID: "u1",
	}
	err = s.SaveConfig(ctx, cfg)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// SaveConfig version = 1 success
	cfg.Version = 1
	cfg.LoginHosts = []string{"acme.sneat.work"}
	err = s.SaveConfig(ctx, cfg)
	assert.NoError(t, err)

	// Route mapping in memory store for domain & host
	s.domains["acme.test"] = dbo4sso.DomainRoute{Domain: "acme.test", SpaceID: "space_1"}
	s.hosts["acme.sneat.work"] = dbo4sso.HostRoute{Host: "acme.sneat.work", SpaceID: "space_1"}

	// SaveConfig version mismatch
	cfgBadVer := cfg
	cfgBadVer.Version = 3
	err = s.SaveConfig(ctx, cfgBadVer)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// SaveConfig update: clears previous routes when domains/hosts changed
	cfgV2 := cfg
	cfgV2.Version = 2
	cfgV2.EmailDomains = []string{"new.test"}
	cfgV2.LoginHosts = []string{"new.sneat.work"}
	err = s.SaveConfig(ctx, cfgV2)
	assert.NoError(t, err)
	assert.NotContains(t, s.domains, "acme.test")
	assert.NotContains(t, s.hosts, "acme.sneat.work")

	// DeleteConfig not found
	err = s.DeleteConfig(ctx, "space_none", 1)
	assert.ErrorIs(t, err, ErrNotFound)

	// DeleteConfig version mismatch
	err = s.DeleteConfig(ctx, "space_1", 1)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// DeleteConfig success
	s.domains["new.test"] = dbo4sso.DomainRoute{Domain: "new.test", SpaceID: "space_1"}
	s.hosts["new.sneat.work"] = dbo4sso.HostRoute{Host: "new.sneat.work", SpaceID: "space_1"}
	err = s.DeleteConfig(ctx, "space_1", 2)
	assert.NoError(t, err)
	assert.NotContains(t, s.configs, "space_1")
	assert.NotContains(t, s.domains, "new.test")
	assert.NotContains(t, s.hosts, "new.sneat.work")

	// GetHostRoute not found
	_, err = s.GetHostRoute(ctx, "nonexistent.host")
	assert.ErrorIs(t, err, ErrNotFound)

	// GetDomainRoute not found
	_, err = s.GetDomainRoute(ctx, "nonexistent.domain")
	assert.ErrorIs(t, err, ErrNotFound)

	// PutFlow invalid
	err = s.PutFlow(ctx, dbo4sso.Flow{})
	assert.Error(t, err)

	// PutFlow valid
	flow := dbo4sso.Flow{
		StateHash:          "hash1",
		SpaceID:            "space_1",
		Protocol:           const4sso.ProtocolOIDC,
		Kind:               const4sso.FlowKindLogin,
		ActorUserID:        "u1",
		ConfigVersion:      1,
		ExpectedDomain:     "acme.test",
		BrowserBindingHash: "bindhash1",
		Nonce:              "nonce1",
		PKCEVerifier:       "pkce1",
		ApplicationBaseURL: "https://datatug.test",
		CreatedAt:          now,
		ExpiresAt:          now.Add(time.Hour),
	}
	err = s.PutFlow(ctx, flow)
	assert.NoError(t, err)

	// PutFlow duplicate
	err = s.PutFlow(ctx, flow)
	assert.Error(t, err)

	// ConsumeFlow not found
	_, err = s.ConsumeFlow(ctx, "missing_hash")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// ConsumeFlow success
	gotFlow, err := s.ConsumeFlow(ctx, "hash1")
	assert.NoError(t, err)
	assert.Equal(t, "space_1", gotFlow.SpaceID)

	// Activate validations
	validRoute := dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "space_1", ConfigVersion: 1,
		Issuer: "https://idp.acme.test", Status: const4sso.StatusActive,
		ActivatedAt: now,
	}
	validHostRoute := dbo4sso.HostRoute{
		Host: "acme.sneat.work", SpaceID: "space_1", Domain: "acme.test",
		ConfigVersion: 1, Issuer: "https://idp.acme.test", Status: const4sso.StatusActive,
		ActivatedAt: now,
	}

	assert.Error(t, s.Activate(ctx, dbo4sso.Config{}, validRoute, nil))
	assert.Error(t, s.Activate(ctx, cfg, dbo4sso.DomainRoute{}, nil))
	assert.Error(t, s.Activate(ctx, cfg, validRoute, &dbo4sso.HostRoute{}))

	// Activate config not in store / version mismatch
	assert.ErrorIs(t, s.Activate(ctx, cfg, validRoute, nil), ErrInvalidFlow)

	// Put config into store
	s.configs["space_1"] = cfg

	// Activate domain claimed by other space
	s.domains["acme.test"] = dbo4sso.DomainRoute{Domain: "acme.test", SpaceID: "other_space"}
	assert.ErrorIs(t, s.Activate(ctx, cfg, validRoute, nil), ErrDomainClaimed)

	// Reset domain route
	delete(s.domains, "acme.test")

	// Activate host claimed by other space
	s.hosts["acme.sneat.work"] = dbo4sso.HostRoute{Host: "acme.sneat.work", SpaceID: "other_space"}
	assert.ErrorIs(t, s.Activate(ctx, cfg, validRoute, &validHostRoute), ErrDomainClaimed)
	delete(s.hosts, "acme.sneat.work")

	// Activate success with host route
	err = s.Activate(ctx, cfg, validRoute, &validHostRoute)
	assert.NoError(t, err)
	assert.Equal(t, cfg, s.configs["space_1"])
	assert.Equal(t, validRoute, s.domains["acme.test"])
	assert.Equal(t, validHostRoute, s.hosts["acme.sneat.work"])

	// GetExternalIdentity not found
	_, err = s.GetExternalIdentity(ctx, "missing_key")
	assert.ErrorIs(t, err, ErrNotFound)

	// LinkExternalIdentity invalid
	assert.Error(t, s.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{}))

	// LinkExternalIdentity new
	ident := dbo4sso.ExternalIdentity{
		Key:      "key_1",
		Provider: const4sso.ProtocolOIDC,
		Issuer:   "https://idp.acme.test",
		Subject:  "subj1",
		UserID:   "u1",
		SpaceIDs: []string{"s1"},
		LinkedAt: now,
	}
	err = s.LinkExternalIdentity(ctx, ident)
	assert.NoError(t, err)

	// LinkExternalIdentity claimed by another user
	identOtherUser := ident
	identOtherUser.UserID = "u2"
	err = s.LinkExternalIdentity(ctx, identOtherUser)
	assert.ErrorIs(t, err, ErrIdentityClaimed)

	// LinkExternalIdentity appends new space ID and keeps existing
	identAppend := ident
	identAppend.SpaceIDs = []string{"s1", "s2"}
	err = s.LinkExternalIdentity(ctx, identAppend)
	assert.NoError(t, err)
	storedIdent, err := s.GetExternalIdentity(ctx, "key_1")
	assert.NoError(t, err)
	assert.Equal(t, []string{"s1", "s2"}, storedIdent.SpaceIDs)

	// PutExchange invalid
	assert.Error(t, s.PutExchange(ctx, dbo4sso.Exchange{}))

	// PutExchange valid
	exch := dbo4sso.Exchange{
		CodeHash:           "codehash1",
		UserID:             "u1",
		SpaceID:            "s1",
		Issuer:             "https://idp.acme.test",
		Protocol:           const4sso.ProtocolOIDC,
		BrowserBindingHash: "bindhash1",
		CreatedAt:          now,
		ExpiresAt:          now.Add(5 * time.Minute),
	}
	err = s.PutExchange(ctx, exch)
	assert.NoError(t, err)

	// ConsumeExchange not found
	_, err = s.ConsumeExchange(ctx, "missing_code")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// ConsumeExchange success
	gotExch, err := s.ConsumeExchange(ctx, "codehash1")
	assert.NoError(t, err)
	assert.Equal(t, "u1", gotExch.UserID)

	// AppendAudit invalid
	assert.Error(t, s.AppendAudit(ctx, dbo4sso.AuditEvent{}))

	// AppendAudit valid
	audit := dbo4sso.AuditEvent{
		ID:        "audit1",
		SpaceID:   "s1",
		Type:      "login",
		Outcome:   "success",
		CreatedAt: now,
	}
	err = s.AppendAudit(ctx, audit)
	assert.NoError(t, err)
	events := s.AuditEvents()
	assert.Len(t, events, 1)
	assert.Equal(t, "audit1", events[0].ID)
}

func TestMoreService_NewService_Validation(t *testing.T) {
	cipher, _ := secret4sso.NewAESGCM(make([]byte, 32))
	opts := Options{
		Store: NewMemoryStore(), Cipher: cipher, OIDC: fakeFactory{}, SAML: fakeSAMLFactory{},
		Trust: oidc4sso.CompositeTrustVerifier{}, Access: fakeAccess{},
		Users: &fakeUsers{}, SneatUsers: &fakeSneatUsers{}, Memberships: &fakeMemberships{},
		CallbackURL: "https://api.test/cb", ApplicationBaseURL: "https://app.test",
	}

	// Missing dependency
	optsBad := opts
	optsBad.Store = nil
	_, err := NewService(optsBad)
	assert.Error(t, err)

	// Invalid callback URL
	optsBad = opts
	optsBad.CallbackURL = "not-a-url"
	_, err = NewService(optsBad)
	assert.Error(t, err)

	// Invalid application base URL (has query)
	optsBad = opts
	optsBad.ApplicationBaseURL = "https://app.test?query=1"
	_, err = NewService(optsBad)
	assert.Error(t, err)

	// Defaults populated when Now, Random, DNS are nil
	optsDefaults := opts
	optsDefaults.Now = nil
	optsDefaults.Random = nil
	optsDefaults.DNS = nil
	svc, err := NewService(optsDefaults)
	assert.NoError(t, err)
	assert.NotNil(t, svc.options.Now)
	assert.NotNil(t, svc.options.Random)
	assert.NotNil(t, svc.options.DNS)
}

func TestMoreService_GetConfig(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Invalid space ID
	_, err := f.service.GetConfig(ctx, "uid-owner", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Unauthorized
	_, err = f.service.GetConfig(ctx, "uid-stranger", "space_acme")
	assert.Error(t, err)

	// Not found
	_, err = f.service.GetConfig(ctx, "uid-owner", "space_acme")
	assert.ErrorIs(t, err, ErrNotFound)

	// Success
	f.save(t, "uid-owner", "space_acme", "acme.test")
	resp, err := f.service.GetConfig(ctx, "uid-owner", "space_acme")
	assert.NoError(t, err)
	assert.Equal(t, "space_acme", resp.SpaceID)
	assert.Equal(t, []string{"acme.test"}, resp.EmailDomains)
}

func TestMoreService_HelpersCoverage(t *testing.T) {
	// isLoopbackHost
	assert.True(t, isLoopbackHost("localhost"))
	assert.True(t, isLoopbackHost("LOCALHOST"))
	assert.True(t, isLoopbackHost("127.0.0.1"))
	assert.True(t, isLoopbackHost("::1"))
	assert.False(t, isLoopbackHost("example.com"))

	// randomToken
	tok, err := randomToken()
	assert.NoError(t, err)
	assert.NotEmpty(t, tok)

	// validateSpaceID
	assert.ErrorIs(t, validateSpaceID(""), ErrInvalidInput)
	assert.NoError(t, validateSpaceID("valid_space_1"))

	// audit error handling
	f := newFixture(t)
	ctx := context.Background()
	cfg := dbo4sso.Config{SpaceID: "space_audit", EmailDomains: []string{"acme.test"}}

	// Random error
	f.service.options.Random = func() (string, error) { return "", errors.New("entropy error") }
	f.service.audit(ctx, cfg, "test", "fail", "u1", "u2")

	// Store error
	f.service.options.Random = func() (string, error) { return "id1", nil }
	f.service.audit(ctx, cfg, "test", "fail", "u1", "u2")

	// allowedApplicationBaseURL
	// empty returns default
	res, err := f.service.allowedApplicationBaseURL("")
	assert.NoError(t, err)
	assert.Equal(t, "https://datatug.test", res)

	// invalid URL
	_, err = f.service.allowedApplicationBaseURL("://invalid")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// URL with query
	_, err = f.service.allowedApplicationBaseURL("https://datatug.test?query=1")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// not allowed base URL
	_, err = f.service.allowedApplicationBaseURL("https://evil.test")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// allowed wildcard
	res, err = f.service.allowedApplicationBaseURL("https://sub.datatug.test")
	assert.NoError(t, err)
	assert.Equal(t, "https://sub.datatug.test", res)

	// normalizeLoginHost
	// invalid host
	_, err = f.service.normalizeLoginHost("http://not-a-host", "acme.test")
	assert.Error(t, err)

	// disallowed suffix
	_, err = f.service.normalizeLoginHost("acme.other.org", "acme.test")
	assert.Error(t, err)

	// allowed suffix
	host, err := f.service.normalizeLoginHost("acme.datatug.test", "acme.test")
	assert.NoError(t, err)
	assert.Equal(t, "acme.datatug.test", host)

	// domain matching host suffix with sneat.work
	host, err = f.service.normalizeLoginHost("acme.sneat.work", "acme.test")
	assert.NoError(t, err)
	assert.Equal(t, "acme.sneat.work", host)

	// validateActiveIdentity
	cfgActive := dbo4sso.Config{
		ProviderKind:  "entra",
		TenantID:      "tenant-1",
		TrustEvidence: "evidence",
	}
	assert.NoError(t, validateActiveIdentity(cfgActive, oidc4sso.Identity{TenantID: "tenant-1"}))
	assert.Error(t, validateActiveIdentity(cfgActive, oidc4sso.Identity{TenantID: "wrong-tenant"}))

	cfgGeneric := dbo4sso.Config{
		ProviderKind:  "generic",
		TrustEvidence: "",
	}
	assert.Error(t, validateActiveIdentity(cfgGeneric, oidc4sso.Identity{EmailVerified: true, EmailVerifiedPresent: true}))
}

func TestMoreService_DiscoverForHost_Branches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 1. Discover without host
	resp, err := f.service.Discover(ctx, "alice@acme.test")
	assert.NoError(t, err)
	assert.Equal(t, "acme.test", resp.Domain)
	assert.False(t, resp.Configured)

	// 2. Discover with invalid host
	_, err = f.service.DiscoverForHost(ctx, "alice@acme.test", "http://bad:host")
	assert.Error(t, err)

	// 3. Discover with host route configured
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.store.hosts["acme.sneat.work"] = dbo4sso.HostRoute{
		Host: "acme.sneat.work", Domain: "acme.test", SpaceID: "space_acme",
		Status: const4sso.StatusActive, ConfigVersion: 1, Issuer: testIssuer,
		ActivatedAt: f.now,
	}

	// Host route found, invalid email format
	_, err = f.service.DiscoverForHost(ctx, "not-an-email", "acme.sneat.work")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Host route found, mismatched email domain
	_, err = f.service.DiscoverForHost(ctx, "bob@other.test", "acme.sneat.work")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Host route found, empty email (returns domain and FixedDomain=true)
	resp, err = f.service.DiscoverForHost(ctx, "", "acme.sneat.work")
	assert.NoError(t, err)
	assert.Equal(t, "acme.test", resp.Domain)
	assert.True(t, resp.FixedDomain)

	// Host route points to space without config in store -> returns response, nil
	f.store.hosts["orphan.sneat.work"] = dbo4sso.HostRoute{
		Host: "orphan.sneat.work", Domain: "orphan.test", SpaceID: "space_orphan",
		Status: const4sso.StatusActive, ConfigVersion: 1, Issuer: testIssuer,
		ActivatedAt: f.now,
	}
	resp, err = f.service.DiscoverForHost(ctx, "user@orphan.test", "orphan.sneat.work")
	assert.NoError(t, err)
	assert.False(t, resp.Configured)

	// Domain route found, but space config not found in store -> returns unconfigured response
	f.store.domains["orphan.test"] = dbo4sso.DomainRoute{
		Domain: "orphan.test", SpaceID: "space_orphan", Status: const4sso.StatusActive,
		ConfigVersion: 1, Issuer: testIssuer, ActivatedAt: f.now,
	}
	resp, err = f.service.Discover(ctx, "user@orphan.test")
	assert.NoError(t, err)
	assert.False(t, resp.Configured)
}

func TestMoreService_PrepareAndVerifyDomain_Errors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// PrepareDomain: invalid space ID
	_, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// PrepareDomain: unauthorized
	_, err = f.service.PrepareDomain(ctx, "uid-stranger", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.Error(t, err)

	// PrepareDomain: invalid domain
	_, err = f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "notadomain", Protocol: const4sso.ProtocolOIDC,
	})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// PrepareDomain: domain challenge with existing config
	f.save(t, "uid-owner", "space_acme", "acme.test")
	prep, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.NoError(t, err)
	assert.NotNil(t, prep.DomainVerification)

	// VerifyDomain: invalid space ID
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// VerifyDomain: unauthorized
	_, err = f.service.VerifyDomain(ctx, "uid-stranger", "space_acme")
	assert.Error(t, err)

	// VerifyDomain: config not found
	_, err = f.service.VerifyDomain(ctx, "uid-other", "space_other")
	assert.ErrorIs(t, err, ErrNotFound)

	// VerifyDomain: DNS record not found
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// VerifyDomain: DNS record mismatch
	f.dns.records[prep.DomainVerification.RecordName] = []string{"wrong-value"}
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// VerifyDomain: without verification challenge
	cfgNoChallenge, _ := f.store.GetConfig(ctx, "space_acme")
	cfgNoChallenge.DomainVerification = nil
	cfgNoChallenge.Version++
	_ = f.store.SaveConfig(ctx, cfgNoChallenge)
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
}

func TestMoreService_SaveConfig_ValidationAndErrors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 1. Invalid space ID
	_, err := f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{SpaceID: ""})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// 2. Unauthorized
	_, err = f.service.SaveConfig(ctx, "uid-stranger", dto4sso.ConfigRequest{SpaceID: "space_acme"})
	assert.Error(t, err)

	// 3. newDomainChallenge error
	f.service.options.Random = func() (string, error) { return "", errors.New("rand err") }
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "secret",
	})
	assert.Error(t, err)
	f.service.options.Random = func() (string, error) { f.next++; return fmt.Sprintf("random-%d", f.next), nil }

	// 4. OIDC missing client ID
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "", ClientSecret: "secret",
	})
	assert.Error(t, err)

	// 5. OIDC missing client secret on fresh space
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "",
	})
	assert.Error(t, err)

	// 6. OIDC invalid issuer (not HTTPS)
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: "http://insecure.idp", ClientID: "cid", ClientSecret: "secret",
	})
	assert.Error(t, err)

	// 7. SAML missing metadata XML
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "",
	})
	assert.Error(t, err)

	// 8. SAML invalid metadata XML
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "   ",
	})
	assert.Error(t, err)

	// 9. Entra preset
	resp, err := f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		ProviderPreset: "entra", Issuer: "https://login.microsoftonline.com/tenant-1/v2.0",
		ClientID: "cid", ClientSecret: "secret",
	})
	assert.NoError(t, err)
	assert.Equal(t, "entra", resp.ProviderPreset)

	// 10. Okta preset
	resp, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		ProviderPreset: "okta", Issuer: "https://dev.okta.com",
		ClientID: "cid", ClientSecret: "secret",
	})
	assert.NoError(t, err)
	assert.Equal(t, "okta", resp.ProviderPreset)

	// 11. Preserving client secret when already saved
	resp, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "",
	})
	assert.NoError(t, err)
	assert.True(t, resp.HasClientSecret)
}

func TestMoreService_DisableAndDelete_Errors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// Disable: invalid space ID
	_, err := f.service.Disable(ctx, "uid-owner", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Disable: unauthorized
	_, err = f.service.Disable(ctx, "uid-stranger", "space_acme")
	assert.Error(t, err)

	// Disable: not found
	_, err = f.service.Disable(ctx, "uid-owner", "space_acme")
	assert.ErrorIs(t, err, ErrNotFound)

	// Delete: invalid space ID
	err = f.service.Delete(ctx, "uid-owner", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// Delete: unauthorized
	err = f.service.Delete(ctx, "uid-stranger", "space_acme")
	assert.Error(t, err)

	// Delete: not found
	err = f.service.Delete(ctx, "uid-owner", "space_acme")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestMoreService_StartActivationAndLogin_Branches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// StartActivation: invalid space ID
	_, err := f.service.StartActivation(ctx, "uid-owner", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// StartActivation: unauthorized
	_, err = f.service.StartActivation(ctx, "uid-stranger", "space_acme")
	assert.Error(t, err)

	// StartActivation: not found
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.ErrorIs(t, err, ErrNotFound)

	// StartActivation: not ready (status not configured)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	cfg, _ := f.store.GetConfig(ctx, "space_acme")
	cfg.Status = const4sso.StatusDraft
	cfg.Version++
	_ = f.store.SaveConfig(ctx, cfg)
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// StartActivationForApplication: invalid base URL
	_, err = f.service.StartActivationForApplication(ctx, "uid-owner", "space_acme", "https://evil.test")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// StartLogin: invalid domain
	_, err = f.service.StartLogin(ctx, "notadomain")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// StartLogin: unconfigured domain
	_, err = f.service.StartLogin(ctx, "unknown.test")
	assert.Error(t, err)

	// StartLoginForApplication: invalid base URL
	_, err = f.service.StartLoginForApplication(ctx, "acme.test", "https://evil.test", "browser1")
	assert.ErrorIs(t, err, ErrInvalidInput)
}

func TestMoreService_CompleteCallback_Errors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 1. CompleteCallback with empty state
	_, err := f.service.CompleteCallback(ctx, "code", "")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// 2. CompleteCallback with nonexistent flow
	_, err = f.service.CompleteCallback(ctx, "code", "missing-state")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// 3. CompleteCallback with OIDC client factory error
	f.save(t, "uid-owner", "space_acme", "acme.test")
	now := f.now
	flow := dbo4sso.Flow{
		StateHash:          hash("bad-oidc-state"),
		SpaceID:            "space_acme",
		Protocol:           const4sso.ProtocolOIDC,
		Kind:               const4sso.FlowKindActivation,
		ActorUserID:        "uid-owner",
		ConfigVersion:      1,
		ExpectedDomain:     "acme.test",
		BrowserBindingHash: "bindhash",
		Nonce:              "nonce",
		PKCEVerifier:       "pkce",
		ApplicationBaseURL: "https://datatug.test",
		CreatedAt:          now,
		ExpiresAt:          now.Add(time.Hour),
	}
	_ = f.store.PutFlow(ctx, flow)
	f.client.err = errors.New("exchange failed")
	_, err = f.service.CompleteCallback(ctx, "code", "bad-oidc-state")
	assert.Error(t, err)

	// 4. CompleteCallback with unverified email
	f.client.err = nil
	f.client.identity.EmailVerified = false
	flow.StateHash = hash("unverified-email-state")
	_ = f.store.PutFlow(ctx, flow)
	_, err = f.service.CompleteCallback(ctx, "code", "unverified-email-state")
	assert.Error(t, err)

	// 5. CompleteCallback with email domain mismatch
	f.client.identity.EmailVerified = true
	f.client.identity.Email = "alice@other.test"
	flow.StateHash = hash("domain-mismatch-state")
	_ = f.store.PutFlow(ctx, flow)
	_, err = f.service.CompleteCallback(ctx, "code", "domain-mismatch-state")
	assert.Error(t, err)
}

// Configurable SAML client & factory for complete SAML coverage
type configurableSAMLClient struct {
	authURL string
	reqID   string
	authErr error
	ident   saml4sso.Identity
	verErr  error
}

func (c *configurableSAMLClient) AuthorizationURL(relayState string) (string, string, error) {
	if c.authErr != nil {
		return "", "", c.authErr
	}
	return c.authURL + "?RelayState=" + relayState, c.reqID, nil
}

func (c *configurableSAMLClient) VerifyResponse(_ *http.Request, _ string) (saml4sso.Identity, error) {
	return c.ident, c.verErr
}

type configurableSAMLFactory struct {
	client  *configurableSAMLClient
	newErr  error
	metaErr error
	valErr  error
}

func (f *configurableSAMLFactory) ValidateMetadata(metadataXML string) (string, error) {
	if f.valErr != nil {
		return "", f.valErr
	}
	if strings.TrimSpace(metadataXML) == "" {
		return "", errors.New("metadata required")
	}
	return "https://idp.acme.test/" + metadataXML, nil
}

func (f *configurableSAMLFactory) New(saml4sso.ProviderConfig) (saml4sso.Client, error) {
	if f.newErr != nil {
		return nil, f.newErr
	}
	return f.client, nil
}

func (f *configurableSAMLFactory) Metadata() ([]byte, error) {
	if f.metaErr != nil {
		return nil, f.metaErr
	}
	return []byte("<saml-meta/>"), nil
}

func TestMoreService_SAML_FullCoverage(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	samlClient := &configurableSAMLClient{
		authURL: "https://idp.acme.test/saml",
		reqID:   "saml-req-1",
		ident: saml4sso.Identity{
			Issuer:  "https://idp.acme.test/saml-meta",
			Subject: "subject-alice",
			Email:   "alice@acme.test",
			Name:    "Alice",
		},
	}
	samlFactory := &configurableSAMLFactory{client: samlClient}
	f.service.options.SAML = samlFactory

	// 1. SAMLMetadata
	meta, err := f.service.SAMLMetadata()
	assert.NoError(t, err)
	assert.Equal(t, []byte("<saml-meta/>"), meta)

	// SAMLMetadata when SAML is nil
	f.service.options.SAML = nil
	_, err = f.service.SAMLMetadata()
	assert.ErrorIs(t, err, ErrNotFound)

	// CompleteSAMLCallback when SAML is nil
	reqNilSAML, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", nil)
	_, err = f.service.CompleteSAMLCallback(ctx, reqNilSAML)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// Restore SAML factory
	f.service.options.SAML = samlFactory

	// CompleteSAMLCallback with invalid form body
	reqBadForm, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(";bad-form"))
	reqBadForm.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, reqBadForm)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// CompleteSAMLCallback with missing RelayState
	formEmpty := url.Values{}
	reqEmptyRelay, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formEmpty.Encode()))
	reqEmptyRelay.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, reqEmptyRelay)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// Save SAML config
	prep, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
	})
	require.NoError(t, err)
	f.dns.records[prep.DomainVerification.RecordName] = []string{prep.DomainVerification.RecordValue}
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme")
	require.NoError(t, err)

	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "saml-meta",
	})
	require.NoError(t, err)

	// Start SAML activation
	actResp, err := f.service.StartActivation(ctx, "uid-owner", "space_acme")
	require.NoError(t, err)
	assert.NotEmpty(t, actResp.AuthorizationURL)

	// Parse RelayState from redirect URL
	parsedURL, _ := url.Parse(actResp.AuthorizationURL)
	relayState := parsedURL.Query().Get("RelayState")

	// SAML factory New error
	samlFactory.newErr = errors.New("factory failed")
	formState := url.Values{"RelayState": {relayState}}
	reqFactoryErr, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formState.Encode()))
	reqFactoryErr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, reqFactoryErr)
	assert.Error(t, err)
	samlFactory.newErr = nil

	// Start new activation flow
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	relayState = parsedURL.Query().Get("RelayState")

	// SAML verify response error
	samlClient.verErr = errors.New("verification failed")
	formState = url.Values{"RelayState": {relayState}}
	reqVerErr, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formState.Encode()))
	reqVerErr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, reqVerErr)
	assert.Error(t, err)
	samlClient.verErr = nil

	// Start new activation flow: complete SAML activation successfully!
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	relayState = parsedURL.Query().Get("RelayState")

	formState = url.Values{"RelayState": {relayState}}
	reqSuccess, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formState.Encode()))
	reqSuccess.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	cbResult, err := f.service.CompleteSAMLCallback(ctx, reqSuccess)
	assert.NoError(t, err)
	assert.True(t, cbResult.Activated)

	// Start SAML login flow
	loginResp, err := f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginRelayState := parsedURL.Query().Get("RelayState")

	// Complete SAML login successfully!
	formLogin := url.Values{"RelayState": {loginRelayState}}
	reqLoginSuccess, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formLogin.Encode()))
	reqLoginSuccess.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	loginResult, err := f.service.CompleteSAMLCallback(ctx, reqLoginSuccess)
	assert.NoError(t, err)
	assert.False(t, loginResult.Activated)
	assert.NotEmpty(t, loginResult.RedirectURL)
	assert.Equal(t, "space_acme", loginResult.SpaceID)
}

func TestMoreService_Exchange_Errors(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	// 1. Empty code
	_, err := f.service.Exchange(ctx, "", "browser1")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// 2. Nonexistent code
	_, err = f.service.Exchange(ctx, "missing_code", "browser1")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	// 3. Expired exchange
	now := f.now
	f.store.exchanges[hash("expired_code")] = dbo4sso.Exchange{
		CodeHash:           hash("expired_code"),
		UserID:             "uid-alice",
		SpaceID:            "space_acme",
		Issuer:             testIssuer,
		Protocol:           const4sso.ProtocolOIDC,
		BrowserBindingHash: hash("browser1"),
		CreatedAt:          now.Add(-time.Hour),
		ExpiresAt:          now.Add(-time.Minute),
	}
	_, err = f.service.Exchange(ctx, "expired_code", "browser1")
	assert.ErrorIs(t, err, ErrInvalidFlow)
}

type errorStore struct {
	Store
	getConfigErr            error
	getConfigFunc           func(ctx context.Context, spaceID string) (dbo4sso.Config, error)
	saveConfigErr           error
	deleteConfigErr         error
	getDomainRouteErr       error
	getDomainRouteFunc      func(ctx context.Context, domain string) (dbo4sso.DomainRoute, error)
	getHostRouteErr         error
	putFlowErr              error
	consumeFlowErr          error
	activateErr             error
	getExternalIdentityErr  error
	linkExternalIdentityErr error
	putExchangeErr          error
	consumeExchangeErr      error
	appendAuditErr          error
}

func (s *errorStore) GetConfig(ctx context.Context, spaceID string) (dbo4sso.Config, error) {
	if s.getConfigFunc != nil {
		return s.getConfigFunc(ctx, spaceID)
	}
	if s.getConfigErr != nil {
		return dbo4sso.Config{}, s.getConfigErr
	}
	return s.Store.GetConfig(ctx, spaceID)
}

func (s *errorStore) SaveConfig(ctx context.Context, config dbo4sso.Config) error {
	if s.saveConfigErr != nil {
		return s.saveConfigErr
	}
	return s.Store.SaveConfig(ctx, config)
}

func (s *errorStore) DeleteConfig(ctx context.Context, spaceID string, expectedVersion int) error {
	if s.deleteConfigErr != nil {
		return s.deleteConfigErr
	}
	return s.Store.DeleteConfig(ctx, spaceID, expectedVersion)
}

func (s *errorStore) GetDomainRoute(ctx context.Context, domain string) (dbo4sso.DomainRoute, error) {
	if s.getDomainRouteFunc != nil {
		return s.getDomainRouteFunc(ctx, domain)
	}
	if s.getDomainRouteErr != nil {
		return dbo4sso.DomainRoute{}, s.getDomainRouteErr
	}
	return s.Store.GetDomainRoute(ctx, domain)
}

func (s *errorStore) GetHostRoute(ctx context.Context, host string) (dbo4sso.HostRoute, error) {
	if s.getHostRouteErr != nil {
		return dbo4sso.HostRoute{}, s.getHostRouteErr
	}
	return s.Store.GetHostRoute(ctx, host)
}

func (s *errorStore) PutFlow(ctx context.Context, flow dbo4sso.Flow) error {
	if s.putFlowErr != nil {
		return s.putFlowErr
	}
	return s.Store.PutFlow(ctx, flow)
}

func (s *errorStore) ConsumeFlow(ctx context.Context, stateHash string) (dbo4sso.Flow, error) {
	if s.consumeFlowErr != nil {
		return dbo4sso.Flow{}, s.consumeFlowErr
	}
	return s.Store.ConsumeFlow(ctx, stateHash)
}

func (s *errorStore) Activate(ctx context.Context, config dbo4sso.Config, route dbo4sso.DomainRoute, hostRoute *dbo4sso.HostRoute) error {
	if s.activateErr != nil {
		return s.activateErr
	}
	return s.Store.Activate(ctx, config, route, hostRoute)
}

func (s *errorStore) GetExternalIdentity(ctx context.Context, key string) (dbo4sso.ExternalIdentity, error) {
	if s.getExternalIdentityErr != nil {
		return dbo4sso.ExternalIdentity{}, s.getExternalIdentityErr
	}
	return s.Store.GetExternalIdentity(ctx, key)
}

func (s *errorStore) LinkExternalIdentity(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
	if s.linkExternalIdentityErr != nil {
		return s.linkExternalIdentityErr
	}
	return s.Store.LinkExternalIdentity(ctx, identity)
}

func (s *errorStore) PutExchange(ctx context.Context, exchange dbo4sso.Exchange) error {
	if s.putExchangeErr != nil {
		return s.putExchangeErr
	}
	return s.Store.PutExchange(ctx, exchange)
}

func (s *errorStore) ConsumeExchange(ctx context.Context, codeHash string) (dbo4sso.Exchange, error) {
	if s.consumeExchangeErr != nil {
		return dbo4sso.Exchange{}, s.consumeExchangeErr
	}
	return s.Store.ConsumeExchange(ctx, codeHash)
}

func (s *errorStore) AppendAudit(ctx context.Context, event dbo4sso.AuditEvent) error {
	if s.appendAuditErr != nil {
		return s.appendAuditErr
	}
	return s.Store.AppendAudit(ctx, event)
}

type errorCipher struct {
	secret4sso.Cipher
	encErr error
	decErr error
}

func (c *errorCipher) Encrypt(key, plaintext string) (string, error) {
	if c.encErr != nil {
		return "", c.encErr
	}
	return c.Cipher.Encrypt(key, plaintext)
}

func (c *errorCipher) Decrypt(key, ciphertext string) (string, error) {
	if c.decErr != nil {
		return "", c.decErr
	}
	return c.Cipher.Decrypt(key, ciphertext)
}

type errorUsers struct {
	UserDirectory
	findErr   error
	createErr error
	tokenErr  error
}

func (u *errorUsers) FindByEmail(ctx context.Context, email string) (string, bool, error) {
	if u.findErr != nil {
		return "", false, u.findErr
	}
	return u.UserDirectory.FindByEmail(ctx, email)
}

func (u *errorUsers) Create(ctx context.Context, email, name string) (string, error) {
	if u.createErr != nil {
		return "", u.createErr
	}
	return u.UserDirectory.Create(ctx, email, name)
}

func (u *errorUsers) CustomToken(ctx context.Context, userID, issuer string) (string, error) {
	if u.tokenErr != nil {
		return "", u.tokenErr
	}
	return u.UserDirectory.CustomToken(ctx, userID, issuer)
}

type errorSneatUsers struct {
	SneatUsers
	ensureErr error
}

func (u *errorSneatUsers) Ensure(ctx context.Context, userID string, identity Identity) error {
	if u.ensureErr != nil {
		return u.ensureErr
	}
	return u.SneatUsers.Ensure(ctx, userID, identity)
}

type errorMemberships struct {
	Memberships
	ensureErr error
}

func (m *errorMemberships) EnsureMember(ctx context.Context, userID, spaceID string, identity Identity) error {
	if m.ensureErr != nil {
		return m.ensureErr
	}
	return m.Memberships.EnsureMember(ctx, userID, spaceID, identity)
}

type errorOIDCFactory struct {
	oidc4sso.Factory
	newErr error
}

func (f *errorOIDCFactory) New(ctx context.Context, cfg oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	if f.newErr != nil {
		return nil, f.newErr
	}
	return f.Factory.New(ctx, cfg)
}

type errorTrustVerifier struct {
	oidc4sso.TrustVerifier
	valErr   error
	verErr   error
	evidence *oidc4sso.TrustEvidence
}

func (v *errorTrustVerifier) ValidateConfiguration(config dbo4sso.Config, domain string) error {
	if v.valErr != nil {
		return v.valErr
	}
	return v.TrustVerifier.ValidateConfiguration(config, domain)
}

func (v *errorTrustVerifier) Verify(ctx context.Context, config dbo4sso.Config, identity oidc4sso.Identity, domain, clientSecret string) (oidc4sso.TrustEvidence, error) {
	if v.verErr != nil {
		return oidc4sso.TrustEvidence{}, v.verErr
	}
	if v.evidence != nil {
		return *v.evidence, nil
	}
	return v.TrustVerifier.Verify(ctx, config, identity, domain, clientSecret)
}

func TestMoreService_ExhaustiveErrorBranches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	errStore := &errorStore{Store: f.store}
	f.service.options.Store = errStore

	errCipher := &errorCipher{Cipher: f.service.options.Cipher}
	f.service.options.Cipher = errCipher

	errUsers := &errorUsers{UserDirectory: f.service.options.Users}
	f.service.options.Users = errUsers

	errSneatUsers := &errorSneatUsers{SneatUsers: f.service.options.SneatUsers}
	f.service.options.SneatUsers = errSneatUsers

	errMemberships := &errorMemberships{Memberships: f.service.options.Memberships}
	f.service.options.Memberships = errMemberships

	errOIDC := &errorOIDCFactory{Factory: f.service.options.OIDC}
	f.service.options.OIDC = errOIDC

	errTrust := &errorTrustVerifier{TrustVerifier: f.service.options.Trust}
	f.service.options.Trust = errTrust

	// 1. DiscoverForHost: Store error on GetHostRoute
	errStore.getHostRouteErr = errors.New("db host err")
	_, err := f.service.DiscoverForHost(ctx, "alice@acme.test", "acme.sneat.work")
	assert.Error(t, err)
	errStore.getHostRouteErr = nil

	// Discover: Store error on GetDomainRoute
	errStore.getDomainRouteErr = errors.New("db domain err")
	_, err = f.service.Discover(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getDomainRouteErr = nil

	// Discover: Store error on GetConfig
	f.store.domains["acme.test"] = dbo4sso.DomainRoute{Domain: "acme.test", SpaceID: "space_acme"}
	errStore.getConfigErr = errors.New("db config err")
	_, err = f.service.Discover(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getConfigErr = nil

	// 2. SaveConfig error branches
	// normalizeDomain error
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{SpaceID: "space_acme", EmailDomain: "bad-domain"})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// normalizeProvider error
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: "bad-proto"})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// normalizeLoginHost error
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{SpaceID: "space_acme", EmailDomain: "acme.test", LoginHost: "http://bad-host"})
	assert.Error(t, err)

	// GetConfig error (non-NotFound)
	errStore.getConfigErr = errors.New("get config db err")
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "secret",
	})
	assert.Error(t, err)
	errStore.getConfigErr = nil

	// Cipher.Encrypt error
	errCipher.encErr = errors.New("encrypt failed")
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "secret",
	})
	assert.Error(t, err)
	errCipher.encErr = nil

	// SAML without SAML factory
	f.service.options.SAML = nil
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "<metadata/>",
	})
	assert.Error(t, err)
	f.service.options.SAML = fakeSAMLFactory{}

	// SAML ValidateMetadata error
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "   ",
	})
	assert.Error(t, err)

	// Store.SaveConfig error
	errStore.saveConfigErr = errors.New("store save err")
	_, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
		Issuer: testIssuer, ClientID: "cid", ClientSecret: "secret",
	})
	assert.Error(t, err)
	errStore.saveConfigErr = nil

	// 3. PrepareDomain error branches
	// normalizeProvider error
	_, err = f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: "bad-proto",
	})
	assert.ErrorIs(t, err, ErrInvalidInput)

	// PrepareDomain with existing config changing domain/protocol/preset (hits line 289)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	prepSAML, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
	})
	assert.NoError(t, err)
	assert.NotNil(t, prepSAML.DomainVerification)

	// Store.GetConfig non-NotFound error
	errStore.getConfigErr = errors.New("db get err")
	_, err = f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.Error(t, err)
	errStore.getConfigErr = nil

	// Store.SaveConfig error in PrepareDomain
	errStore.saveConfigErr = errors.New("save err")
	_, err = f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.Error(t, err)
	errStore.saveConfigErr = nil

	// 4. VerifyDomain error branches
	// Store.SaveConfig error in VerifyDomain
	f.dns.records[prepSAML.DomainVerification.RecordName] = []string{prepSAML.DomainVerification.RecordValue}
	errStore.saveConfigErr = errors.New("save err in verify")
	_, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errStore.saveConfigErr = nil

	// 5. Disable and Delete error branches
	f.save(t, "uid-owner", "space_acme", "acme.test")
	// Disable when configured
	_, err = f.service.Disable(ctx, "uid-owner", "space_acme")
	assert.NoError(t, err)
	// Disable again -> hits line 349 (config.Status == StatusDisabled)
	disResp, err := f.service.Disable(ctx, "uid-owner", "space_acme")
	assert.NoError(t, err)
	assert.Equal(t, const4sso.StatusDisabled, disResp.Status)

	// Disable SaveConfig error
	cfg, _ := f.store.GetConfig(ctx, "space_acme")
	cfg.Status = const4sso.StatusActive
	cfg.VerifiedAt = &f.now
	cfg.VerifiedByUserID = "uid-owner"
	cfg.Version++
	_ = f.store.SaveConfig(ctx, cfg)
	errStore.saveConfigErr = errors.New("save err in disable")
	_, err = f.service.Disable(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errStore.saveConfigErr = nil

	// Delete: Store.DeleteConfig error
	errStore.deleteConfigErr = errors.New("del err")
	err = f.service.Delete(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errStore.deleteConfigErr = nil

	// 6. StartActivation error branches
	// SAML without domain verified
	samlClient := &configurableSAMLClient{authURL: "https://idp.acme.test/saml", reqID: "req-1"}
	samlFactory := &configurableSAMLFactory{client: samlClient}
	f.service.options.SAML = samlFactory

	cfgSAML := dbo4sso.Config{
		SpaceID: "space_saml", Protocol: const4sso.ProtocolSAML, Status: const4sso.StatusConfigured,
		EmailDomains: []string{"saml.test"}, Version: 1, SAMLIDPEntityID: "idp", SAMLIDPMetadataXML: "meta",
		UpdatedAt: f.now, UpdatedByUserID: "uid-owner",
	}
	f.store.configs["space_saml"] = cfgSAML
	f.fakeAdmin("space_saml", "uid-owner")

	_, err = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	assert.Error(t, err)

	// Unknown protocol in StartActivation
	cfgUnknown := cfgSAML
	cfgUnknown.Protocol = "unknown"
	f.store.configs["space_saml"] = cfgUnknown
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// 7. start error branches
	f.save(t, "uid-owner", "space_acme", "acme.test")
	// Random error for state
	f.service.options.Random = func() (string, error) { return "", errors.New("random state err") }
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// Random error for browserBinding
	callCount := 0
	f.service.options.Random = func() (string, error) {
		callCount++
		if callCount == 2 {
			return "", errors.New("random browser binding err")
		}
		return fmt.Sprintf("rand-%d", callCount), nil
	}
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// Random error for Nonce in OIDC
	callCount = 0
	f.service.options.Random = func() (string, error) {
		callCount++
		if callCount == 3 {
			return "", errors.New("random nonce err")
		}
		return fmt.Sprintf("rand-%d", callCount), nil
	}
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)

	// Reset random
	f.service.options.Random = func() (string, error) { f.next++; return fmt.Sprintf("random-%d", f.next), nil }

	// Decrypt error in start
	errCipher.decErr = errors.New("decrypt err")
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errCipher.decErr = nil

	// OIDC.New error in start
	errOIDC.newErr = errors.New("oidc new err")
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errOIDC.newErr = nil

	// Store.PutFlow error in start
	errStore.putFlowErr = errors.New("put flow err")
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	assert.Error(t, err)
	errStore.putFlowErr = nil

	// SAML errors in start
	cfgSAML.DomainVerification = &dbo4sso.DomainVerification{
		RecordName: "_sneat-sso.saml.test", RecordValue: "val",
		RequestedAt: f.now, VerifiedAt: &f.now, VerifiedByUserID: "uid-owner",
	}
	cfgSAML.Protocol = const4sso.ProtocolSAML
	f.store.configs["space_saml"] = cfgSAML

	// SAML is nil in start
	f.service.options.SAML = nil
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	assert.Error(t, err)
	f.service.options.SAML = samlFactory

	// SAML.New error in start
	samlFactory.newErr = errors.New("saml new err")
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	assert.Error(t, err)
	samlFactory.newErr = nil

	// SAML.AuthorizationURL error in start
	samlClient.authErr = errors.New("auth url err")
	_, err = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	assert.Error(t, err)
	samlClient.authErr = nil

	// 8. StartLogin error branches
	// DomainRoute store error
	errStore.getDomainRouteErr = errors.New("domain route err")
	_, err = f.service.StartLogin(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getDomainRouteErr = nil

	// Config store error
	errStore.getConfigErr = errors.New("get config err")
	_, err = f.service.StartLogin(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getConfigErr = nil

	// 9. CompleteCallback error branches
	actResp, err := f.service.StartActivation(ctx, "uid-owner", "space_acme")
	require.NoError(t, err)
	parsedURL, _ := url.Parse(actResp.AuthorizationURL)
	oidcState := parsedURL.Query().Get("state")

	// Decrypt error in CompleteCallback
	errCipher.decErr = errors.New("decrypt err")
	_, err = f.service.CompleteCallback(ctx, oidcState, "code1")
	assert.Error(t, err)
	errCipher.decErr = nil

	// Start fresh activation flow for OIDC.New error
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	oidcState = parsedURL.Query().Get("state")

	errOIDC.newErr = errors.New("oidc new err")
	_, err = f.service.CompleteCallback(ctx, oidcState, "code1")
	assert.Error(t, err)
	errOIDC.newErr = nil

	// Start fresh activation flow for trust evidence EmailTrusted=false
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	oidcState = parsedURL.Query().Get("state")

	errTrust.evidence = &oidc4sso.TrustEvidence{ProviderKind: "generic", EmailTrusted: false}
	_, err = f.service.CompleteCallback(ctx, oidcState, "code1")
	assert.Error(t, err)
	errTrust.evidence = nil

	// Start fresh activation flow for trust error
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_acme")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	oidcState = parsedURL.Query().Get("state")

	errTrust.verErr = errors.New("trust verify err")
	_, err = f.service.CompleteCallback(ctx, oidcState, "code1")
	assert.Error(t, err)
	errTrust.verErr = nil

	// 10. CompleteSAMLCallback error branches
	// Verified SAML identity outside DNS verified email domain
	actResp, _ = f.service.StartActivation(ctx, "uid-owner", "space_saml")
	parsedURL, _ = url.Parse(actResp.AuthorizationURL)
	samlRelayState := parsedURL.Query().Get("RelayState")

	samlClient.ident.Email = "alice@wrongdomain.test"
	formState := url.Values{"RelayState": {samlRelayState}}
	reqBadEmail, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formState.Encode()))
	reqBadEmail.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, reqBadEmail)
	assert.Error(t, err)

	// SAML login when status is not active
	samlClient.ident.Email = "alice@saml.test"
	samlClient.ident.Issuer = "idp"
	loginResp, err := f.service.StartLogin(ctx, "alice@saml.test")
	if err == nil {
		parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
		samlRelayState = parsedURL.Query().Get("RelayState")
		formState = url.Values{"RelayState": {samlRelayState}}
		reqLogin, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(formState.Encode()))
		reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_, _ = f.service.CompleteSAMLCallback(ctx, reqLogin)
	}

	// 11. completeLogin error branches (tested via CompleteCallback during login flow)
	f.activateDirect(t, "space_acme", "acme.test")

	// Users.Create error
	loginResp, err = f.service.StartLogin(ctx, "newuser@acme.test")
	require.NoError(t, err)
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState := parsedURL.Query().Get("state")

	f.client.identity.Email = "newuser@acme.test"
	f.client.identity.Subject = "new-subject"
	errUsers.createErr = errors.New("create user err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errUsers.createErr = nil

	// Store.LinkExternalIdentity error (for new identity)
	loginResp, _ = f.service.StartLogin(ctx, "newuser@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	errStore.linkExternalIdentityErr = errors.New("link err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errStore.linkExternalIdentityErr = nil

	// Store.GetExternalIdentity error (non-NotFound)
	loginResp, _ = f.service.StartLogin(ctx, "alice@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	f.client.identity.Email = "alice@acme.test"
	f.client.identity.Subject = "subject-alice"
	errStore.getExternalIdentityErr = errors.New("get ident err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errStore.getExternalIdentityErr = nil

	// SneatUsers.Ensure error
	loginResp, _ = f.service.StartLogin(ctx, "alice@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	errSneatUsers.ensureErr = errors.New("ensure err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errSneatUsers.ensureErr = nil

	// Memberships.EnsureMember error
	loginResp, _ = f.service.StartLogin(ctx, "alice@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	errMemberships.ensureErr = errors.New("membership err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errMemberships.ensureErr = nil

	// Store.PutExchange error
	loginResp, _ = f.service.StartLogin(ctx, "alice@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	errStore.putExchangeErr = errors.New("put exchange err")
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	errStore.putExchangeErr = nil

	// Random error in completeLogin
	loginResp, _ = f.service.StartLogin(ctx, "alice@acme.test")
	parsedURL, _ = url.Parse(loginResp.AuthorizationURL)
	loginState = parsedURL.Query().Get("state")
	f.service.options.Random = func() (string, error) { return "", errors.New("random code err") }
	_, err = f.service.CompleteCallback(ctx, loginState, "code1")
	assert.Error(t, err)
	f.service.options.Random = func() (string, error) { f.next++; return fmt.Sprintf("random-%d", f.next), nil }

	// 12. Exchange: CustomToken error
	cbRes, err := f.service.CompleteCallback(ctx, loginState, "code1")
	if err == nil && cbRes.RedirectURL != "" {
		parsedCbURL, _ := url.Parse(cbRes.RedirectURL)
		code := parsedCbURL.Query().Get("code")
		errUsers.tokenErr = errors.New("token err")
		_, err = f.service.Exchange(ctx, code, loginResp.BrowserBinding)
		assert.Error(t, err)
		errUsers.tokenErr = nil
	}

	// 13. authorize: empty userID or spaceID
	assert.ErrorIs(t, f.service.authorize(ctx, "", "space_acme"), ErrForbidden)
	assert.ErrorIs(t, f.service.authorize(ctx, "uid-owner", ""), ErrForbidden)

	// 14. Helper functions coverage
	assert.False(t, containsDomain([]string{"a.com"}, "b.com"))
	assert.Equal(t, "saml-idp", configProviderID(dbo4sso.Config{Protocol: const4sso.ProtocolSAML, SAMLIDPEntityID: "saml-idp"}))
	assert.False(t, domainVerified(dbo4sso.Config{}))

	_, _, err = normalizeProvider(const4sso.ProtocolOIDC, "unsupported-preset")
	assert.ErrorIs(t, err, ErrInvalidInput)

	_, _, err = normalizeProvider(const4sso.ProtocolSAML, "unsupported-saml-preset")
	assert.ErrorIs(t, err, ErrInvalidInput)

	_, _, err = normalizeProvider("unsupported-protocol", "")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// randomToken error via randRead
	oldRand := randRead
	randRead = func([]byte) (int, error) { return 0, errors.New("entropy error") }
	_, err = randomToken()
	assert.Error(t, err)
	randRead = oldRand

	// AppendAudit error logging in audit
	errStore.appendAuditErr = errors.New("audit append err")
	f.service.audit(ctx, dbo4sso.Config{SpaceID: "s1", EmailDomains: []string{"acme.test"}}, "test", "fail", "u1", "u2")
	errStore.appendAuditErr = nil
}

func (f *fixture) fakeAdmin(spaceID, userID string) {
	if a, ok := f.service.options.Access.(fakeAccess); ok {
		a.admins[spaceID] = userID
	}
}

func (f *fixture) activateDirect(t *testing.T, spaceID, domain string) {
	t.Helper()
	f.save(t, "uid-owner", spaceID, domain)
	cfg, err := f.store.GetConfig(context.Background(), spaceID)
	require.NoError(t, err)
	cfg.Status = const4sso.StatusActive
	cfg.TrustEvidence = "verified"
	cfg.VerifiedAt = &f.now
	cfg.VerifiedByUserID = "uid-owner"
	cfg.Version++
	require.NoError(t, f.store.SaveConfig(context.Background(), cfg))
	require.NoError(t, f.store.Activate(context.Background(), cfg, dbo4sso.DomainRoute{
		Domain: domain, SpaceID: spaceID, Status: const4sso.StatusActive,
		ConfigVersion: cfg.Version, Issuer: cfg.Issuer, ActivatedAt: f.now,
	}, nil))
}

func TestMoreService_FinalMissingBlocks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	errStore := &errorStore{Store: f.store}
	f.service.options.Store = errStore

	errUsers := &errorUsers{UserDirectory: f.service.options.Users}
	f.service.options.Users = errUsers

	// 1. Line 250: SaveConfig with SAML ValidateMetadata error
	samlFac := &configurableSAMLFactory{valErr: errors.New("bad saml metadata")}
	f.service.options.SAML = samlFac
	f.save(t, "uid-owner", "space_acme", "acme.test")
	_, err := f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		SAMLIDPMetadataXML: "<bad/>",
	})
	assert.Error(t, err)
	f.service.options.SAML = fakeSAMLFactory{}

	// 2. Line 295: PrepareDomain with Random error in newDomainChallenge
	f.service.options.Random = func() (string, error) { return "", errors.New("rand error") }
	_, err = f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: "space_acme", EmailDomain: "randomfail.test", Protocol: const4sso.ProtocolOIDC,
	})
	assert.Error(t, err)
	f.service.options.Random = func() (string, error) { f.next++; return fmt.Sprintf("random-%d", f.next), nil }

	// 3. Line 430 & Line 434: StartLogin errors
	f.activateDirect(t, "space_acme", "acme.test")

	// Line 430: 2nd call to GetDomainRoute fails in StartLogin
	callCount := 0
	errStore.getDomainRouteFunc = func(c context.Context, d string) (dbo4sso.DomainRoute, error) {
		callCount++
		if callCount == 2 {
			return dbo4sso.DomainRoute{}, errors.New("2nd route fail")
		}
		return errStore.Store.GetDomainRoute(c, d)
	}
	_, err = f.service.StartLogin(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getDomainRouteFunc = nil

	// Line 434: GetConfig fails on 2nd call in StartLogin
	cfgCount := 0
	errStore.getConfigFunc = func(c context.Context, id string) (dbo4sso.Config, error) {
		cfgCount++
		if cfgCount == 2 {
			return dbo4sso.Config{}, errors.New("2nd get config fail")
		}
		return errStore.Store.GetConfig(c, id)
	}
	_, err = f.service.StartLogin(ctx, "alice@acme.test")
	assert.Error(t, err)
	errStore.getConfigFunc = nil

	// 4. Line 479: start when ProtocolSAML and SAML is nil (via StartLogin)
	f.store.configs["space_saml_active"] = dbo4sso.Config{
		SpaceID: "space_saml_active", Protocol: const4sso.ProtocolSAML, Status: const4sso.StatusActive,
		EmailDomains: []string{"saml.test"}, Version: 1, SAMLIDPEntityID: "idp", SAMLIDPMetadataXML: "<meta/>",
		DomainVerification: &dbo4sso.DomainVerification{VerifiedAt: &f.now},
		TrustEvidence:      "evidence", VerifiedAt: &f.now, VerifiedByUserID: "uid-owner",
		UpdatedAt: f.now, UpdatedByUserID: "uid-owner",
	}
	f.store.domains["saml.test"] = dbo4sso.DomainRoute{
		Domain: "saml.test", SpaceID: "space_saml_active", Status: const4sso.StatusActive, Protocol: const4sso.ProtocolSAML,
		ConfigVersion: 1, Issuer: "idp",
	}

	f.service.options.SAML = nil
	_, err = f.service.StartLogin(ctx, "alice@saml.test")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "SAML is not configured")
	f.service.options.SAML = fakeSAMLFactory{}

	// 5. Line 490: start with unknown protocol
	f.store.domains["unknownproto.test"] = dbo4sso.DomainRoute{
		Domain: "unknownproto.test", SpaceID: "space_unknown", Status: const4sso.StatusActive, Protocol: "unknown",
	}
	f.store.configs["space_unknown"] = dbo4sso.Config{
		SpaceID: "space_unknown", Protocol: "unknown", Status: const4sso.StatusActive, EmailDomains: []string{"unknownproto.test"},
	}
	_, err = f.service.StartLogin(ctx, "user@unknownproto.test")
	assert.ErrorIs(t, err, ErrInvalidInput)

	// 6. Line 521: CompleteCallback with ExchangeAndVerify error
	startResp, err := f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ := url.Parse(startResp.AuthorizationURL)
	st := pURL.Query().Get("state")

	f.client.err = errors.New("exchange failed")
	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.Error(t, err)
	f.client.err = nil

	// 7. Line 528: CompleteCallback with email domain mismatch
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	f.client.identity.Email = "alice@different.test"
	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.Error(t, err)
	f.client.identity.Email = "alice@acme.test"

	// 8. Line 545: CompleteCallback when login flow but config.Status != StatusActive
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	cfg, _ := f.store.GetConfig(ctx, "space_acme")
	cfg.Status = const4sso.StatusDisabled
	f.store.configs["space_acme"] = cfg

	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	cfg.Status = const4sso.StatusActive
	f.store.configs["space_acme"] = cfg

	// 9. Line 548 & Line 765: validateActiveIdentity error when !identity.EmailVerified
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	f.client.identity.EmailVerified = false
	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.Error(t, err)
	f.client.identity.EmailVerified = true

	// 10. Line 579: CompleteSAMLCallback with SAML identity email outside domain
	samlClient := &configurableSAMLClient{
		authURL: "https://idp.acme.test/saml", reqID: "req-saml-1",
		ident: saml4sso.Identity{
			Issuer: "idp", Subject: "sub", Email: "alice@wrong.test",
		},
	}
	samlFactory := &configurableSAMLFactory{client: samlClient}
	f.service.options.SAML = samlFactory

	f.store.configs["space_saml_active"] = dbo4sso.Config{
		SpaceID: "space_saml_active", Protocol: const4sso.ProtocolSAML, Status: const4sso.StatusActive,
		EmailDomains: []string{"saml.test"}, Version: 1, SAMLIDPEntityID: "idp", SAMLIDPMetadataXML: "<meta/>",
		DomainVerification: &dbo4sso.DomainVerification{
			RecordName:       "_sneat-sso.saml.test",
			RecordValue:      "sneat-domain-verification=random-1",
			RequestedAt:      f.now,
			VerifiedAt:       &f.now,
			VerifiedByUserID: "uid-owner",
		},
		TrustEvidence: "evidence", VerifiedAt: &f.now, VerifiedByUserID: "uid-owner",
		UpdatedAt: f.now, UpdatedByUserID: "uid-owner",
	}
	f.store.domains["saml.test"] = dbo4sso.DomainRoute{
		Domain: "saml.test", SpaceID: "space_saml_active", Status: const4sso.StatusActive, Protocol: const4sso.ProtocolSAML,
		ConfigVersion: 1, Issuer: "idp",
	}

	startResp, err = f.service.StartLogin(ctx, "alice@saml.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	relayState := pURL.Query().Get("RelayState")

	form := url.Values{"RelayState": {relayState}}
	req, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, req)
	assert.Error(t, err)

	// 11. Line 591: CompleteSAMLCallback when config.TrustEvidence == ""
	samlClient.ident.Email = "alice@saml.test"
	startResp, err = f.service.StartLogin(ctx, "alice@saml.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	relayState = pURL.Query().Get("RelayState")

	cfgSAML := f.store.configs["space_saml_active"]
	cfgSAML.TrustEvidence = ""
	f.store.configs["space_saml_active"] = cfgSAML

	form = url.Values{"RelayState": {relayState}}
	req, _ = http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, err = f.service.CompleteSAMLCallback(ctx, req)
	assert.ErrorIs(t, err, ErrInvalidFlow)

	cfgSAML.TrustEvidence = "evidence"
	f.store.configs["space_saml_active"] = cfgSAML

	// 12. Line 606: consumeFlow when !containsDomain(config.EmailDomains, flow.ExpectedDomain)
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	cfgAcme, _ := f.store.GetConfig(ctx, "space_acme")
	origDomains := cfgAcme.EmailDomains
	cfgAcme.EmailDomains = []string{"otherdomain.test"}
	f.store.configs["space_acme"] = cfgAcme

	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.ErrorIs(t, err, ErrInvalidFlow)

	cfgAcme.EmailDomains = origDomains
	f.store.configs["space_acme"] = cfgAcme

	// 13. Line 620: completeActivation when authorize fails
	f.fakeAdmin("space_auth_test", "uid-owner")
	f.save(t, "uid-owner", "space_auth_test", "acme.test")
	startResp, err = f.service.StartActivation(ctx, "uid-owner", "space_auth_test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	delete(f.service.options.Access.(fakeAccess).admins, "space_auth_test")
	_, err = f.service.CompleteCallback(ctx, st, "code-x")
	assert.Error(t, err)
	f.service.options.Access.(fakeAccess).admins["space_auth_test"] = "uid-owner"

	// 14. Line 683: completeLogin with existing linked identity, and LinkExternalIdentity fails
	// Successful login first to create linked identity
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")
	cbRes, err := f.service.CompleteCallback(ctx, st, "code-1")
	require.NoError(t, err)
	assert.NotEmpty(t, cbRes.RedirectURL)

	// Second login with alice (now linked exists)
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")

	errStore.linkExternalIdentityErr = errors.New("relink err")
	_, err = f.service.CompleteCallback(ctx, st, "code-2")
	assert.Error(t, err)
	errStore.linkExternalIdentityErr = nil

	// 15. Line 723: Exchange CustomToken error
	startResp, err = f.service.StartLogin(ctx, "alice@acme.test")
	require.NoError(t, err)
	pURL, _ = url.Parse(startResp.AuthorizationURL)
	st = pURL.Query().Get("state")
	cbRes, err = f.service.CompleteCallback(ctx, st, "code-3")
	require.NoError(t, err)
	require.NotEmpty(t, cbRes.RedirectURL)

	pCbURL, _ := url.Parse(cbRes.RedirectURL)
	code := pCbURL.Query().Get("code")

	errUsers.tokenErr = errors.New("custom token failed")
	_, err = f.service.Exchange(ctx, code, startResp.BrowserBinding)
	assert.Error(t, err)
	errUsers.tokenErr = nil
}
