// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

var initSSOPolicyOnce sync.Once

func ensureSSOTestPolicy(t *testing.T) {
	t.Helper()
	var installErr error
	initSSOPolicyOnce.Do(func() {
		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{
			"reserved-sso-user",
			"reserved-linked-user",
			"reserved-created-user",
			"reserved-exchange-user",
		})
		if err != nil {
			installErr = err
			return
		}
		installErr = accountguard.InstallPolicy(p)
	})
	if installErr != nil {
		t.Fatalf("failed to install test policy: %v", installErr)
	}
}

type countedLinkStore struct {
	Store
	linkCalls int
}

func (s *countedLinkStore) LinkExternalIdentity(ctx context.Context, identity dbo4sso.ExternalIdentity) error {
	s.linkCalls++
	return s.Store.LinkExternalIdentity(ctx, identity)
}

func TestCompleteCallback_OIDC_AccountGuard(t *testing.T) {
	ensureSSOTestPolicy(t)
	ctx := context.Background()

	t.Run("real_OIDC_CompleteCallback_boundary_with_reserved_linked_uid", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		// Pre-link the identity to a reserved UID
		identityKey := externalIdentityKey(const4sso.ProtocolOIDC, testIssuer, f.client.identity.Subject)
		initialIdentity := dbo4sso.ExternalIdentity{
			Key: identityKey, Provider: const4sso.ProtocolOIDC, Issuer: testIssuer, Subject: f.client.identity.Subject,
			UserID: "reserved-linked-user", SpaceIDs: []string{"space_acme"}, EmailAtLinkTime: "alice@acme.test",
			LinkedAt: f.now,
		}
		if err := f.store.LinkExternalIdentity(ctx, initialIdentity); err != nil {
			t.Fatalf("setup link failed: %v", err)
		}

		cStore := &countedLinkStore{Store: f.service.options.Store}
		f.service.options.Store = cStore

		login, err := f.service.StartLogin(ctx, "alice@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		// Execute through actual CompleteCallback boundary
		_, err = f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		if cStore.linkCalls != 0 {
			t.Fatalf("expected 0 LinkExternalIdentity calls after fixture seeding, got %d", cStore.linkCalls)
		}
		// Assert zero forbidden link/Ensure/member/exchange effects
		if stored := f.store.identities[identityKey]; stored.LinkedAt != initialIdentity.LinkedAt || len(stored.SpaceIDs) != 1 {
			t.Fatalf("stored external identity unexpectedly relinked/mutated: %+v", stored)
		}
		if f.sneatUsers.ensured["reserved-linked-user"] != 0 {
			t.Fatalf("expected 0 Ensure calls, got %d", f.sneatUsers.ensured["reserved-linked-user"])
		}
		if f.memberships.members["reserved-linked-user/space_acme"] {
			t.Fatalf("expected user NOT to be ensured as member")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})

	t.Run("provider_error_precedence_retained_over_guard", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		// Provider fails with bad state before reaching any account guard checks
		_, err := f.service.CompleteCallback(ctx, "nonexistent-state", "oidc-code")
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow on invalid state, got: %v", err)
		}
		if errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("ordinary provider error must not be relabeled as reserved UID denial")
		}
	})

	t.Run("legitimate_notfound_branches_to_create_and_rejects_reserved_create_result", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		f.client.identity.Subject = "subject-unlinked-new"
		f.client.identity.Email = "newuser@acme.test"

		// Empty email lookup (legitimate not-found branch) -> branches to Users.Create
		delete(f.users.byEmail, "newuser@acme.test")
		createCalls := 0
		customUsers := &customUserDirectory{
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				createCalls++
				return "reserved-created-user", nil
			},
		}
		f.service.options.Users = customUsers

		login, err := f.service.StartLogin(ctx, "newuser@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		_, err = f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for reserved Create result, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		if createCalls != 1 {
			t.Fatalf("expected 1 Create call on legitimate not-found lookup, got %d", createCalls)
		}
		// Assert zero forbidden link/Ensure/member/exchange effects
		identityKey := externalIdentityKey(const4sso.ProtocolOIDC, testIssuer, f.client.identity.Subject)
		if _, ok := f.store.identities[identityKey]; ok {
			t.Fatalf("expected 0 link records written on reserved Create rejection")
		}
		if f.sneatUsers.ensured["reserved-created-user"] != 0 {
			t.Fatalf("expected 0 Ensure calls following rejection, got %d", f.sneatUsers.ensured["reserved-created-user"])
		}
		if f.memberships.members["reserved-created-user/space_acme"] {
			t.Fatalf("expected 0 member records")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})

	t.Run("malformed_blank_create_result_rejected_with_invalid_uid", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		f.client.identity.Subject = "subject-blank-result"
		f.client.identity.Email = "blank@acme.test"

		delete(f.users.byEmail, "blank@acme.test")
		customUsers := &customUserDirectory{
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				return "   ", nil // blank created UID
			},
		}
		f.service.options.Users = customUsers

		login, err := f.service.StartLogin(ctx, "blank@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		_, err = f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID on blank created UID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow classification, got: %v", err)
		}
		identityKey := externalIdentityKey(const4sso.ProtocolOIDC, testIssuer, f.client.identity.Subject)
		if _, ok := f.store.identities[identityKey]; ok {
			t.Fatalf("expected 0 link records written on blank Create rejection")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})

	t.Run("find_by_email_returning_reserved_uid_rejected_before_link", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		f.client.identity.Subject = "subject-findbyemail-reserved"
		f.client.identity.Email = "reserved@acme.test"

		createCalls := 0
		customUsers := &customUserDirectory{
			findByEmailFunc: func(ctx context.Context, email string) (string, bool, error) {
				return "reserved-sso-user", true, nil
			},
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				createCalls++
				return "should-not-be-called", nil
			},
		}
		f.service.options.Users = customUsers

		login, err := f.service.StartLogin(ctx, "reserved@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		_, err = f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		// Assert no Create for nonempty lookup
		if createCalls != 0 {
			t.Fatalf("expected 0 Create calls on nonempty FindByEmail lookup, got %d", createCalls)
		}
		// Assert no linking or later effects
		identityKey := externalIdentityKey(const4sso.ProtocolOIDC, testIssuer, f.client.identity.Subject)
		if _, ok := f.store.identities[identityKey]; ok {
			t.Fatalf("expected 0 external identity link records written")
		}
		if f.sneatUsers.ensured["reserved-sso-user"] != 0 {
			t.Fatalf("expected 0 Ensure calls, got %d", f.sneatUsers.ensured["reserved-sso-user"])
		}
		if f.memberships.members["reserved-sso-user/space_acme"] {
			t.Fatalf("expected 0 member records")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})

	t.Run("find_by_email_returning_whitespace_uid_rejected_before_link", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		f.client.identity.Subject = "subject-findbyemail-blank"
		f.client.identity.Email = "blank@acme.test"

		createCalls := 0
		customUsers := &customUserDirectory{
			findByEmailFunc: func(ctx context.Context, email string) (string, bool, error) {
				return "   ", true, nil
			},
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				createCalls++
				return "should-not-be-called", nil
			},
		}
		f.service.options.Users = customUsers

		login, err := f.service.StartLogin(ctx, "blank@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		_, err = f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		if createCalls != 0 {
			t.Fatalf("expected 0 Create calls on nonempty FindByEmail lookup, got %d", createCalls)
		}
		identityKey := externalIdentityKey(const4sso.ProtocolOIDC, testIssuer, f.client.identity.Subject)
		if _, ok := f.store.identities[identityKey]; ok {
			t.Fatalf("expected 0 external identity link records written")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})
}

func TestExchange_AccountGuard_NativeAndCustomStores(t *testing.T) {
	ensureSSOTestPolicy(t)
	ctx := context.Background()

	t.Run("opaque_memorystore_consumed_reserved_uid_rejected_at_service_boundary", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		code := "valid-code"
		now := f.now
		exchange := dbo4sso.Exchange{
			CodeHash:           hash(code),
			UserID:             "reserved-exchange-user",
			SpaceID:            "space_acme",
			Issuer:             testIssuer,
			Protocol:           const4sso.ProtocolOIDC,
			ConfigVersion:      1,
			BrowserBindingHash: hash("browser-binding"),
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Minute),
		}
		if err := f.store.PutExchange(ctx, exchange); err != nil {
			t.Fatalf("PutExchange failed: %v", err)
		}

		tokensMinted := 0
		customUsers := &customUserDirectory{
			customTokenFunc: func(ctx context.Context, userID, issuer string) (string, error) {
				tokensMinted++
				return "minted-token", nil
			},
		}
		f.service.options.Users = customUsers

		_, err := f.service.Exchange(ctx, code, "browser-binding")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain error, got: %v", err)
		}
		if tokensMinted != 0 {
			t.Fatalf("expected 0 custom tokens minted, got %d", tokensMinted)
		}
	})

	t.Run("custom_store_returning_reserved_uid_rejected_at_service_boundary", func(t *testing.T) {
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		// Custom store that returns a successful exchange containing a reserved UID without local checking
		code := "custom-store-code"
		now := f.now
		customExchange := dbo4sso.Exchange{
			CodeHash:           hash(code),
			UserID:             "reserved-exchange-user",
			SpaceID:            "space_acme",
			Issuer:             testIssuer,
			Protocol:           const4sso.ProtocolOIDC,
			ConfigVersion:      1,
			BrowserBindingHash: hash("browser-binding"),
			CreatedAt:          now,
			ExpiresAt:          now.Add(time.Minute),
		}

		fakeStoreWrapper := &mockSSOStoreWrapper{
			Store: f.store,
			consumeExchangeFunc: func(ctx context.Context, codeHash string) (dbo4sso.Exchange, error) {
				return customExchange, nil
			},
		}
		f.service.options.Store = fakeStoreWrapper

		tokensMinted := 0
		customUsers := &customUserDirectory{
			customTokenFunc: func(ctx context.Context, userID, issuer string) (string, error) {
				tokensMinted++
				return "minted-token", nil
			},
		}
		f.service.options.Users = customUsers

		_, err := f.service.Exchange(ctx, code, "browser-binding")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on custom store exchange, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		if tokensMinted != 0 {
			t.Fatalf("expected 0 custom tokens minted on custom store rejection, got %d", tokensMinted)
		}
	})
}

type mockSSOStoreWrapper struct {
	Store
	consumeExchangeFunc func(ctx context.Context, codeHash string) (dbo4sso.Exchange, error)
}

func (m *mockSSOStoreWrapper) ConsumeExchange(ctx context.Context, codeHash string) (dbo4sso.Exchange, error) {
	if m.consumeExchangeFunc != nil {
		return m.consumeExchangeFunc(ctx, codeHash)
	}
	return m.Store.ConsumeExchange(ctx, codeHash)
}

type customUserDirectory struct {
	findByEmailFunc func(ctx context.Context, email string) (string, bool, error)
	createFunc      func(ctx context.Context, email, name string) (string, error)
	customTokenFunc func(ctx context.Context, userID, issuer string) (string, error)
}

func (c *customUserDirectory) FindByEmail(ctx context.Context, email string) (string, bool, error) {
	if c.findByEmailFunc != nil {
		return c.findByEmailFunc(ctx, email)
	}
	return "", false, nil
}

func (c *customUserDirectory) Create(ctx context.Context, email, name string) (string, error) {
	if c.createFunc != nil {
		return c.createFunc(ctx, email, name)
	}
	return "created-default", nil
}

func (c *customUserDirectory) CustomToken(ctx context.Context, userID, issuer string) (string, error) {
	if c.customTokenFunc != nil {
		return c.customTokenFunc(ctx, userID, issuer)
	}
	return "token-default", nil
}

func TestCompleteSAMLCallback_AccountGuard(t *testing.T) {
	ensureSSOTestPolicy(t)
	ctx := context.Background()

	t.Run("real_SAML_CompleteCallback_boundary_with_reserved_linked_uid", func(t *testing.T) {
		f := newFixture(t)
		samlClient := &configurableSAMLClient{
			authURL: "https://idp.acme.test/saml",
			reqID:   "saml-req-1",
			ident: saml4sso.Identity{
				Issuer:  "https://idp.acme.test/saml-meta",
				Subject: "subject-alice-saml",
				Email:   "alice@acme.test",
				Name:    "Alice SAML",
			},
		}
		samlFactory := &configurableSAMLFactory{client: samlClient}
		f.service.options.SAML = samlFactory

		prep, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		})
		if err != nil {
			t.Fatalf("PrepareDomain failed: %v", err)
		}
		f.dns.records[prep.DomainVerification.RecordName] = []string{prep.DomainVerification.RecordValue}
		if _, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme"); err != nil {
			t.Fatalf("VerifyDomain failed: %v", err)
		}
		if _, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
			Issuer:             "https://idp.acme.test/saml-meta",
			SAMLIDPMetadataXML: "saml-meta",
		}); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}

		// Activate SAML
		actResp, err := f.service.StartActivation(ctx, "uid-owner", "space_acme")
		if err != nil {
			t.Fatalf("StartActivation failed: %v", err)
		}
		parsedActURL, err := url.Parse(actResp.AuthorizationURL)
		if err != nil {
			t.Fatalf("parse activation URL failed: %v", err)
		}
		relayState := parsedActURL.Query().Get("RelayState")
		reqAct, err := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {relayState}}.Encode()))
		if err != nil {
			t.Fatalf("new request failed: %v", err)
		}
		reqAct.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		actResult, err := f.service.CompleteSAMLCallback(ctx, reqAct)
		if err != nil || !actResult.Activated {
			t.Fatalf("CompleteSAMLCallback activation failed: result=%+v, err=%v", actResult, err)
		}

		// Pre-link SAML identity to reserved UID
		identityKey := externalIdentityKey(const4sso.ProtocolSAML, "https://idp.acme.test/saml-meta", samlClient.ident.Subject)
		initialSAML := dbo4sso.ExternalIdentity{
			Key: identityKey, Provider: const4sso.ProtocolSAML, Issuer: "https://idp.acme.test/saml-meta",
			Subject: samlClient.ident.Subject, UserID: "reserved-linked-user",
			SpaceIDs: []string{"space_acme"}, EmailAtLinkTime: "alice@acme.test",
			LinkedAt: f.now,
		}
		if err := f.store.LinkExternalIdentity(ctx, initialSAML); err != nil {
			t.Fatalf("setup link failed: %v", err)
		}

		cStore := &countedLinkStore{Store: f.service.options.Store}
		f.service.options.Store = cStore

		// Start SAML login
		loginResp, err := f.service.StartLogin(ctx, "alice@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}
		parsedLoginURL, err := url.Parse(loginResp.AuthorizationURL)
		if err != nil {
			t.Fatalf("parse login URL failed: %v", err)
		}
		loginRelayState := parsedLoginURL.Query().Get("RelayState")

		// Execute CompleteSAMLCallback with RelayState
		reqLogin, err := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {loginRelayState}}.Encode()))
		if err != nil {
			t.Fatalf("new login request failed: %v", err)
		}
		reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		_, err = f.service.CompleteSAMLCallback(ctx, reqLogin)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow domain classification, got: %v", err)
		}
		if cStore.linkCalls != 0 {
			t.Fatalf("expected 0 LinkExternalIdentity calls after fixture seeding, got %d", cStore.linkCalls)
		}

		// Assert zero subsequent link / Ensure / member / exchange effects
		if stored := f.store.identities[identityKey]; stored.LinkedAt != initialSAML.LinkedAt || len(stored.SpaceIDs) != 1 {
			t.Fatalf("expected stored SAML identity NOT to be relinked, got: %+v", stored)
		}
		if f.sneatUsers.ensured["reserved-linked-user"] != 0 {
			t.Fatalf("expected 0 Ensure calls, got %d", f.sneatUsers.ensured["reserved-linked-user"])
		}
		if f.memberships.members["reserved-linked-user/space_acme"] {
			t.Fatalf("expected user NOT to be ensured as member")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges stored, got %d", len(f.store.exchanges))
		}
	})

	t.Run("real_SAML_CompleteCallback_legitimate_notfound_rejects_reserved_create_result", func(t *testing.T) {
		f := newFixture(t)
		samlClient := &configurableSAMLClient{
			authURL: "https://idp.acme.test/saml",
			reqID:   "saml-req-2",
			ident: saml4sso.Identity{
				Issuer:  "https://idp.acme.test/saml-meta",
				Subject: "subject-bob-saml",
				Email:   "bob@acme.test",
				Name:    "Bob SAML",
			},
		}
		f.service.options.SAML = &configurableSAMLFactory{client: samlClient}

		prep, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		})
		if err != nil {
			t.Fatalf("PrepareDomain failed: %v", err)
		}
		f.dns.records[prep.DomainVerification.RecordName] = []string{prep.DomainVerification.RecordValue}
		if _, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme"); err != nil {
			t.Fatalf("VerifyDomain failed: %v", err)
		}
		if _, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
			Issuer:             "https://idp.acme.test/saml-meta",
			SAMLIDPMetadataXML: "saml-meta",
		}); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}

		actResp, err := f.service.StartActivation(ctx, "uid-owner", "space_acme")
		if err != nil {
			t.Fatalf("StartActivation failed: %v", err)
		}
		parsedActURL, _ := url.Parse(actResp.AuthorizationURL)
		reqAct, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {parsedActURL.Query().Get("RelayState")}}.Encode()))
		reqAct.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err = f.service.CompleteSAMLCallback(ctx, reqAct); err != nil {
			t.Fatalf("CompleteSAMLCallback activation failed: %v", err)
		}

		// Unlinked user: FindByEmail returns false, Users.Create returns reserved UID
		createCalls := 0
		f.service.options.Users = &customUserDirectory{
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				createCalls++
				return "reserved-created-user", nil
			},
		}

		loginResp, err := f.service.StartLogin(ctx, "bob@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}
		parsedLoginURL, _ := url.Parse(loginResp.AuthorizationURL)
		reqLogin, _ := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {parsedLoginURL.Query().Get("RelayState")}}.Encode()))
		reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		_, err = f.service.CompleteSAMLCallback(ctx, reqLogin)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow, got: %v", err)
		}
		if createCalls != 1 {
			t.Fatalf("expected 1 Create call, got %d", createCalls)
		}
		samlIdentityKey := externalIdentityKey(const4sso.ProtocolSAML, "https://idp.acme.test/saml-meta", samlClient.ident.Subject)
		if _, ok := f.store.identities[samlIdentityKey]; ok {
			t.Fatalf("expected 0 SAML link records written on reserved Create rejection")
		}
		if f.sneatUsers.ensured["reserved-created-user"] != 0 {
			t.Fatalf("expected 0 Ensure calls, got %d", f.sneatUsers.ensured["reserved-created-user"])
		}
		if f.memberships.members["reserved-created-user/space_acme"] {
			t.Fatalf("expected 0 member records")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})

	t.Run("real_SAML_CompleteCallback_malformed_blank_create_result_rejected", func(t *testing.T) {
		f := newFixture(t)
		samlClient := &configurableSAMLClient{
			authURL: "https://idp.acme.test/saml",
			reqID:   "saml-req-3",
			ident: saml4sso.Identity{
				Issuer:  "https://idp.acme.test/saml-meta",
				Subject: "subject-charlie-saml",
				Email:   "charlie@acme.test",
				Name:    "Charlie SAML",
			},
		}
		f.service.options.SAML = &configurableSAMLFactory{client: samlClient}

		prep, err := f.service.PrepareDomain(ctx, "uid-owner", dto4sso.DomainChallengeRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
		})
		if err != nil {
			t.Fatalf("PrepareDomain failed: %v", err)
		}
		f.dns.records[prep.DomainVerification.RecordName] = []string{prep.DomainVerification.RecordValue}
		if _, err = f.service.VerifyDomain(ctx, "uid-owner", "space_acme"); err != nil {
			t.Fatalf("VerifyDomain failed: %v", err)
		}
		if _, err = f.service.SaveConfig(ctx, "uid-owner", dto4sso.ConfigRequest{
			SpaceID: "space_acme", EmailDomain: "acme.test", Protocol: const4sso.ProtocolSAML,
			Issuer:             "https://idp.acme.test/saml-meta",
			SAMLIDPMetadataXML: "saml-meta",
		}); err != nil {
			t.Fatalf("SaveConfig failed: %v", err)
		}
		actResp, err := f.service.StartActivation(ctx, "uid-owner", "space_acme")
		if err != nil {
			t.Fatalf("StartActivation failed: %v", err)
		}
		parsedActURL, err := url.Parse(actResp.AuthorizationURL)
		if err != nil {
			t.Fatalf("parse activation URL failed: %v", err)
		}
		reqAct, err := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {parsedActURL.Query().Get("RelayState")}}.Encode()))
		if err != nil {
			t.Fatalf("new request failed: %v", err)
		}
		reqAct.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if _, err = f.service.CompleteSAMLCallback(ctx, reqAct); err != nil {
			t.Fatalf("CompleteSAMLCallback activation failed: %v", err)
		}

		f.service.options.Users = &customUserDirectory{
			createFunc: func(ctx context.Context, email, name string) (string, error) {
				return "   ", nil
			},
		}

		loginResp, err := f.service.StartLogin(ctx, "charlie@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}
		parsedLoginURL, err := url.Parse(loginResp.AuthorizationURL)
		if err != nil {
			t.Fatalf("parse login URL failed: %v", err)
		}
		reqLogin, err := http.NewRequest(http.MethodPost, "https://api.test/sso/saml", strings.NewReader(url.Values{"RelayState": {parsedLoginURL.Query().Get("RelayState")}}.Encode()))
		if err != nil {
			t.Fatalf("new request failed: %v", err)
		}
		reqLogin.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		_, err = f.service.CompleteSAMLCallback(ctx, reqLogin)
		if !errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			t.Fatalf("expected ErrInvalidExternalUID, got: %v", err)
		}
		if !errors.Is(err, ErrInvalidFlow) {
			t.Fatalf("expected ErrInvalidFlow, got: %v", err)
		}
		samlIdentityKey := externalIdentityKey(const4sso.ProtocolSAML, "https://idp.acme.test/saml-meta", samlClient.ident.Subject)
		if _, ok := f.store.identities[samlIdentityKey]; ok {
			t.Fatalf("expected 0 SAML link records written on blank Create rejection")
		}
		if len(f.store.exchanges) != 0 {
			t.Fatalf("expected 0 exchanges, got %d", len(f.store.exchanges))
		}
	})
}

func TestCompleteCallback_UnconfiguredProcess(t *testing.T) {
	if os.Getenv("TEST_UNCONFIGURED_SSO_PROCESS") == "1" {
		if p := accountguard.CurrentPolicy(); p != nil {
			t.Fatalf("expected CurrentPolicy() == nil in unconfigured process, got %v", p)
		}
		ctx := context.Background()
		f := newFixture(t)
		f.save(t, "uid-owner", "space_acme", "acme.test")
		f.activate(t, "uid-owner", "space_acme")

		login, err := f.service.StartLogin(ctx, "alice@acme.test")
		if err != nil {
			t.Fatalf("StartLogin failed: %v", err)
		}

		result, err := f.service.CompleteCallback(ctx, stateFrom(t, login.AuthorizationURL), "oidc-code")
		if err != nil {
			t.Fatalf("expected success on unconfigured policy, got: %v", err)
		}
		if result.SpaceID != "space_acme" {
			t.Fatalf("expected space_acme, got %q", result.SpaceID)
		}
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCompleteCallback_UnconfiguredProcess$")
	cmd.Env = append(os.Environ(), "TEST_UNCONFIGURED_SSO_PROCESS=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("subprocess failed: %v\nOutput: %s", err, string(out))
	}
}
