package facade4oauth

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

type productStoreStub struct {
	*mockStore
	device func(context.Context, string, string, ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error)
	code   func(context.Context, string, string, string, string, ProductIssuance) (sneatauth.ProductDelegation, error)
	get    func(context.Context, string) (sneatauth.ProductDelegation, error)
	revoke func(context.Context, string, string, string, string) error
}

func (s *productStoreStub) ExchangeProductDevice(c context.Context, id, client string, p ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error) {
	return s.device(c, id, client, p)
}
func (s *productStoreStub) ExchangeProductCode(c context.Context, id, client, redirect, challenge string, p ProductIssuance) (sneatauth.ProductDelegation, error) {
	return s.code(c, id, client, redirect, challenge, p)
}
func (s *productStoreStub) GetProductDelegation(c context.Context, d string) (sneatauth.ProductDelegation, error) {
	return s.get(c, d)
}
func (s *productStoreStub) RevokeProductDelegation(c context.Context, d, i, p, id string) error {
	return s.revoke(c, d, i, p, id)
}

func (s *productStoreStub) ProductConsentRequired() bool { return s != nil }

type productFactsVerifier struct {
	facts sneatauth.FirebaseIdentity
	err   error
}

func (v productFactsVerifier) VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error) {
	return v.facts, v.err
}

func productServiceFixture(t *testing.T) (*Service, *productStoreStub, *time.Time) {
	t.Helper()
	now := time.Now().UTC()
	store := &productStoreStub{mockStore: &mockStore{}}
	store.device = func(_ context.Context, id, client string, c ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error) {
		return stubPrincipal(c, id, client), DeviceExchangeReady, nil
	}
	store.code = func(_ context.Context, id, client, _, _ string, c ProductIssuance) (sneatauth.ProductDelegation, error) {
		return stubPrincipal(c, "web:"+id, client), nil
	}
	store.revoke = func(context.Context, string, string, string, string) error { return nil }
	store.get = func(context.Context, string) (sneatauth.ProductDelegation, error) {
		return sneatauth.ProductDelegation{}, ErrNotFound
	}
	facts := sneatauth.FirebaseIdentity{UID: "uid", FirebaseProject: "sneat-eur3-1", AuthTime: now.Add(-time.Minute), IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: now.Add(time.Minute)}
	s, err := NewProductService(store, productFactsVerifier{facts: facts}, ProductConfig{Config: Config{Pepper: []byte("0123456789abcdef0123456789abcdef"), PublicOrigin: "https://auth.sneat.co", Now: func() time.Time { return now }}, FirebaseProject: "sneat-eur3-1"})
	if err != nil {
		t.Fatal(err)
	}
	return s, store, &now
}

func stubPrincipal(c ProductIssuance, source, client string) sneatauth.ProductDelegation {
	product := "datatug"
	if strings.HasPrefix(client, "sneat-") {
		product = "sneat"
	}
	return sneatauth.ProductDelegation{Family: sneatauth.ProductDelegationFamily, Digest: c.Digest, Issuer: c.Issuer, FirebaseProject: c.FirebaseProject, UserID: "uid", ClientID: client, Audience: client, Product: product, Scopes: []string{"openid"}, SourceID: source, IssuedAt: c.IssuedAt, ExpiresAt: c.ExpiresAt}
}

func TestProductConstructorSnapshotsAndRefusesInvalidDependencies(t *testing.T) {
	s, store, now := productServiceFixture(t)
	if s.ProductIssuer() != "https://auth.sneat.co"+sneatauth.ProductDelegationPath || s.ProductFirebaseProject() != "sneat-eur3-1" || s.product.lifetime != time.Hour {
		t.Fatal("constructor lost frozen binding")
	}
	cfg := ProductConfig{Config: s.config, FirebaseProject: s.product.project}
	cfg.Clients = DefaultClients()
	facts := productFactsVerifier{facts: sneatauth.FirebaseIdentity{UID: "uid", FirebaseProject: cfg.FirebaseProject, AuthTime: now.Add(-time.Minute), IssuedAt: now.Add(-time.Second), ExpiresAt: now.Add(time.Hour), SignInProvider: "google.com", ConsentValidUntil: now.Add(time.Minute)}}
	for _, change := range []func(*ProductConfig){func(c *ProductConfig) { c.Lifetime = -time.Second }, func(c *ProductConfig) { c.Lifetime = 2 * time.Hour }, func(c *ProductConfig) { c.Lifetime = time.Second + 1 }, func(c *ProductConfig) { c.FirebaseProject = "" }, func(c *ProductConfig) { c.Pepper = nil }} {
		bad := cfg
		change(&bad)
		if _, err := NewProductService(store, facts, bad); err == nil {
			t.Fatal("invalid constructor accepted")
		}
	}
	if _, err := NewProductService(nil, facts, cfg); err == nil {
		t.Fatal("nil store accepted")
	}
	var nilStore *productStoreStub
	if _, err := NewProductService(nilStore, facts, cfg); err == nil {
		t.Fatal("typed nil store accepted")
	}
	if _, err := NewProductService(store, nil, cfg); err == nil {
		t.Fatal("nil verifier accepted")
	}
	var nilVerifier *productFactsVerifier
	if _, err := NewProductService(store, nilVerifier, cfg); err == nil {
		t.Fatal("typed nil verifier accepted")
	}
	copy, err := NewProductService(store, facts, cfg)
	if err != nil {
		t.Fatal(err)
	}
	oldHash := copy.hash("source")
	cfg.Pepper[0] = 'x'
	cfg.Clients[const4oauth.ClientIDDataTugCLI].AllowedScopes[0] = "mutated"
	cfg.Clients[const4oauth.ClientIDDataTugCLI].DefaultScopes[0] = "mutated"
	cfg.Clients[const4oauth.ClientIDDataTugWeb].RedirectURIs[0] = "https://other.test/cb"
	if copy.hash("source") != oldHash || copy.config.Clients[const4oauth.ClientIDDataTugCLI].AllowedScopes[0] != "openid" || copy.config.Clients[const4oauth.ClientIDDataTugWeb].RedirectURIs[0] != "https://datatug.app/auth/callback" {
		t.Fatal("caller changed retained issuance policy")
	}
	if token, err := s.issuer.IssueCustomToken(context.Background(), "uid", nil); !errors.Is(err, ErrInvalidGrant) || token != "" {
		t.Fatal("v1 has Firebase mint fallback")
	}
}

func TestProductConsentFactsAndSourceIsolation(t *testing.T) {
	s, store, now := productServiceFixture(t)
	ctx := context.Background()
	if uid, err := s.AuthenticateBrowser(ctx, "header.payload.signature"); err != nil || uid != "uid" {
		t.Fatal("verified facts refused", err)
	}
	if _, err := s.AuthenticateBrowser(ctx, "pd1_opaque"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("product bearer reached browser verifier")
	}
	for _, opaque := range []string{"pd1_header.payload.signature", "pd2_header.payload.signature", "PD1_header.payload.signature"} {
		if _, err := s.AuthenticateBrowser(ctx, opaque); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("malformed or future opaque family reached browser verifier")
		}
	}
	good := s.verifier.(productBrowserVerifier)
	facts := good.verifier.(productFactsVerifier).facts
	for _, change := range []func(*sneatauth.FirebaseIdentity){func(f *sneatauth.FirebaseIdentity) { f.UID = "" }, func(f *sneatauth.FirebaseIdentity) { f.FirebaseProject = "other" }, func(f *sneatauth.FirebaseIdentity) { f.FirebaseTenant = "tenant" }, func(f *sneatauth.FirebaseIdentity) { f.AuthTime = time.Time{} }, func(f *sneatauth.FirebaseIdentity) { f.AuthTime = f.IssuedAt.Add(time.Second) }, func(f *sneatauth.FirebaseIdentity) { f.IssuedAt = now.Add(time.Second) }, func(f *sneatauth.FirebaseIdentity) { f.ExpiresAt = *now }, func(f *sneatauth.FirebaseIdentity) { f.SignInProvider = "" }} {
		bad := facts
		change(&bad)
		v := productBrowserVerifier{productFactsVerifier{facts: bad}, s.product.project, good.now}
		if _, err := v.VerifyIDToken(ctx, "header.payload.signature"); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("unbound browser facts accepted")
		}
	}
	v := productBrowserVerifier{productFactsVerifier{err: ErrRevoked}, s.product.project, good.now}
	if _, err := v.VerifyIDToken(ctx, "header.payload.signature"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("verifier error accepted")
	}
	actual := time.Now()
	facts.AuthTime = actual.Add(-time.Minute)
	facts.IssuedAt = actual.Add(-time.Second)
	facts.ExpiresAt = actual.Add(time.Hour)
	facts.ConsentValidUntil = actual.Add(time.Minute)
	v = productBrowserVerifier{productFactsVerifier{facts: facts}, s.product.project, nil}
	if _, err := v.VerifyIDToken(ctx, "header.payload.signature"); err != nil {
		t.Fatal("default consent clock failed", err)
	}
	var source dbo4oauth.DeviceAuthorization
	store.createDeviceAuthFunc = func(_ context.Context, _, _ string, a dbo4oauth.DeviceAuthorization, _ dbo4oauth.UserCodeRef) error {
		source = a
		return nil
	}
	started, err := s.StartDevice(ctx, DeviceStartRequest{ClientID: const4oauth.ClientIDDataTugCLI})
	if err != nil || started.VerificationURI != s.ProductIssuer()+"/device" || source.CredentialIssuer != s.ProductIssuer() || source.CredentialFamily != sneatauth.ProductDelegationFamily || source.FirebaseProject != s.product.project {
		t.Fatal("v1 source lost protocol realm", err)
	}
	store.getDeviceAuthByUserCode = func(context.Context, string) (string, dbo4oauth.DeviceAuthorization, error) {
		return "source", source, nil
	}
	if _, err = s.PreviewDevice(ctx, started.UserCode); err != nil {
		t.Fatal(err)
	}
	ctx, _, cancel, err := s.AuthenticateBrowserContext(ctx, "header.payload.signature")
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if err = s.DecideDevice(ctx, started.UserCode, "uid", true); err != nil {
		t.Fatal(err)
	}
	source.CredentialFamily = ""
	if _, err = s.PreviewDevice(ctx, started.UserCode); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("legacy preview crossed family")
	}
	if err = s.DecideDevice(ctx, started.UserCode, "uid", true); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("legacy decision crossed family")
	}
	var code dbo4oauth.AuthorizationCode
	store.putAuthCodeFunc = func(_ context.Context, _ string, c dbo4oauth.AuthorizationCode) error { code = c; return nil }
	verifier := strings.Repeat("a", 43)
	if _, err = s.Authorize(ctx, "uid", AuthorizeRequest{ClientID: const4oauth.ClientIDDataTugWeb, RedirectURI: "https://datatug.app/auth/callback", State: "state", CodeChallenge: pkceChallenge(verifier), CodeChallengeMethod: "S256"}); err != nil || code.CredentialFamily != sneatauth.ProductDelegationFamily || code.CredentialIssuer != s.ProductIssuer() {
		t.Fatal("v1 code lost family", err)
	}
	legacy, err := NewService(store, &mockIssuer{}, &mockVerifier{}, validConfig())
	if err != nil {
		t.Fatal(err)
	}
	if legacy.ProductIssuer() != "" || legacy.ProductFirebaseProject() != "" {
		t.Fatal("legacy marked product")
	}
	source.CredentialFamily = sneatauth.ProductDelegationFamily
	if _, err = legacy.PreviewDevice(ctx, started.UserCode); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("v1 preview entered legacy")
	}
	if err = legacy.DecideDevice(ctx, started.UserCode, "uid", true); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("v1 consent entered legacy")
	}
	store.prepareDeviceExFunc = func(context.Context, string, string, time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error) {
		return source, DeviceExchangeReady, nil
	}
	if _, err = legacy.ExchangeDevice(ctx, source.ClientID, started.DeviceCode); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("v1 source minted Firebase")
	}
	store.getAuthCodeFunc = func(context.Context, string) (dbo4oauth.AuthorizationCode, error) { return code, nil }
	if _, err = legacy.ExchangeAuthorizationCode(ctx, code.ClientID, "code", code.RedirectURI, verifier); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("v1 code minted Firebase")
	}
}

func TestProductExchangeAdmissionAndFailures(t *testing.T) {
	ctx := context.Background()
	s, store, _ := productServiceFixture(t)
	for _, client := range []string{const4oauth.ClientIDSneatCLI, const4oauth.ClientIDDataTugCLI, const4oauth.ClientIDSneatWeb, const4oauth.ClientIDDataTugWeb} {
		response, err := s.ExchangeDevice(ctx, client, "device-secret")
		if err != nil || response.CredentialFamily != sneatauth.ProductDelegationFamily || response.TokenType != "Bearer" || response.Audience != client || response.ExpiresIn != 3600 {
			t.Fatal("configured client lost product binding", err)
		}
	}
	verifier := strings.Repeat("a", 43)
	for _, client := range []string{const4oauth.ClientIDSneatWeb, const4oauth.ClientIDDataTugWeb} {
		redirect := s.config.Clients[client].RedirectURIs[0]
		if response, err := s.ExchangeAuthorizationCode(ctx, client, "code", redirect, verifier); err != nil || response.Audience != client {
			t.Fatal("code failed", err)
		}
	}
	if _, err := s.ExchangeDevice(ctx, "unknown", "code"); !errors.Is(err, ErrInvalidClient) {
		t.Fatal("unknown client admitted")
	}
	if _, err := s.ExchangeAuthorizationCode(ctx, "unknown", "code", "https://bad.test", verifier); !errors.Is(err, ErrInvalidClient) {
		t.Fatal("unknown code client admitted")
	}
	if _, err := s.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDDataTugWeb, "code", "https://datatug.app/auth/callback", "short"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("invalid verifier admitted")
	}
	for outcome, want := range map[DeviceExchangeOutcome]error{DeviceExchangePending: ErrAuthorizationPending, DeviceExchangeSlowDown: ErrSlowDown, DeviceExchangeDenied: ErrAuthorizationDenied, DeviceExchangeExpired: ErrExpired, DeviceExchangeInvalid: ErrInvalidGrant} {
		store.device = func(context.Context, string, string, ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error) {
			return sneatauth.ProductDelegation{}, outcome, nil
		}
		if _, err := s.ExchangeDevice(ctx, const4oauth.ClientIDDataTugCLI, "code"); !errors.Is(err, want) {
			t.Fatal("poll outcome changed", err)
		}
	}
	store.device = func(context.Context, string, string, ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error) {
		return sneatauth.ProductDelegation{}, DeviceExchangeReady, ErrRevoked
	}
	if _, err := s.ExchangeDevice(ctx, const4oauth.ClientIDDataTugCLI, "code"); !errors.Is(err, ErrRevoked) {
		t.Fatal("store failure swallowed")
	}
	store.code = func(context.Context, string, string, string, string, ProductIssuance) (sneatauth.ProductDelegation, error) {
		return sneatauth.ProductDelegation{}, ErrRevoked
	}
	if _, err := s.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDDataTugWeb, "code", "https://datatug.app/auth/callback", verifier); !errors.Is(err, ErrRevoked) {
		t.Fatal("code failure swallowed")
	}
	old := productEntropy
	productEntropy = strings.NewReader("")
	defer func() { productEntropy = old }()
	store.device = func(context.Context, string, string, ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error) {
		t.Fatal("entropy failure reached device store")
		return sneatauth.ProductDelegation{}, DeviceExchangeInvalid, nil
	}
	store.code = func(context.Context, string, string, string, string, ProductIssuance) (sneatauth.ProductDelegation, error) {
		t.Fatal("entropy failure reached code store")
		return sneatauth.ProductDelegation{}, nil
	}
	if response, err := s.ExchangeDevice(ctx, const4oauth.ClientIDDataTugCLI, "code"); !errors.Is(err, io.EOF) || response.AccessToken != "" {
		t.Fatal("entropy failure released token")
	}
	if response, err := s.ExchangeAuthorizationCode(ctx, const4oauth.ClientIDDataTugWeb, "code", "https://datatug.app/auth/callback", verifier); !errors.Is(err, io.EOF) || response.AccessToken != "" {
		t.Fatal("code entropy failure released token")
	}
}

func TestProductResponseAndUserInfoDoNotWidenOrRebase(t *testing.T) {
	ctx := context.Background()
	s, store, now := productServiceFixture(t)
	bearer, candidate, err := s.productCandidate()
	if err != nil {
		t.Fatal(err)
	}
	p := stubPrincipal(candidate, "source", const4oauth.ClientIDDataTugCLI)
	for name, change := range map[string]func(*sneatauth.ProductDelegation){"digest": func(p *sneatauth.ProductDelegation) { p.Digest = strings.Repeat("c", 64) }, "client": func(p *sneatauth.ProductDelegation) {
		p.ClientID = const4oauth.ClientIDDataTugWeb
		p.Audience = p.ClientID
	}, "source": func(p *sneatauth.ProductDelegation) { p.SourceID = "other" }, "issued": func(p *sneatauth.ProductDelegation) { p.IssuedAt = p.IssuedAt.Add(-time.Second) }, "expiry": func(p *sneatauth.ProductDelegation) { p.ExpiresAt = p.ExpiresAt.Add(-time.Second) }, "realm": func(p *sneatauth.ProductDelegation) { p.FirebaseProject = "other" }, "scope": func(p *sneatauth.ProductDelegation) { p.Scopes = []string{"unknown"} }} {
		t.Run(name, func(t *testing.T) {
			q := p.Clone()
			change(&q)
			if response, err := s.productResponse(ctx, bearer, q, p.ClientID, "source", candidate); !errors.Is(err, ErrInvalidGrant) || response.AccessToken != "" {
				t.Fatal("mismatched issuance released bearer")
			}
		})
	}
	if _, err = s.productResponse(ctx, "firebase", p, p.ClientID, "source", candidate); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("malformed credential response accepted")
	}
	*now = p.ExpiresAt.Add(-time.Millisecond)
	if _, err = s.productResponse(ctx, bearer, p, p.ClientID, "source", candidate); !errors.Is(err, ErrExpired) {
		t.Fatal("subsecond usable expiry claimed", err)
	}
	*now = p.IssuedAt
	store.get = func(_ context.Context, d string) (sneatauth.ProductDelegation, error) {
		if d != p.Digest {
			t.Fatal("wrong digest lookup")
		}
		return p, nil
	}
	info, err := s.UserInfo(ctx, bearer)
	if err != nil || info.CredentialFamily != sneatauth.ProductDelegationFamily || info.FirebaseProject != p.FirebaseProject || info.Subject != p.UserID {
		t.Fatal("userinfo lost kind/realm", err)
	}
	info.Scopes[0] = "changed"
	if p.Scopes[0] != "openid" {
		t.Fatal("userinfo aliases stored scopes")
	}
	p.ExpiresAt = *now
	if _, err = s.UserInfo(ctx, bearer); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("expired userinfo admitted")
	}
	if _, err = s.UserInfo(ctx, "firebase"); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("userinfo Firebase fallback")
	}
	store.get = func(context.Context, string) (sneatauth.ProductDelegation, error) {
		return sneatauth.ProductDelegation{}, ErrNotFound
	}
	if _, err = s.UserInfo(ctx, bearer); !errors.Is(err, ErrNotFound) {
		t.Fatal("missing state hidden")
	}
	store.revoke = func(_ context.Context, d, issuer, project, client string) error {
		if d != candidate.Digest || issuer != candidate.Issuer || project != candidate.FirebaseProject || client != p.ClientID {
			t.Fatal("revoke lost binding")
		}
		return ErrRevoked
	}
	if err = s.Revoke(ctx, bearer, p.ClientID); !errors.Is(err, ErrRevoked) {
		t.Fatal("revoke store error hidden")
	}
	if err = s.Revoke(ctx, bearer, "unknown"); !errors.Is(err, ErrInvalidClient) {
		t.Fatal("unknown revoke client admitted")
	}
	if err = s.Revoke(ctx, "firebase", ""); !errors.Is(err, ErrInvalidGrant) {
		t.Fatal("revoke Firebase fallback")
	}
	store.revoke = func(context.Context, string, string, string, string) error { return nil }
	if err = s.Revoke(ctx, bearer, ""); err != nil {
		t.Fatal("idempotent protocol exception failed", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for _, invalid := range []context.Context{nil, cancelled} {
		if _, err = s.ExchangeDevice(invalid, p.ClientID, "code"); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("cancelled device admitted")
		}
		if _, err = s.ExchangeAuthorizationCode(invalid, p.ClientID, "code", "", ""); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("cancelled code admitted")
		}
		if _, err = s.UserInfo(invalid, bearer); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("cancelled userinfo admitted")
		}
		if err = s.Revoke(invalid, bearer, ""); !errors.Is(err, ErrInvalidGrant) {
			t.Fatal("cancelled revoke admitted")
		}
	}
}
