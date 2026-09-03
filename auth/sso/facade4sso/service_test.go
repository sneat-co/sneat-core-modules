// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
)

const testIssuer = "https://idp.acme.test"

type fakeClient struct {
	identity oidc4sso.Identity
	err      error
}

func (c *fakeClient) AuthorizationURL(state, nonce, pkce string) string {
	return "https://idp.acme.test/authorize?state=" + url.QueryEscape(state) + "&nonce=" + url.QueryEscape(nonce) + "&challenge=" + url.QueryEscape(pkce)
}

func (c *fakeClient) ExchangeAndVerify(context.Context, string, string, string) (oidc4sso.Identity, error) {
	return c.identity, c.err
}

type fakeFactory struct{ client *fakeClient }

func (f fakeFactory) New(context.Context, oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	return f.client, nil
}

type fakeAccess struct{ admins map[string]string }

func (a fakeAccess) RequireAdmin(_ context.Context, userID, spaceID string) error {
	if a.admins[spaceID] != userID {
		return errors.New("not an admin")
	}
	return nil
}

type fakeUsers struct {
	byEmail map[string]string
	created int
}

func (u *fakeUsers) FindByEmail(_ context.Context, email string) (string, bool, error) {
	uid, found := u.byEmail[email]
	return uid, found, nil
}

func (u *fakeUsers) Create(_ context.Context, email, _ string) (string, error) {
	u.created++
	uid := fmt.Sprintf("created-%d", u.created)
	u.byEmail[email] = uid
	return uid, nil
}

func (u *fakeUsers) CustomToken(_ context.Context, userID, _ string) (string, error) {
	return "custom-token-for-" + userID, nil
}

type fakeSneatUsers struct{ ensured map[string]int }

func (u *fakeSneatUsers) Ensure(_ context.Context, userID string, _ oidc4sso.Identity) error {
	u.ensured[userID]++
	return nil
}

type fakeMemberships struct {
	members map[string]bool
	created int
}

func (m *fakeMemberships) EnsureMember(_ context.Context, userID, spaceID string, _ oidc4sso.Identity) error {
	key := userID + "/" + spaceID
	if !m.members[key] {
		m.members[key] = true
		m.created++
	}
	return nil
}

type fixture struct {
	service     *Service
	store       *MemoryStore
	client      *fakeClient
	users       *fakeUsers
	sneatUsers  *fakeSneatUsers
	memberships *fakeMemberships
	now         time.Time
	next        int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	cipher, err := secret4sso.NewAESGCM(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		store: NewMemoryStore(),
		client: &fakeClient{identity: oidc4sso.Identity{
			Issuer: testIssuer, Subject: "subject-alice", Email: "alice@acme.test", EmailVerified: true, EmailVerifiedPresent: true,
		}},
		users:       &fakeUsers{byEmail: map[string]string{"alice@acme.test": "uid-alice"}},
		sneatUsers:  &fakeSneatUsers{ensured: map[string]int{}},
		memberships: &fakeMemberships{members: map[string]bool{}},
		now:         time.Date(2026, time.September, 3, 12, 0, 0, 0, time.UTC),
	}
	service, err := NewService(Options{
		Store: f.store, Cipher: cipher, OIDC: fakeFactory{client: f.client},
		Trust:  oidc4sso.TrustedPairs{testIssuer: {"acme.test"}},
		Access: fakeAccess{admins: map[string]string{"space_acme": "uid-owner", "space_other": "uid-other"}},
		Users:  f.users, SneatUsers: f.sneatUsers, Memberships: f.memberships,
		CallbackURL: "https://api.datatug.test/v0/sso/callback", ApplicationBaseURL: "https://datatug.test",
		AllowedApplicationBaseURLs: []string{"https://*.datatug.test"}, AllowedLoginHostSuffixes: []string{"datatug.test", "sneat.work"},
		Now: func() time.Time { return f.now }, Random: func() (string, error) { f.next++; return fmt.Sprintf("random-%d", f.next), nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.service = service
	return f
}

func (f *fixture) save(t *testing.T, actor, spaceID, domain string) {
	t.Helper()
	_, err := f.service.SaveConfig(context.Background(), actor, dto4sso.ConfigRequest{
		SpaceID: spaceID, EmailDomain: domain, Issuer: testIssuer, ClientID: "client-id", ClientSecret: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func stateFrom(t *testing.T, authorizationURL string) string {
	t.Helper()
	parsed, err := url.Parse(authorizationURL)
	if err != nil || parsed.Query().Get("state") == "" {
		t.Fatalf("invalid authorization URL: %s", authorizationURL)
	}
	return parsed.Query().Get("state")
}

func (f *fixture) activate(t *testing.T, actor, spaceID string) {
	t.Helper()
	started, err := f.service.StartActivation(context.Background(), actor, spaceID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, started.AuthorizationURL), "oidc-code")
	if err != nil || !result.Activated {
		t.Fatalf("activation failed: %+v, %v", result, err)
	}
}

func TestKnownUnknownAndInactiveDomain(t *testing.T) {
	f := newFixture(t)
	unknown, err := f.service.Discover(context.Background(), "alice@acme.test")
	if err != nil || unknown.Configured {
		t.Fatalf("unexpected unknown-domain result: %+v, %v", unknown, err)
	}
	f.save(t, "uid-owner", "space_acme", "acme.test")
	inactive, err := f.service.Discover(context.Background(), "alice@acme.test")
	if err != nil || inactive.Configured {
		t.Fatalf("configured but inactive domain was routed: %+v, %v", inactive, err)
	}
	f.activate(t, "uid-owner", "space_acme")
	known, err := f.service.Discover(context.Background(), "alice@acme.test")
	if err != nil || !known.Configured || known.Domain != "acme.test" {
		t.Fatalf("active domain was not discovered: %+v, %v", known, err)
	}
}

func TestUnknownTenantHostCanBeProbedWithoutEmail(t *testing.T) {
	f := newFixture(t)
	result, err := f.service.DiscoverForHost(context.Background(), "", "datatug.test")
	if err != nil {
		t.Fatal(err)
	}
	if result.Configured || result.FixedDomain || result.Domain != "" {
		t.Fatalf("unexpected tenant-host probe result: %+v", result)
	}
}

func TestUnauthorizedUserCannotConfigure(t *testing.T) {
	f := newFixture(t)
	_, err := f.service.SaveConfig(context.Background(), "uid-member", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", Issuer: testIssuer, ClientID: "client", ClientSecret: "secret",
	})
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected forbidden, got %v", err)
	}
}

func TestBadExpiredAndIssuerMismatchedFlow(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	if _, err := f.service.CompleteCallback(context.Background(), "missing", "code"); !errors.Is(err, ErrInvalidFlow) {
		t.Fatalf("bad state was accepted: %v", err)
	}
	started, err := f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
	if err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(flowLifetime + time.Second)
	if _, err = f.service.CompleteCallback(context.Background(), stateFrom(t, started.AuthorizationURL), "code"); !errors.Is(err, ErrInvalidFlow) {
		t.Fatalf("expired flow was accepted: %v", err)
	}
	f.now = f.now.Add(-flowLifetime)
	started, err = f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
	if err != nil {
		t.Fatal(err)
	}
	f.client.identity.Issuer = "https://evil.test"
	if _, err = f.service.CompleteCallback(context.Background(), stateFrom(t, started.AuthorizationURL), "code"); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Fatalf("wrong issuer was accepted: %v", err)
	}
}

func TestExistingUserLinkingStableIdentityAndIdempotentMembership(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")

	login, err := f.service.StartLogin(context.Background(), "alice@acme.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, login.AuthorizationURL), "code")
	if err != nil || result.UserID != "uid-alice" || f.users.created != 0 {
		t.Fatalf("existing account was not reused: %+v created=%d err=%v", result, f.users.created, err)
	}
	code := callbackCode(t, result.RedirectURL)
	exchanged, err := f.service.Exchange(context.Background(), code, login.BrowserBinding)
	if err != nil || exchanged.FirebaseCustomToken != "custom-token-for-uid-alice" {
		t.Fatalf("custom-token exchange failed: %+v, %v", exchanged, err)
	}
	if _, err = f.service.Exchange(context.Background(), code, login.BrowserBinding); !errors.Is(err, ErrInvalidFlow) {
		t.Fatalf("one-time exchange was reusable: %v", err)
	}

	// Email changed after initial link. Stable issuer+subject must still win.
	f.client.identity.Email = "alice.renamed@acme.test"
	login, err = f.service.StartLogin(context.Background(), "alice.renamed@acme.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err = f.service.CompleteCallback(context.Background(), stateFrom(t, login.AuthorizationURL), "code")
	if err != nil || result.UserID != "uid-alice" || f.users.created != 0 {
		t.Fatalf("stable identity was not reused: %+v created=%d err=%v", result, f.users.created, err)
	}
	if f.memberships.created != 1 {
		t.Fatalf("duplicate membership created: %d", f.memberships.created)
	}
}

func TestExchangeIsBoundToInitiatingBrowser(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")
	login, err := f.service.StartLogin(context.Background(), "alice@acme.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, login.AuthorizationURL), "code")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.Exchange(context.Background(), callbackCode(t, result.RedirectURL), "another-browser"); !errors.Is(err, ErrInvalidFlow) {
		t.Fatalf("another browser exchanged the sign-in code: %v", err)
	}
}

func TestActivationRejectsUntrustedGenericIssuerBeforeDiscovery(t *testing.T) {
	f := newFixture(t)
	f.service.options.Trust = oidc4sso.TrustedPairs{}
	f.save(t, "uid-owner", "space_acme", "acme.test")
	if _, err := f.service.StartActivation(context.Background(), "uid-owner", "space_acme"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("untrusted generic issuer reached activation: %v", err)
	}
}

func TestEntraLoginTrustsTenantDomainEvidenceWithoutGenericEmailVerifiedClaim(t *testing.T) {
	config := dbo4sso.Config{ProviderKind: "entra", TenantID: "tenant-id", TrustEvidence: "microsoft_graph_verified_domain"}
	if err := validateActiveIdentity(config, oidc4sso.Identity{TenantID: "tenant-id"}); err != nil {
		t.Fatalf("valid Entra tenant identity was rejected: %v", err)
	}
	if err := validateActiveIdentity(config, oidc4sso.Identity{TenantID: "another-tenant"}); err == nil {
		t.Fatal("identity from another Entra tenant was accepted")
	}
}

func TestFirstTimeUserCreation(t *testing.T) {
	f := newFixture(t)
	delete(f.users.byEmail, "alice@acme.test")
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")
	login, err := f.service.StartLogin(context.Background(), "alice@acme.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, login.AuthorizationURL), "code")
	if err != nil || result.UserID != "created-1" || f.users.created != 1 {
		t.Fatalf("first-time user was not created: %+v, %v", result, err)
	}
}

func TestDuplicateDomainActivationIsRejected(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")
	f.save(t, "uid-other", "space_other", "acme.test")
	started, err := f.service.StartActivation(context.Background(), "uid-other", "space_other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.CompleteCallback(context.Background(), stateFrom(t, started.AuthorizationURL), "code"); !errors.Is(err, ErrDomainClaimed) {
		t.Fatalf("duplicate domain activation returned %v", err)
	}
	route, err := f.store.GetDomainRoute(context.Background(), "acme.test")
	if err != nil || route.SpaceID != "space_acme" {
		t.Fatalf("original domain claim changed: %+v, %v", route, err)
	}
}

func TestInactiveStaleIndexIsNotRouted(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.store.domains["acme.test"] = dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "space_acme", Status: const4sso.StatusActive,
		Issuer: testIssuer, ConfigVersion: 99, ActivatedAt: f.now,
	}
	result, err := f.service.Discover(context.Background(), "alice@acme.test")
	if err != nil || result.Configured {
		t.Fatalf("stale index was trusted: %+v, %v", result, err)
	}
}

func TestCompanyLoginHostFixesEmailDomainAndReturnOrigin(t *testing.T) {
	f := newFixture(t)
	_, err := f.service.SaveConfig(context.Background(), "uid-owner", dto4sso.ConfigRequest{
		SpaceID: "space_acme", EmailDomain: "acme.test", LoginHost: "acme.datatug.test",
		Issuer: testIssuer, ClientID: "client-id", ClientSecret: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.activate(t, "uid-owner", "space_acme")
	hostContext, err := f.service.DiscoverForHost(context.Background(), "", "acme.datatug.test")
	if err != nil || !hostContext.Configured || !hostContext.FixedDomain || hostContext.Domain != "acme.test" {
		t.Fatalf("company host did not resolve fixed domain: %+v, %v", hostContext, err)
	}
	if _, err = f.service.DiscoverForHost(context.Background(), "mallory@other.test", "acme.datatug.test"); err == nil {
		t.Fatal("company host accepted an email outside its fixed domain")
	}
	started, err := f.service.StartLoginForApplication(context.Background(), "alice@acme.test", "acme.datatug.test", "https://acme.datatug.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.service.CompleteCallback(context.Background(), stateFrom(t, started.AuthorizationURL), "code")
	if err != nil || !strings.HasPrefix(result.RedirectURL, "https://acme.datatug.test/sso/callback?") {
		t.Fatalf("company return origin was not preserved safely: %+v, %v", result, err)
	}
	if _, err = f.service.StartLoginForApplication(context.Background(), "alice@acme.test", "", "https://attacker.test"); err == nil {
		t.Fatal("unapproved application origin was accepted")
	}
}

func callbackCode(t *testing.T, callbackURL string) string {
	t.Helper()
	parsed, err := url.Parse(callbackURL)
	if err != nil || parsed.Query().Get("code") == "" {
		t.Fatalf("invalid callback URL: %s", callbackURL)
	}
	return parsed.Query().Get("code")
}
