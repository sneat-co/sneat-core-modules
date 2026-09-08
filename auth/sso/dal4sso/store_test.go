// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestStoreActivationAndSingleUseRecords(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC)
	config := configured("space_acme", "acme.test", now)
	if err = store.SaveConfig(ctx, config); err != nil {
		t.Fatal(err)
	}
	if _, err = store.GetDomainRoute(ctx, "acme.test"); !errors.Is(err, facade4sso.ErrNotFound) {
		t.Fatalf("inactive config unexpectedly created route: %v", err)
	}
	verifiedAt := now.Add(time.Minute)
	config.Status = const4sso.StatusActive
	config.ProviderKind = "trusted_generic"
	config.TrustEvidence = "operator_allowlist"
	config.VerifiedAt = &verifiedAt
	config.VerifiedByUserID = "uid-owner"
	route := dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "space_acme", Status: const4sso.StatusActive,
		Issuer: config.Issuer, ConfigVersion: config.Version, ActivatedAt: verifiedAt,
	}
	if err = store.Activate(ctx, config, route, nil); err != nil {
		t.Fatal(err)
	}
	loadedRoute, err := store.GetDomainRoute(ctx, "acme.test")
	if err != nil || loadedRoute.SpaceID != "space_acme" {
		t.Fatalf("route not stored: %+v %v", loadedRoute, err)
	}

	flow := dbo4sso.Flow{
		StateHash: "state-hash", Kind: const4sso.FlowKindLogin, Protocol: const4sso.ProtocolOIDC, SpaceID: "space_acme", ExpectedDomain: "acme.test",
		BrowserBindingHash: "binding-hash", Nonce: "nonce", PKCEVerifier: "pkce", ConfigVersion: 1,
		ApplicationBaseURL: "https://datatug.test", CreatedAt: now, ExpiresAt: now.Add(time.Minute),
	}
	if err = store.PutFlow(ctx, flow); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeFlow(ctx, flow.StateHash); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ConsumeFlow(ctx, flow.StateHash); !errors.Is(err, facade4sso.ErrInvalidFlow) {
		t.Fatalf("flow was reusable: %v", err)
	}
}

func TestStorePreventsDuplicateDomainAndIdentityClaims(t *testing.T) {
	ctx := context.Background()
	store, err := NewStore(sneatcoretesting.NewMemoryDB())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC)
	first := configured("space_first", "acme.test", now)
	second := configured("space_second", "acme.test", now)
	for _, config := range []dbo4sso.Config{first, second} {
		if err = store.SaveConfig(ctx, config); err != nil {
			t.Fatal(err)
		}
	}
	activate := func(config dbo4sso.Config) error {
		config.Status = const4sso.StatusActive
		config.ProviderKind = "trusted_generic"
		config.TrustEvidence = "operator_allowlist"
		config.VerifiedAt = &now
		config.VerifiedByUserID = "uid-owner"
		return store.Activate(ctx, config, dbo4sso.DomainRoute{
			Domain: "acme.test", SpaceID: config.SpaceID, Status: const4sso.StatusActive,
			Issuer: config.Issuer, ConfigVersion: config.Version, ActivatedAt: now,
		}, nil)
	}
	if err = activate(first); err != nil {
		t.Fatal(err)
	}
	if err = activate(second); !errors.Is(err, facade4sso.ErrDomainClaimed) {
		t.Fatalf("duplicate domain claim returned %v", err)
	}

	identity := dbo4sso.ExternalIdentity{
		Key: "identity-key", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test", Subject: "subject",
		UserID: "uid-first", SpaceIDs: []string{"space_first"}, EmailAtLinkTime: "alice@acme.test", LinkedAt: now,
	}
	if err = store.LinkExternalIdentity(ctx, identity); err != nil {
		t.Fatal(err)
	}
	identity.UserID = "uid-second"
	if err = store.LinkExternalIdentity(ctx, identity); !errors.Is(err, facade4sso.ErrIdentityClaimed) {
		t.Fatalf("identity relink returned %v", err)
	}
}

func configured(spaceID, domain string, now time.Time) dbo4sso.Config {
	return dbo4sso.Config{
		SpaceID: spaceID, Protocol: const4sso.ProtocolOIDC, Status: const4sso.StatusConfigured,
		EmailDomains: []string{domain}, Issuer: "https://idp.test", ClientID: "client", EncryptedClientSecret: "v1:secret",
		Version: 1, UpdatedAt: now, UpdatedByUserID: "uid-owner",
	}
}
