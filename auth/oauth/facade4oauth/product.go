package facade4oauth

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// ProductIssuance is a single candidate, generated before transaction retries.
// Identity, audience and scopes come exclusively from the approved source.
type ProductIssuance struct {
	Digest          string
	Issuer          string
	FirebaseProject string
	IssuedAt        time.Time
	ExpiresAt       time.Time
}

// ProductStore is additive: legacy Store implementations need not change.
// Implementations must atomically consume a matching v1 source and insert one
// credential. Unknown commit outcomes must remain errors, never known success.
type ProductStore interface {
	Store
	ExchangeProductDevice(context.Context, string, string, ProductIssuance) (sneatauth.ProductDelegation, DeviceExchangeOutcome, error)
	ExchangeProductCode(context.Context, string, string, string, string, ProductIssuance) (sneatauth.ProductDelegation, error)
	GetProductDelegation(context.Context, string) (sneatauth.ProductDelegation, error)
	RevokeProductDelegation(context.Context, string, string, string, string) error
}

// FirebaseIdentityVerifier is a trusted host port, never a client assertion.
// Its caller must supply independent consent/recovery eligibility before this
// service is exposed. Firebase facts alone do not establish that eligibility.
type FirebaseIdentityVerifier interface {
	VerifyFirebaseIdentity(context.Context, string) (sneatauth.FirebaseIdentity, error)
}

type ProductConfig struct {
	Config
	FirebaseProject string
	Lifetime        time.Duration
}

type productMode struct {
	store          ProductStore
	issuer         string
	project        string
	lifetime       time.Duration
	authorityRealm string
}

var productEntropy io.Reader = rand.Reader

func (*productMode) family() sneatauth.CredentialFamily { return sneatauth.ProductDelegationFamily }

// NewProductService creates a dormant, explicit v1 service. It has no Firebase
// token issuer. Nothing registers it globally or enables protected decisions.
func NewProductService(store ProductStore, verifier FirebaseIdentityVerifier, config ProductConfig) (*Service, error) {
	mode, ok := store.(interface{ ProductConsentRequired() bool })
	if !ok || !mode.ProductConsentRequired() {
		return nil, ErrInvalidGrant
	}
	if nilProductDependency(store) || nilProductDependency(verifier) {
		return nil, errors.New("product OAuth dependencies are incomplete")
	}
	if mode, ok := store.(authorityStoreMode); ok && mode.ProductAuthorityRealm() != "" {
		return nil, ErrInvalidClient
	}
	return newProductService(store, productBrowserVerifier{verifier, config.FirebaseProject, config.Now}, config, false)
}

func newProductService(store ProductStore, verifier IdentityVerifier, config ProductConfig, authorityMode bool) (*Service, error) {
	if config.Lifetime == 0 {
		config.Lifetime = sneatauth.MaxProductDelegationLifetime
	}
	issuer := config.PublicOrigin + sneatauth.ProductDelegationPath
	if config.Lifetime < time.Second || config.Lifetime > sneatauth.MaxProductDelegationLifetime ||
		config.Lifetime%time.Second != 0 || sneatauth.ValidateProductDelegationRealm(issuer, config.FirebaseProject, "") != nil {
		return nil, sneatauth.ErrInvalidProductDelegation
	}
	service, err := newService(store, noFirebaseIssuer{}, verifier, config.Config, authorityMode)
	if err != nil {
		return nil, err
	}
	service.product = &productMode{store: store, issuer: issuer, project: config.FirebaseProject, lifetime: config.Lifetime}
	if authorityMode {
		service.product.authorityRealm = issuer
	}
	return service, nil
}

func nilProductDependency(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

// ProductIssuer returns the explicitly configured v1 issuer, or empty for a
// legacy service. HTTP constructors use it to prevent accidental family wiring.
func (s *Service) ProductIssuer() string {
	if s.product == nil {
		return ""
	}
	return s.product.issuer
}

// ProductFirebaseProject is the sole configured v1 identity realm.
func (s *Service) ProductFirebaseProject() string {
	if s.product == nil {
		return ""
	}
	return s.product.project
}

type noFirebaseIssuer struct{}

func (noFirebaseIssuer) IssueCustomToken(context.Context, string, map[string]any) (string, error) {
	return "", ErrInvalidGrant
}

type productBrowserVerifier struct {
	verifier FirebaseIdentityVerifier
	project  string
	now      func() time.Time
}

func (v productBrowserVerifier) VerifyIDToken(ctx context.Context, raw string) (VerifiedIdentity, error) {
	// Only a Firebase JWT is eligible for this port; opaque credentials never
	// reach it, even if a host accidentally supplies an overly broad verifier.
	if strings.HasPrefix(strings.ToLower(raw), "pd") || strings.Count(raw, ".") != 2 || strings.TrimSpace(raw) != raw {
		return VerifiedIdentity{}, ErrInvalidGrant
	}
	facts, err := v.verifier.VerifyFirebaseIdentity(ctx, raw)
	now := time.Now()
	if v.now != nil {
		now = v.now()
	}
	if err != nil || facts.UID == "" || strings.TrimSpace(facts.UID) != facts.UID ||
		facts.FirebaseProject != v.project || facts.FirebaseTenant != "" || facts.AuthTime.IsZero() ||
		facts.AuthTime.After(facts.IssuedAt) || facts.IssuedAt.After(now) || !now.Before(facts.ExpiresAt) || facts.SignInProvider == "" || facts.ConsentValidUntil.IsZero() || !now.Before(facts.ConsentValidUntil) || facts.ConsentValidUntil.After(facts.ExpiresAt) || facts.ConsentValidUntil.After(facts.AuthTime.Add(5*time.Minute)) {
		return VerifiedIdentity{}, ErrInvalidGrant
	}
	return VerifiedIdentity{UserID: facts.UID, ConsentValidUntil: facts.ConsentValidUntil}, nil
}

func (s *Service) sourceFamilyMatches(family sneatauth.CredentialFamily, issuer, project, tenant string) bool {
	if s.product == nil {
		return family == "" && issuer == "" && project == "" && tenant == ""
	}
	return family == sneatauth.ProductDelegationFamily && issuer == s.product.issuer && project == s.product.project && tenant == ""
}

func (s *Service) productCandidate() (string, ProductIssuance, error) {
	bearer, digest, err := sneatauth.NewProductDelegationBearer(productEntropy)
	if err != nil {
		return "", ProductIssuance{}, err
	}
	now := s.config.Now().UTC()
	return bearer, ProductIssuance{Digest: digest, Issuer: s.product.issuer, FirebaseProject: s.product.project,
		IssuedAt: now, ExpiresAt: now.Add(s.product.lifetime)}, nil
}

func (s *Service) exchangeProductDevice(ctx context.Context, clientID, code string) (TokenResponse, error) {
	if ctx == nil || ctx.Err() != nil {
		return TokenResponse{}, ErrInvalidGrant
	}
	if _, _, err := s.validateClientRequest(clientID, nil, ""); err != nil {
		return TokenResponse{}, err
	}
	bearer, candidate, err := s.productCandidate()
	if err != nil {
		return TokenResponse{}, err
	}
	source := s.hash(strings.TrimSpace(code))
	principal, outcome, err := s.product.store.ExchangeProductDevice(ctx, source, clientID, candidate)
	if err != nil {
		return TokenResponse{}, err
	}
	switch outcome {
	case DeviceExchangePending:
		return TokenResponse{}, ErrAuthorizationPending
	case DeviceExchangeSlowDown:
		return TokenResponse{}, ErrSlowDown
	case DeviceExchangeDenied:
		return TokenResponse{}, ErrAuthorizationDenied
	case DeviceExchangeExpired:
		return TokenResponse{}, ErrExpired
	case DeviceExchangeReady:
		return s.productResponse(ctx, bearer, principal, clientID, source, candidate)
	default:
		return TokenResponse{}, ErrInvalidGrant
	}
}

func (s *Service) exchangeProductCode(ctx context.Context, clientID, code, redirect, verifier string) (TokenResponse, error) {
	if ctx == nil || ctx.Err() != nil {
		return TokenResponse{}, ErrInvalidGrant
	}
	if !validPKCEVerifier(verifier) {
		return TokenResponse{}, ErrInvalidGrant
	}
	if _, _, err := s.validateClientRequest(clientID, nil, redirect); err != nil {
		return TokenResponse{}, err
	}
	bearer, candidate, err := s.productCandidate()
	if err != nil {
		return TokenResponse{}, err
	}
	source := s.hash(strings.TrimSpace(code))
	principal, err := s.product.store.ExchangeProductCode(ctx, source, clientID, redirect, pkceChallenge(verifier), candidate)
	if err != nil {
		return TokenResponse{}, err
	}
	return s.productResponse(ctx, bearer, principal, clientID, "web:"+source, candidate)
}

func (s *Service) validProduct(principal sneatauth.ProductDelegation) bool {
	client, ok := s.config.Clients[principal.ClientID]
	return ok && principal.Issuer == s.product.issuer && principal.FirebaseProject == s.product.project &&
		principal.FirebaseTenant == "" && principal.Audience == client.Audience && principal.Product == client.Product &&
		principal.ActiveAt(s.config.Now()) == nil && allProductScopesAllowed(principal.Scopes, client.AllowedScopes)
}

func allProductScopesAllowed(scopes, allowed []string) bool {
	for _, scope := range scopes {
		if !slices.Contains(allowed, scope) {
			return false
		}
	}
	return true
}

func (s *Service) productResponse(ctx context.Context, bearer string, principal sneatauth.ProductDelegation, clientID, sourceID string, candidate ProductIssuance) (TokenResponse, error) {
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	if ctx.Err() != nil || err != nil || principal.Digest != digest || principal.ClientID != clientID || principal.SourceID != sourceID ||
		!principal.IssuedAt.Equal(candidate.IssuedAt) || !principal.ExpiresAt.Equal(candidate.ExpiresAt) || !s.validProduct(principal) {
		return TokenResponse{}, ErrInvalidGrant
	}
	remaining := int(principal.ExpiresAt.Sub(s.config.Now()) / time.Second)
	if remaining <= 0 {
		return TokenResponse{}, ErrExpired
	}
	return TokenResponse{CredentialFamily: sneatauth.ProductDelegationFamily, AccessToken: bearer, TokenType: "Bearer", ExpiresIn: remaining,
		Scope: strings.Join(principal.Scopes, " "), Audience: principal.Audience}, nil
}

func (s *Service) productUserInfo(ctx context.Context, bearer string) (UserInfoResponse, error) {
	if ctx == nil || ctx.Err() != nil {
		return UserInfoResponse{}, ErrInvalidGrant
	}
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	if err != nil {
		return UserInfoResponse{}, ErrInvalidGrant
	}
	principal, err := s.product.store.GetProductDelegation(ctx, digest)
	if err != nil {
		return UserInfoResponse{}, err
	}
	if ctx.Err() != nil || principal.Digest != digest || !s.validProduct(principal) {
		return UserInfoResponse{}, ErrInvalidGrant
	}
	return UserInfoResponse{CredentialFamily: principal.Family, FirebaseProject: principal.FirebaseProject, Subject: principal.UserID, Audience: principal.Audience, ClientID: principal.ClientID,
		Product: principal.Product, Scope: strings.Join(principal.Scopes, " "), Scopes: slices.Clone(principal.Scopes)}, nil
}

func (s *Service) revokeProduct(ctx context.Context, bearer, clientID string) error {
	if ctx == nil || ctx.Err() != nil {
		return ErrInvalidGrant
	}
	digest, err := sneatauth.ProductDelegationDigest(bearer)
	if err != nil {
		return ErrInvalidGrant
	}
	if clientID != "" {
		if _, ok := s.config.Clients[clientID]; !ok {
			return ErrInvalidClient
		}
	}
	return s.product.store.RevokeProductDelegation(ctx, digest, s.product.issuer, s.product.project, clientID)
}
