// Copyright 2026 Sneat.app

// Package facade4oauth implements the shared Sneat Firebase OAuth bootstrap.
package facade4oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

var (
	ErrInvalidClient        = errors.New("invalid OAuth client")
	ErrInvalidScope         = errors.New("invalid OAuth scope")
	ErrInvalidRedirectURI   = errors.New("invalid OAuth redirect URI")
	ErrInvalidGrant         = errors.New("invalid OAuth grant")
	ErrAuthorizationDenied  = errors.New("OAuth authorization denied")
	ErrAuthorizationPending = errors.New("OAuth authorization pending")
	ErrSlowDown             = errors.New("OAuth polling too quickly")
	ErrExpired              = errors.New("OAuth authorization expired")
	ErrRevoked              = errors.New("OAuth grant revoked")
	ErrNotFound             = errors.New("OAuth authorization not found")
	ErrConflict             = errors.New("OAuth authorization already exists")
)

type DeviceExchangeOutcome string

const (
	DeviceExchangeReady    DeviceExchangeOutcome = "ready"
	DeviceExchangePending  DeviceExchangeOutcome = "pending"
	DeviceExchangeSlowDown DeviceExchangeOutcome = "slow_down"
	DeviceExchangeDenied   DeviceExchangeOutcome = "denied"
	DeviceExchangeExpired  DeviceExchangeOutcome = "expired"
	DeviceExchangeInvalid  DeviceExchangeOutcome = "invalid"
)

type Store interface {
	CreateDeviceAuthorization(context.Context, string, string, dbo4oauth.DeviceAuthorization, dbo4oauth.UserCodeRef) error
	GetDeviceAuthorizationByUserCode(context.Context, string) (string, dbo4oauth.DeviceAuthorization, error)
	PrepareDeviceExchange(context.Context, string, string, time.Time) (dbo4oauth.DeviceAuthorization, DeviceExchangeOutcome, error)
	ConsumeDeviceAuthorization(context.Context, string, string, time.Time) error
	DecideDeviceAuthorization(context.Context, string, string, bool, time.Time) error
	RevokeGrant(context.Context, string, string, time.Time) error
	IsGrantActive(context.Context, string, string, time.Time) error
	PutAuthorizationCode(context.Context, string, dbo4oauth.AuthorizationCode) error
	GetAuthorizationCode(context.Context, string) (dbo4oauth.AuthorizationCode, error)
	ConsumeAuthorizationCode(context.Context, string, time.Time) error
}

type TokenIssuer interface {
	IssueCustomToken(ctx context.Context, userID string, claims map[string]any) (string, error)
}

type VerifiedIdentity struct {
	// ConsentValidUntil is the original product-consent proof deadline, not
	// a native token expiry or a renewable credential lifetime.
	ConsentValidUntil time.Time
	UserID            string
	ClientID          string
	Audience          string
	Product           string
	Scopes            []string
	GrantID           string
}

type IdentityVerifier interface {
	VerifyIDToken(ctx context.Context, rawToken string) (VerifiedIdentity, error)
}

type ClientPolicy struct {
	ID            string
	DisplayName   string
	Product       string
	Audience      string
	AllowedScopes []string
	DefaultScopes []string
	RedirectURIs  []string
}

type Config struct {
	Pepper       []byte
	PublicOrigin string
	Clients      map[string]ClientPolicy
	Now          func() time.Time
}

func DefaultClients() map[string]ClientPolicy {
	sneatScopes := []string{"openid", "profile", "sneat:spaces:read", "sneat:spaces:write"}
	datatugScopes := []string{"openid", "profile", "datatug:projects:read", "datatug:projects:write"}
	return map[string]ClientPolicy{
		const4oauth.ClientIDSneatCLI: {
			ID: const4oauth.ClientIDSneatCLI, DisplayName: "Sneat CLI", Product: "sneat", Audience: const4oauth.ClientIDSneatCLI,
			AllowedScopes: sneatScopes, DefaultScopes: sneatScopes,
		},
		const4oauth.ClientIDDataTugCLI: {
			ID: const4oauth.ClientIDDataTugCLI, DisplayName: "DataTug CLI", Product: "datatug", Audience: const4oauth.ClientIDDataTugCLI,
			AllowedScopes: datatugScopes, DefaultScopes: datatugScopes,
		},
		const4oauth.ClientIDSneatWeb: {
			ID: const4oauth.ClientIDSneatWeb, DisplayName: "Sneat", Product: "sneat", Audience: const4oauth.ClientIDSneatWeb,
			AllowedScopes: sneatScopes, DefaultScopes: sneatScopes, RedirectURIs: []string{"https://sneat.app/auth/callback"},
		},
		const4oauth.ClientIDDataTugWeb: {
			ID: const4oauth.ClientIDDataTugWeb, DisplayName: "DataTug", Product: "datatug", Audience: const4oauth.ClientIDDataTugWeb,
			AllowedScopes: datatugScopes, DefaultScopes: datatugScopes, RedirectURIs: []string{"https://datatug.app/auth/callback"},
		},
	}
}

type Service struct {
	store    Store
	issuer   TokenIssuer
	verifier IdentityVerifier
	config   Config
	product  *productMode
}

func NewService(store Store, issuer TokenIssuer, verifier IdentityVerifier, config Config) (*Service, error) {
	return newService(store, issuer, verifier, config, false)
}

func newService(store Store, issuer TokenIssuer, verifier IdentityVerifier, config Config, authorityMode bool) (*Service, error) {
	if store == nil || issuer == nil || verifier == nil {
		return nil, errors.New("OAuth service dependencies are incomplete")
	}
	if mode, ok := store.(authorityStoreMode); !authorityMode && ok && mode.ProductAuthorityRealm() != "" {
		return nil, ErrInvalidClient
	}
	if len(config.Pepper) < 32 {
		return nil, errors.New("OAuth pepper must contain at least 32 bytes")
	}
	origin, err := url.Parse(strings.TrimSpace(config.PublicOrigin))
	if err != nil || origin.Scheme != "https" || origin.Host == "" || origin.Path != "" ||
		origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" {
		return nil, errors.New("OAuth public origin must be an HTTPS origin")
	}
	if len(config.Clients) == 0 {
		config.Clients = DefaultClients()
	}
	for key, policy := range config.Clients {
		if !authorityMode && (const4oauth.IsAuthorityClientIdentifier(key) || const4oauth.IsAuthorityClientIdentifier(policy.ID) || const4oauth.IsAuthorityClientIdentifier(policy.Audience)) {
			return nil, ErrInvalidClient
		}
	}
	// Freeze policy in every mode: an ordinary caller must not inject a
	// reserved client/audience after constructor validation.
	config.Pepper = slices.Clone(config.Pepper)
	clients := make(map[string]ClientPolicy, len(config.Clients))
	for id, client := range config.Clients {
		client.AllowedScopes = slices.Clone(client.AllowedScopes)
		client.DefaultScopes = slices.Clone(client.DefaultScopes)
		client.RedirectURIs = slices.Clone(client.RedirectURIs)
		clients[id] = client
	}
	config.Clients = clients
	if config.Now == nil {
		config.Now = time.Now
	}
	config.PublicOrigin = strings.TrimSuffix(config.PublicOrigin, "/")
	return &Service{store: store, issuer: issuer, verifier: verifier, config: config}, nil
}

type DeviceStartRequest struct {
	ClientID string
	Scopes   []string
	Device   dbo4oauth.DeviceInfo
}

type DeviceStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type DevicePreview struct {
	UserCode  string               `json:"user_code"`
	Client    ClientPreview        `json:"client"`
	Device    dbo4oauth.DeviceInfo `json:"device,omitempty"`
	Scopes    []string             `json:"scopes"`
	ExpiresAt time.Time            `json:"expires_at"`
}

type ClientPreview struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Product string `json:"product"`
}

type TokenResponse struct {
	CredentialFamily sneatauth.CredentialFamily `json:"credential_family,omitempty"`
	AccessToken      string                     `json:"access_token"`
	TokenType        string                     `json:"token_type"`
	ExpiresIn        int                        `json:"expires_in"`
	Scope            string                     `json:"scope"`
	Audience         string                     `json:"aud"`
}

type UserInfoResponse struct {
	CredentialFamily sneatauth.CredentialFamily `json:"credential_family,omitempty"`
	FirebaseProject  string                     `json:"firebase_project,omitempty"`
	Subject          string                     `json:"sub"`
	Audience         string                     `json:"aud"`
	ClientID         string                     `json:"client_id"`
	Product          string                     `json:"product"`
	Scope            string                     `json:"scope"`
	Scopes           []string                   `json:"scopes"`
}

func (s *Service) StartDevice(ctx context.Context, request DeviceStartRequest) (DeviceStartResponse, error) {
	if err := request.Device.Validate(); err != nil {
		return DeviceStartResponse{}, ErrInvalidGrant
	}
	client, scopes, err := s.validateClientRequest(request.ClientID, request.Scopes, "")
	if err != nil {
		return DeviceStartResponse{}, err
	}
	deviceCode, err := randomURLToken(32)
	if err != nil {
		return DeviceStartResponse{}, err
	}
	userCode, err := randomUserCode()
	if err != nil {
		return DeviceStartResponse{}, err
	}
	now := s.config.Now().UTC()
	expires := now.Add(10 * time.Minute)
	authorizationID := s.hash(deviceCode)
	authorization := dbo4oauth.DeviceAuthorization{
		ClientID: client.ID, Audience: client.Audience, Product: client.Product, Scopes: scopes, Device: request.Device,
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: expires, PollIntervalSeconds: 5,
	}
	if s.product != nil {
		authorization.CredentialFamily = s.product.family()
		authorization.CredentialIssuer = s.product.issuer
		authorization.FirebaseProject = s.product.project
		if s.product.authorityRealm != "" {
			authorization.AuthorityBindingVersion = 1
		}
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: authorizationID, ExpiresAt: expires}
	if err = s.store.CreateDeviceAuthorization(ctx, authorizationID, s.hash(normalizeUserCode(userCode)), authorization, ref); err != nil {
		return DeviceStartResponse{}, err
	}
	verificationURI := s.config.PublicOrigin + "/device"
	if s.product != nil {
		verificationURI = s.product.issuer + "/device"
	}
	return DeviceStartResponse{
		DeviceCode: deviceCode, UserCode: userCode, VerificationURI: verificationURI,
		VerificationURIComplete: verificationURI + "#code=" + url.QueryEscape(userCode), ExpiresIn: 600, Interval: 5,
	}, nil
}

func (s *Service) PreviewDevice(ctx context.Context, userCode string) (DevicePreview, error) {
	_, authorization, err := s.store.GetDeviceAuthorizationByUserCode(ctx, s.hash(normalizeUserCode(userCode)))
	if err != nil {
		return DevicePreview{}, err
	}
	if !s.sourceFamilyMatches(authorization.CredentialFamily, authorization.CredentialIssuer, authorization.FirebaseProject, authorization.FirebaseTenant) {
		return DevicePreview{}, ErrInvalidGrant
	}
	if !s.config.Now().Before(authorization.ExpiresAt) {
		return DevicePreview{}, ErrExpired
	}
	client, ok := s.config.Clients[authorization.ClientID]
	if !ok {
		return DevicePreview{}, ErrInvalidClient
	}
	return DevicePreview{
		UserCode: formatUserCode(normalizeUserCode(userCode)),
		Client:   ClientPreview{ID: client.ID, Name: client.DisplayName, Product: client.Product},
		Device:   authorization.Device, Scopes: append([]string(nil), authorization.Scopes...), ExpiresAt: authorization.ExpiresAt,
	}, nil
}

func (s *Service) DecideDevice(ctx context.Context, userCode, userID string, approve bool) error {
	if s.validateOrdinaryConsent(ctx, userID) != nil {
		return ErrInvalidGrant
	}
	if strings.TrimSpace(userID) == "" {
		return ErrInvalidGrant
	}
	id, authorization, err := s.store.GetDeviceAuthorizationByUserCode(ctx, s.hash(normalizeUserCode(userCode)))
	if err != nil {
		return err
	}
	if !s.sourceFamilyMatches(authorization.CredentialFamily, authorization.CredentialIssuer, authorization.FirebaseProject, authorization.FirebaseTenant) {
		return ErrInvalidGrant
	}
	if err := s.validateOrdinaryConsent(ctx, userID); err != nil {
		return err
	}
	return s.store.DecideDeviceAuthorization(ctx, id, userID, approve, s.config.Now().UTC())
}

func (s *Service) ExchangeDevice(ctx context.Context, clientID, deviceCode string) (TokenResponse, error) {
	if s.product != nil {
		return s.exchangeProductDevice(ctx, clientID, deviceCode)
	}
	authorizationID := s.hash(strings.TrimSpace(deviceCode))
	authorization, outcome, err := s.store.PrepareDeviceExchange(ctx, authorizationID, clientID, s.config.Now().UTC())
	if err != nil {
		return TokenResponse{}, err
	}
	if !s.sourceFamilyMatches(authorization.CredentialFamily, authorization.CredentialIssuer, authorization.FirebaseProject, authorization.FirebaseTenant) {
		return TokenResponse{}, ErrInvalidGrant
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
	default:
		return TokenResponse{}, ErrInvalidGrant
	}
	token, err := s.issueCustomToken(ctx, authorizationID, authorization)
	if err != nil {
		return TokenResponse{}, err
	}
	if err = s.store.ConsumeDeviceAuthorization(ctx, authorizationID, clientID, s.config.Now().UTC()); err != nil {
		return TokenResponse{}, err
	}
	return tokenResponse(token, authorization.Audience, authorization.Scopes), nil
}

type AuthorizeRequest struct {
	ClientID            string
	RedirectURI         string
	Scopes              []string
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
}

type AuthorizePreview struct {
	Client      ClientPreview `json:"client"`
	RedirectURI string        `json:"redirect_uri"`
	Scopes      []string      `json:"scopes"`
	State       string        `json:"state"`
}

type AuthorizeResponse struct {
	Code        string `json:"code"`
	RedirectURI string `json:"redirect_uri"`
	State       string `json:"state"`
}

func (s *Service) PreviewAuthorize(request AuthorizeRequest) (AuthorizePreview, error) {
	client, scopes, err := s.validateClientRequest(request.ClientID, request.Scopes, request.RedirectURI)
	if err != nil {
		return AuthorizePreview{}, err
	}
	if request.CodeChallengeMethod != "S256" || !validCodeChallenge(request.CodeChallenge) || strings.TrimSpace(request.State) == "" {
		return AuthorizePreview{}, ErrInvalidGrant
	}
	return AuthorizePreview{
		Client:      ClientPreview{ID: client.ID, Name: client.DisplayName, Product: client.Product},
		RedirectURI: request.RedirectURI, Scopes: scopes, State: request.State,
	}, nil
}

func (s *Service) Authorize(ctx context.Context, userID string, request AuthorizeRequest) (AuthorizeResponse, error) {
	if s.validateOrdinaryConsent(ctx, userID) != nil {
		return AuthorizeResponse{}, ErrInvalidGrant
	}
	if strings.TrimSpace(userID) == "" {
		return AuthorizeResponse{}, ErrInvalidGrant
	}
	preview, err := s.PreviewAuthorize(request)
	if err != nil {
		return AuthorizeResponse{}, err
	}
	code, err := randomURLToken(32)
	if err != nil {
		return AuthorizeResponse{}, err
	}
	client := s.config.Clients[request.ClientID]
	now := s.config.Now().UTC()
	record := dbo4oauth.AuthorizationCode{
		ClientID: client.ID, Audience: client.Audience, Product: client.Product, UserID: userID,
		RedirectURI: preview.RedirectURI, Scopes: preview.Scopes, CodeChallenge: request.CodeChallenge,
		CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute),
	}
	if s.product != nil {
		record.CredentialFamily = s.product.family()
		record.CredentialIssuer = s.product.issuer
		record.FirebaseProject = s.product.project
		if s.product.authorityRealm != "" {
			record.AuthorityBindingVersion = 1
		}
	}
	if err = s.validateOrdinaryConsent(ctx, userID); err != nil {
		return AuthorizeResponse{}, err
	}
	if err = s.store.PutAuthorizationCode(ctx, s.hash(code), record); err != nil {
		return AuthorizeResponse{}, err
	}
	return AuthorizeResponse{Code: code, RedirectURI: preview.RedirectURI, State: preview.State}, nil
}

func (s *Service) ExchangeAuthorizationCode(ctx context.Context, clientID, code, redirectURI, verifier string) (TokenResponse, error) {
	if s.product != nil {
		return s.exchangeProductCode(ctx, clientID, code, redirectURI, verifier)
	}
	if !validPKCEVerifier(verifier) {
		return TokenResponse{}, ErrInvalidGrant
	}
	codeID := s.hash(strings.TrimSpace(code))
	record, err := s.store.GetAuthorizationCode(ctx, codeID)
	if err != nil {
		return TokenResponse{}, err
	}
	if !s.sourceFamilyMatches(record.CredentialFamily, record.CredentialIssuer, record.FirebaseProject, record.FirebaseTenant) {
		return TokenResponse{}, ErrInvalidGrant
	}
	if !s.config.Now().Before(record.ExpiresAt) || record.ConsumedAt != nil || record.ClientID != clientID || record.RedirectURI != redirectURI {
		return TokenResponse{}, ErrInvalidGrant
	}
	if !hmac.Equal([]byte(record.CodeChallenge), []byte(pkceChallenge(verifier))) {
		return TokenResponse{}, ErrInvalidGrant
	}
	authorization := dbo4oauth.DeviceAuthorization{
		ClientID: record.ClientID, Audience: record.Audience, Product: record.Product, UserID: record.UserID,
		Scopes: record.Scopes, Status: dbo4oauth.StatusApproved,
	}
	token, err := s.issueCustomToken(ctx, "web:"+codeID, authorization)
	if err != nil {
		return TokenResponse{}, err
	}
	if err = s.store.ConsumeAuthorizationCode(ctx, codeID, s.config.Now().UTC()); err != nil {
		return TokenResponse{}, err
	}
	return tokenResponse(token, record.Audience, record.Scopes), nil
}

func (s *Service) UserInfo(ctx context.Context, rawIDToken string) (UserInfoResponse, error) {
	if s.product != nil {
		return s.productUserInfo(ctx, rawIDToken)
	}
	identity, err := s.verifier.VerifyIDToken(ctx, rawIDToken)
	if err != nil || identity.UserID == "" || identity.ClientID == "" || identity.GrantID == "" {
		return UserInfoResponse{}, ErrInvalidGrant
	}
	if err = s.store.IsGrantActive(ctx, identity.GrantID, identity.UserID, s.config.Now().UTC()); err != nil {
		return UserInfoResponse{}, err
	}
	return UserInfoResponse{
		Subject: identity.UserID, Audience: identity.Audience, ClientID: identity.ClientID, Product: identity.Product,
		Scope: strings.Join(identity.Scopes, " "), Scopes: append([]string(nil), identity.Scopes...),
	}, nil
}

func (s *Service) AuthenticateBrowser(ctx context.Context, rawIDToken string) (string, error) {
	identity, err := s.verifier.VerifyIDToken(ctx, rawIDToken)
	if err != nil || strings.TrimSpace(identity.UserID) == "" {
		return "", ErrInvalidGrant
	}
	return identity.UserID, nil
}

func (s *Service) Revoke(ctx context.Context, rawIDToken, clientID string) error {
	if s.product != nil {
		return s.revokeProduct(ctx, rawIDToken, clientID)
	}
	identity, err := s.verifier.VerifyIDToken(ctx, rawIDToken)
	if err != nil || identity.UserID == "" || identity.GrantID == "" || identity.ClientID == "" {
		return ErrInvalidGrant
	}
	client, ok := s.config.Clients[identity.ClientID]
	requestedClientID := strings.TrimSpace(clientID)
	if !ok || (requestedClientID != "" && requestedClientID != identity.ClientID) ||
		identity.Audience != client.Audience || identity.Product != client.Product {
		return ErrInvalidGrant
	}
	return s.store.RevokeGrant(ctx, identity.GrantID, identity.UserID, s.config.Now().UTC())
}

func (s *Service) issueCustomToken(ctx context.Context, grantID string, authorization dbo4oauth.DeviceAuthorization) (string, error) {
	return s.issuer.IssueCustomToken(ctx, authorization.UserID, map[string]any{
		"auth_client_id": authorization.ClientID,
		"auth_audience":  authorization.Audience,
		"auth_product":   authorization.Product,
		"auth_scopes":    append([]string(nil), authorization.Scopes...),
		"auth_grant_id":  grantID,
	})
}

func tokenResponse(token, audience string, scopes []string) TokenResponse {
	return TokenResponse{AccessToken: token, TokenType: const4oauth.FirebaseTokenType, ExpiresIn: 3600, Scope: strings.Join(scopes, " "), Audience: audience}
}

func (s *Service) validateClientRequest(clientID string, requestedScopes []string, redirectURI string) (ClientPolicy, []string, error) {
	client, ok := s.config.Clients[strings.TrimSpace(clientID)]
	if !ok {
		return ClientPolicy{}, nil, ErrInvalidClient
	}
	if redirectURI != "" && !slices.Contains(client.RedirectURIs, redirectURI) {
		return ClientPolicy{}, nil, ErrInvalidRedirectURI
	}
	scopes := requestedScopes
	if len(scopes) == 0 {
		scopes = client.DefaultScopes
	}
	seen := make(map[string]bool, len(scopes))
	normalized := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		scope = strings.TrimSpace(scope)
		if scope == "" || !slices.Contains(client.AllowedScopes, scope) {
			return ClientPolicy{}, nil, ErrInvalidScope
		}
		if !seen[scope] {
			seen[scope] = true
			normalized = append(normalized, scope)
		}
	}
	return client, normalized, nil
}

func (s *Service) hash(value string) string {
	mac := hmac.New(sha256.New, s.config.Pepper)
	_, _ = mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

var randRead = rand.Read

func randomURLToken(size int) (string, error) {
	buffer := make([]byte, size)
	if _, err := randRead(buffer); err != nil {
		return "", fmt.Errorf("generate OAuth secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func randomUserCode() (string, error) {
	buffer := make([]byte, 5)
	if _, err := randRead(buffer); err != nil {
		return "", fmt.Errorf("generate OAuth user code: %w", err)
	}
	raw := strings.TrimRight(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buffer), "=")
	return formatUserCode(raw[:8]), nil
}

func normalizeUserCode(value string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(value), "-", ""))
}

func formatUserCode(value string) string {
	if len(value) != 8 {
		return value
	}
	return value[:4] + "-" + value[4:]
}

func validCodeChallenge(value string) bool {
	if len(value) < 43 || len(value) > 128 {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func validPKCEVerifier(value string) bool {
	if len(value) < 43 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || strings.ContainsRune("-._~", char) {
			continue
		}
		return false
	}
	return true
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
