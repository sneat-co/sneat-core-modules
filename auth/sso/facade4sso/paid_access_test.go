// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/serviceaccess"
)

type paidAuthority struct {
	evidence serviceaccess.Evidence
	err      error
	scopes   []serviceaccess.Scope
}

func (a *paidAuthority) ReadServiceAccess(_ context.Context, scope serviceaccess.Scope) (serviceaccess.Evidence, error) {
	a.scopes = append(a.scopes, scope)
	return a.evidence, a.err
}

type paidSAMLFactory struct{ afterVerify func() }

func (paidSAMLFactory) ValidateMetadata(string) (string, error) { return testIssuer, nil }
func (f paidSAMLFactory) New(saml4sso.ProviderConfig) (saml4sso.Client, error) {
	return paidSAMLClient(f), nil
}
func (paidSAMLFactory) Metadata() ([]byte, error) { return []byte("<metadata/>"), nil }

type paidSAMLClient struct{ afterVerify func() }

func (paidSAMLClient) AuthorizationURL(state string) (string, string, error) {
	return testIssuer + "/authorize?state=" + url.QueryEscape(state), "request-1", nil
}
func (c paidSAMLClient) VerifyResponse(*http.Request, string) (saml4sso.Identity, error) {
	if c.afterVerify != nil {
		c.afterVerify()
	}
	return saml4sso.Identity{Issuer: testIssuer, Subject: "subject-alice", Email: "alice@acme.test"}, nil
}

type paidOIDCFactory struct {
	client      *fakeClient
	afterVerify func()
}

func (f paidOIDCFactory) New(context.Context, oidc4sso.ProviderConfig) (oidc4sso.Client, error) {
	return paidOIDCClient{fakeClient: f.client, afterVerify: f.afterVerify}, nil
}

type paidOIDCClient struct {
	*fakeClient
	afterVerify func()
}

func (c paidOIDCClient) ExchangeAndVerify(ctx context.Context, code, verifier, nonce string) (oidc4sso.Identity, error) {
	identity, err := c.fakeClient.ExchangeAndVerify(ctx, code, verifier, nonce)
	if c.afterVerify != nil {
		c.afterVerify()
	}
	return identity, err
}

type paidUsers struct {
	*fakeUsers
	tokens     int
	afterToken func()
}

func (u *paidUsers) CustomToken(ctx context.Context, userID, issuer string) (string, error) {
	u.tokens++
	if u.afterToken != nil {
		u.afterToken()
	}
	return u.fakeUsers.CustomToken(ctx, userID, issuer)
}

type paidMemberships struct {
	*fakeMemberships
	afterEnsure func()
}

func (m paidMemberships) EnsureMember(ctx context.Context, userID, spaceID string, identity Identity) error {
	if err := m.fakeMemberships.EnsureMember(ctx, userID, spaceID, identity); err != nil {
		return err
	}
	m.afterEnsure()
	return nil
}

type paidCompletionStore struct {
	Store
	afterActivate func()
	afterExchange func()
	afterAudit    func()
}

func (s paidCompletionStore) Activate(ctx context.Context, config dbo4sso.Config, route dbo4sso.DomainRoute, host *dbo4sso.HostRoute) error {
	if err := s.Store.Activate(ctx, config, route, host); err != nil {
		return err
	}
	if s.afterActivate != nil {
		s.afterActivate()
	}
	return nil
}

func (s paidCompletionStore) PutExchange(ctx context.Context, exchange dbo4sso.Exchange) error {
	if err := s.Store.PutExchange(ctx, exchange); err != nil {
		return err
	}
	if s.afterExchange != nil {
		s.afterExchange()
	}
	return nil
}

func (s paidCompletionStore) AppendAudit(ctx context.Context, event dbo4sso.AuditEvent) error {
	if err := s.Store.AppendAudit(ctx, event); err != nil {
		return err
	}
	if s.afterAudit != nil {
		s.afterAudit()
	}
	return nil
}

func newPaidFixture(t *testing.T, protocol string) (*fixture, *paidAuthority, *paidUsers) {
	t.Helper()
	f := newFixture(t)
	f.service.options.SAML = paidSAMLFactory{}
	request := dto4sso.ConfigRequest{
		SpaceID: "space_acme", Protocol: protocol, EmailDomain: "acme.test",
		Issuer: testIssuer, ClientID: "client", ClientSecret: "secret", SAMLIDPMetadataXML: "<metadata/>",
	}
	prepared, err := f.service.PrepareDomain(context.Background(), "uid-owner", dto4sso.DomainChallengeRequest{
		SpaceID: request.SpaceID, EmailDomain: request.EmailDomain, Protocol: protocol,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.dns.records[prepared.DomainVerification.RecordName] = []string{prepared.DomainVerification.RecordValue}
	if _, err = f.service.VerifyDomain(context.Background(), "uid-owner", request.SpaceID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.SaveConfig(context.Background(), "uid-owner", request); err != nil {
		t.Fatal(err)
	}
	authority := &paidAuthority{evidence: serviceaccess.Evidence{
		Scope:    serviceaccess.Scope{SpaceID: "space_acme", Mode: serviceaccess.ModeLive, ServiceID: "sso"},
		Revision: 1, Status: serviceaccess.StatusPaid, PaidFrom: f.now.Add(-time.Hour), PaidThrough: f.now.Add(time.Hour),
	}}
	options := f.service.options
	options.PaidAccess = PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: authority, Mode: serviceaccess.ModeLive}
	f.service, err = NewService(options)
	if err != nil {
		t.Fatal(err)
	}
	users := &paidUsers{fakeUsers: f.users}
	f.service.options.Users = users
	return f, authority, users
}

func paidCallback(t *testing.T, f *fixture, protocol string, start dto4sso.StartResponse) (CallbackResult, error) {
	t.Helper()
	state := stateFrom(t, start.AuthorizationURL)
	if protocol == const4sso.ProtocolOIDC {
		return f.service.CompleteCallback(context.Background(), state, "verified-code")
	}
	request := httptest.NewRequest(http.MethodPost, "/v0/sso/saml/acs", strings.NewReader(url.Values{"RelayState": {state}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return f.service.CompleteSAMLCallback(context.Background(), request)
}

func paidActivate(t *testing.T, f *fixture, protocol string) {
	t.Helper()
	start, err := f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
	if err != nil {
		t.Fatal(err)
	}
	if result, err := paidCallback(t, f, protocol, start); err != nil || !result.Activated {
		t.Fatalf("activation: %+v, %v", result, err)
	}
}

func paidExchange(t *testing.T, f *fixture, protocol string) (code, binding string) {
	t.Helper()
	start, err := f.service.StartLogin(context.Background(), "alice@acme.test")
	if err != nil {
		t.Fatal(err)
	}
	result, err := paidCallback(t, f, protocol, start)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(result.RedirectURL)
	if err != nil {
		t.Fatal(err)
	}
	return parsed.Query().Get("code"), start.BrowserBinding
}

func TestPaidAccessConfigurationModes(t *testing.T) {
	f := newFixture(t)
	var typedNilAuthority *paidAuthority
	tests := []struct {
		name string
		paid PaidAccessOptions
		ok   bool
	}{
		{"legacy zero value", PaidAccessOptions{}, true},
		{"required nil authority", PaidAccessOptions{Enforcement: PaidAccessRequired, Mode: serviceaccess.ModeLive}, false},
		{"required typed nil authority", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: typedNilAuthority, Mode: serviceaccess.ModeLive}, false},
		{"required missing mode", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: &paidAuthority{}}, false},
		{"required unknown mode", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: &paidAuthority{}, Mode: "foreign"}, false},
		{"required live", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: &paidAuthority{}, Mode: serviceaccess.ModeLive}, true},
		{"required test", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: &paidAuthority{}, Mode: serviceaccess.ModeTest}, true},
		{"unarmed with authority", PaidAccessOptions{Authority: &paidAuthority{}}, false},
		{"unknown enforcement", PaidAccessOptions{Enforcement: 255}, false},
		{"required struct-valued authority", PaidAccessOptions{Enforcement: PaidAccessRequired, Authority: valueAuthority{}, Mode: serviceaccess.ModeLive}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := f.service.options
			options.PaidAccess = test.paid
			service, err := NewService(options)
			if (err == nil) != test.ok || (service != nil) != test.ok {
				t.Fatalf("service=%v error=%v, success wanted %v", service, err, test.ok)
			}
		})
	}
}

func TestPaidAccessDeniedAtEveryAuthenticationBoundary(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		for _, boundary := range []string{"activation start", "login start", "activation callback", "login callback", "exchange"} {
			for _, denial := range []string{"unpaid", "paid end equality", "future interval", "authority outage", "wrong space", "wrong mode", "wrong service", "missing mapping", "invalid interval"} {
				t.Run(protocol+"/"+boundary+"/"+denial, func(t *testing.T) {
					f, authority, users := newPaidFixture(t, protocol)
					authority.evidence.PaidThrough = f.now.Add(5 * time.Second)
					if boundary == "login start" || boundary == "login callback" || boundary == "exchange" {
						paidActivate(t, f, protocol)
					}
					var start dto4sso.StartResponse
					var code, binding string
					var err error
					switch boundary {
					case "activation callback":
						start, err = f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
					case "login callback":
						start, err = f.service.StartLogin(context.Background(), "alice@acme.test")
					case "exchange":
						code, binding = paidExchange(t, f, protocol)
					}
					if err != nil {
						t.Fatal(err)
					}
					want := ErrAccessUnavailable
					switch denial {
					case "unpaid":
						authority.evidence.Status, want = serviceaccess.StatusUnpaid, ErrPaymentRequired
					case "paid end equality":
						f.now, want = authority.evidence.PaidThrough, ErrPaymentRequired
					case "future interval":
						authority.evidence.PaidFrom, want = f.now.Add(time.Second), ErrPaymentRequired
					case "authority outage":
						authority.err = errors.New("private provider/storage diagnostic")
					case "wrong space":
						authority.evidence.Scope.SpaceID = "space_other"
					case "wrong mode":
						authority.evidence.Scope.Mode = serviceaccess.ModeTest
					case "wrong service":
						authority.evidence.Scope.ServiceID = "datatug"
					case "missing mapping":
						authority.evidence = serviceaccess.Evidence{}
					case "invalid interval":
						authority.evidence.PaidThrough = authority.evidence.PaidFrom
					}
					beforeIdentities, beforeExchanges, beforeFlows := len(f.store.identities), len(f.store.exchanges), len(f.store.flows)
					beforeMembers, beforeUsers, beforeSneatUsers := f.memberships.created, f.users.created, len(f.sneatUsers.ensured)
					switch boundary {
					case "activation start":
						_, err = f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
					case "login start":
						_, err = f.service.StartLogin(context.Background(), "alice@acme.test")
					case "activation callback", "login callback":
						_, err = paidCallback(t, f, protocol, start)
					case "exchange":
						_, err = f.service.Exchange(context.Background(), code, binding)
					}
					if !errors.Is(err, want) {
						t.Fatalf("error=%v, want %v", err, want)
					}
					if users.tokens != 0 || f.users.created != beforeUsers || f.memberships.created != beforeMembers || len(f.sneatUsers.ensured) != beforeSneatUsers || len(f.store.identities) != beforeIdentities || len(f.store.exchanges) > beforeExchanges || len(f.store.flows) > beforeFlows {
						t.Fatal("denied authentication created a user, membership, identity, flow, exchange or token")
					}
					if boundary == "activation callback" {
						config, _ := f.store.GetConfig(context.Background(), "space_acme")
						if config.Status == const4sso.StatusActive || len(f.store.domains) != 0 {
							t.Fatal("unpaid callback activated SSO")
						}
					}
					for _, scope := range authority.scopes {
						if scope != (serviceaccess.Scope{SpaceID: "space_acme", Mode: serviceaccess.ModeLive, ServiceID: "sso"}) {
							t.Fatalf("request changed host scope: %+v", scope)
						}
					}
				})
			}
		}
	}
}

func TestPaidAccessCancellationAllowsPaidIntervalAndRechecksAfterProvider(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		t.Run(protocol+"/scheduled cancellation", func(t *testing.T) {
			f, authority, users := newPaidFixture(t, protocol)
			authority.evidence.ScheduledEnd = authority.evidence.PaidThrough
			f.now = authority.evidence.PaidThrough.Add(-time.Nanosecond)
			paidActivate(t, f, protocol)
			code, binding := paidExchange(t, f, protocol)
			if _, err := f.service.Exchange(context.Background(), code, binding); err != nil || users.tokens != 1 {
				t.Fatalf("paid canceled service could not sign in: %v", err)
			}
		})
		for _, kind := range []string{"activation", "login"} {
			t.Run(protocol+"/expires during "+kind+" provider verification", func(t *testing.T) {
				f, authority, users := newPaidFixture(t, protocol)
				if kind == "login" {
					paidActivate(t, f, protocol)
				}
				var start dto4sso.StartResponse
				var err error
				if kind == "activation" {
					start, err = f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
				} else {
					start, err = f.service.StartLogin(context.Background(), "alice@acme.test")
				}
				if err != nil {
					t.Fatal(err)
				}
				expire := func() { f.now = authority.evidence.PaidThrough }
				f.service.options.SAML = paidSAMLFactory{afterVerify: expire}
				f.service.options.OIDC = paidOIDCFactory{client: f.client, afterVerify: expire}
				if _, err = paidCallback(t, f, protocol, start); !errors.Is(err, ErrPaymentRequired) {
					t.Fatalf("error=%v", err)
				}
				if users.tokens != 0 || len(f.store.identities) != 0 || len(f.store.exchanges) != 0 || len(f.sneatUsers.ensured) != 0 || f.users.created != 0 || f.memberships.created != 0 {
					t.Fatal("provider verification bypassed paid end")
				}
			})
		}
	}
}

func TestExchangeRechecksConfigurationAndLegacyVersion(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		for _, change := range []string{"disable", "delete", "edit", "legacy required", "legacy unarmed"} {
			t.Run(protocol+"/"+change, func(t *testing.T) {
				f, _, users := newPaidFixture(t, protocol)
				paidActivate(t, f, protocol)
				code, binding := paidExchange(t, f, protocol)
				switch change {
				case "disable":
					if _, err := f.service.Disable(context.Background(), "uid-owner", "space_acme"); err != nil {
						t.Fatal(err)
					}
				case "delete":
					if err := f.service.Delete(context.Background(), "uid-owner", "space_acme"); err != nil {
						t.Fatal(err)
					}
				case "edit":
					config, _ := f.store.GetConfig(context.Background(), "space_acme")
					config.Version++
					if err := f.store.SaveConfig(context.Background(), config); err != nil {
						t.Fatal(err)
					}
				default:
					exchange := f.store.exchanges[hash(code)]
					exchange.ConfigVersion = 0
					f.store.exchanges[hash(code)] = exchange
					if change == "legacy unarmed" {
						f.service.options.PaidAccess = PaidAccessOptions{}
					}
				}
				_, err := f.service.Exchange(context.Background(), code, binding)
				if change == "legacy unarmed" {
					if err != nil || users.tokens != 1 {
						t.Fatalf("legacy exchange broke during unarmed rollout: %v", err)
					}
				} else if !errors.Is(err, ErrInvalidFlow) || users.tokens != 0 {
					t.Fatalf("invalidated exchange minted token: %v", err)
				}
			})
		}
	}
}

func TestUnpaidAccessDoesNotGateAdministrativeConfiguration(t *testing.T) {
	f, authority, _ := newPaidFixture(t, const4sso.ProtocolOIDC)
	paidActivate(t, f, const4sso.ProtocolOIDC)
	authority.err = errors.New("authority unavailable")
	authority.scopes = nil
	if _, err := f.service.GetConfig(context.Background(), "uid-owner", "space_acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Disable(context.Background(), "uid-owner", "space_acme"); err != nil {
		t.Fatal(err)
	}
	f.save(t, "uid-owner", "space_acme", "acme.test")
	if _, err := f.service.PrepareDomain(context.Background(), "uid-owner", dto4sso.DomainChallengeRequest{SpaceID: "space_acme", EmailDomain: "acme.test"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.VerifyDomain(context.Background(), "uid-owner", "space_acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.GetConfig(context.Background(), "uid-other", "space_acme"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("billing bypass granted admin: %v", err)
	}
	if err := f.service.Delete(context.Background(), "uid-owner", "space_acme"); err != nil {
		t.Fatal(err)
	}
	if len(authority.scopes) != 0 {
		t.Fatal("admin configuration depended on billing")
	}
	// This is only a facade independence test. Independent regular Firebase login
	// and same-UID owner/admin recovery remain a host/browser rollout proof.
}

func TestPaidAccessUnarmedPreservesExistingConfigurationAndOIDCIssuer(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")
	f.client.identity.Issuer += "/"
	code, binding := paidExchange(t, f, const4sso.ProtocolOIDC)
	if _, err := f.service.Exchange(context.Background(), code, binding); err != nil {
		t.Fatalf("unarmed legacy sign-in changed: %v", err)
	}
}

func TestPaidAccessRenewalAndHostTestMode(t *testing.T) {
	f, authority, users := newPaidFixture(t, const4sso.ProtocolOIDC)
	paidActivate(t, f, const4sso.ProtocolOIDC)
	f.now = authority.evidence.PaidThrough
	if _, err := f.service.StartLogin(context.Background(), "alice@acme.test"); !errors.Is(err, ErrPaymentRequired) {
		t.Fatalf("expired service started login: %v", err)
	}
	authority.evidence.Revision++
	authority.evidence.PaidFrom = f.now
	authority.evidence.PaidThrough = f.now.Add(time.Hour)
	authority.evidence.Scope.Mode = serviceaccess.ModeTest
	f.service.options.PaidAccess.Mode = serviceaccess.ModeTest
	code, binding := paidExchange(t, f, const4sso.ProtocolOIDC)
	if _, err := f.service.Exchange(context.Background(), code, binding); err != nil || users.tokens != 1 {
		t.Fatalf("renewed same Space failed at inclusive paid start: %v", err)
	}
	if authority.scopes[len(authority.scopes)-1].Mode != serviceaccess.ModeTest {
		t.Fatal("host-selected test authority used live service")
	}
}

func TestExchangeDiscardsTokenWhenAccessChangesDuringMint(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		for _, change := range []string{"paid end equality", "disabled", "unpaid revision", "authority outage"} {
			t.Run(protocol+"/"+change, func(t *testing.T) {
				f, authority, users := newPaidFixture(t, protocol)
				paidActivate(t, f, protocol)
				code, binding := paidExchange(t, f, protocol)
				want := ErrPaymentRequired
				users.afterToken = func() {
					switch change {
					case "paid end equality":
						f.now = authority.evidence.PaidThrough
					case "disabled":
						want = ErrInvalidFlow
						if _, err := f.service.Disable(context.Background(), "uid-owner", "space_acme"); err != nil {
							t.Fatal(err)
						}
					case "unpaid revision":
						authority.evidence.Revision++
						authority.evidence.Status = serviceaccess.StatusUnpaid
					case "authority outage":
						want = ErrAccessUnavailable
						authority.err = errors.New("authority unavailable")
					}
				}
				result, err := f.service.Exchange(context.Background(), code, binding)
				if !errors.Is(err, want) || result.FirebaseCustomToken != "" || users.tokens != 1 {
					t.Fatalf("minted token was exposed after access changed: result=%+v err=%v minted=%d", result, err, users.tokens)
				}
			})
		}
	}
}

func TestLoginDiscardsCodeWhenPaidEndOccursDuringProvisioning(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		t.Run(protocol, func(t *testing.T) {
			f, authority, users := newPaidFixture(t, protocol)
			paidActivate(t, f, protocol)
			start, err := f.service.StartLogin(context.Background(), "alice@acme.test")
			if err != nil {
				t.Fatal(err)
			}
			f.service.options.Memberships = paidMemberships{fakeMemberships: f.memberships, afterEnsure: func() { f.now = authority.evidence.PaidThrough }}
			result, err := paidCallback(t, f, protocol, start)
			if !errors.Is(err, ErrPaymentRequired) || result.RedirectURL != "" || len(f.store.exchanges) != 0 || users.tokens != 0 {
				t.Fatalf("callback issued code after provisioning crossed paid end: result=%+v err=%v", result, err)
			}
			if f.memberships.created != 1 || len(f.store.identities) != 1 {
				t.Fatal("test did not exercise completed idempotent provisioning before expiry denial")
			}
		})
	}
}

func TestCallbackCompletionRechecksAfterPersistenceAndAudit(t *testing.T) {
	for _, protocol := range []string{const4sso.ProtocolOIDC, const4sso.ProtocolSAML} {
		for _, kind := range []string{"activation", "login"} {
			for _, phase := range []string{"persistence", "audit"} {
				t.Run(protocol+"/"+kind+"/"+phase, func(t *testing.T) {
					f, authority, users := newPaidFixture(t, protocol)
					if kind == "login" {
						paidActivate(t, f, protocol)
					}
					var start dto4sso.StartResponse
					var err error
					if kind == "activation" {
						start, err = f.service.StartActivation(context.Background(), "uid-owner", "space_acme")
					} else {
						start, err = f.service.StartLogin(context.Background(), "alice@acme.test")
					}
					if err != nil {
						t.Fatal(err)
					}
					expire := func() { f.now = authority.evidence.PaidThrough }
					store := paidCompletionStore{Store: f.store}
					if phase == "audit" {
						store.afterAudit = expire
					} else if kind == "activation" {
						store.afterActivate = expire
					} else {
						store.afterExchange = expire
					}
					f.service.options.Store = store
					result, err := paidCallback(t, f, protocol, start)
					if !errors.Is(err, ErrPaymentRequired) || result.RedirectURL != "" || result.Activated || users.tokens != 0 {
						t.Fatalf("callback reported success after paid end: result=%+v err=%v", result, err)
					}
					// Committed records are not rolled back. This final check withholds
					// the activation success or raw one-time code from the caller.
				})
			}
		}
	}
}

var _ serviceaccess.Authority = (*paidAuthority)(nil)
var _ SAMLFactory = paidSAMLFactory{}
var _ oidc4sso.Factory = paidOIDCFactory{}

type valueAuthority struct{}

func (valueAuthority) ReadServiceAccess(context.Context, serviceaccess.Scope) (serviceaccess.Evidence, error) {
	return serviceaccess.Evidence{}, nil
}

func TestPaidAccessUnknownEvidenceStatusIsUnavailable(t *testing.T) {
	f, authority, _ := newPaidFixture(t, const4sso.ProtocolOIDC)
	authority.evidence.Status = serviceaccess.Status("foreign")
	if err := f.service.requirePaidAccess(context.Background(), "space_acme"); !errors.Is(err, ErrAccessUnavailable) {
		t.Fatalf("unknown evidence status: %v", err)
	}
}

// flippingStore reports the Space configuration as disabled from the second
// GetConfig call on, as if it were disabled between discovery and start.
type flippingStore struct {
	Store
	calls int
}

func (s *flippingStore) GetConfig(ctx context.Context, spaceID string) (dbo4sso.Config, error) {
	config, err := s.Store.GetConfig(ctx, spaceID)
	s.calls++
	if s.calls > 1 {
		config.Status = const4sso.StatusDisabled
	}
	return config, err
}

func TestStartLoginRejectsConfigDisabledAfterDiscovery(t *testing.T) {
	f := newFixture(t)
	f.save(t, "uid-owner", "space_acme", "acme.test")
	f.activate(t, "uid-owner", "space_acme")
	store := &flippingStore{Store: f.service.options.Store}
	f.service.options.Store = store
	if _, err := f.service.StartLogin(context.Background(), "alice@acme.test"); !errors.Is(err, ErrInvalidFlow) {
		t.Fatalf("login against disabled config: %v", err)
	}
	if store.calls < 2 {
		t.Fatalf("config re-read %d times", store.calls)
	}
}
