// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

const (
	flowLifetime     = 10 * time.Minute
	exchangeLifetime = time.Minute
)

type Options struct {
	Store                      Store
	Cipher                     secret4sso.Cipher
	OIDC                       oidc4sso.Factory
	Trust                      oidc4sso.TrustVerifier
	Access                     SpaceAccess
	Users                      UserDirectory
	SneatUsers                 SneatUsers
	Memberships                Memberships
	CallbackURL                string
	ApplicationBaseURL         string
	AllowedApplicationBaseURLs []string
	AllowedLoginHostSuffixes   []string
	AllowInsecureIssuer        bool
	Now                        func() time.Time
	Random                     func() (string, error)
}

type Service struct {
	options Options
}

type CallbackResult struct {
	RedirectURL string
	UserID      string
	SpaceID     string
	Activated   bool
}

func NewService(options Options) (*Service, error) {
	if options.Store == nil || options.Cipher == nil || options.OIDC == nil || options.Trust == nil ||
		options.Access == nil || options.Users == nil || options.SneatUsers == nil || options.Memberships == nil {
		return nil, errors.New("SSO service dependencies are incomplete")
	}
	if _, err := strictAbsoluteURL(options.CallbackURL, true); err != nil {
		return nil, fmt.Errorf("invalid SSO callback URL: %w", err)
	}
	applicationURL, err := strictAbsoluteURL(options.ApplicationBaseURL, true)
	if err != nil || applicationURL.RawQuery != "" || applicationURL.Fragment != "" {
		return nil, errors.New("SSO application base URL must be an absolute URL without query or fragment")
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Random == nil {
		options.Random = randomToken
	}
	return &Service{options: options}, nil
}

func (s *Service) Discover(ctx context.Context, email string) (dto4sso.DiscoverResponse, error) {
	return s.DiscoverForHost(ctx, email, "")
}

func (s *Service) DiscoverForHost(ctx context.Context, email, loginHost string) (dto4sso.DiscoverResponse, error) {
	if strings.TrimSpace(loginHost) != "" {
		host, err := normalizeHost(loginHost)
		if err != nil {
			return dto4sso.DiscoverResponse{}, err
		}
		hostRoute, err := s.options.Store.GetHostRoute(ctx, host)
		if err == nil {
			response := dto4sso.DiscoverResponse{Domain: hostRoute.Domain, FixedDomain: true}
			if email != "" {
				domain, emailErr := EmailDomain(email)
				if emailErr != nil {
					return dto4sso.DiscoverResponse{}, emailErr
				}
				if domain != hostRoute.Domain {
					return dto4sso.DiscoverResponse{}, fmt.Errorf("%w: this company login requires an @%s email", ErrInvalidInput, hostRoute.Domain)
				}
			}
			config, getErr := s.options.Store.GetConfig(ctx, hostRoute.SpaceID)
			if getErr != nil {
				return response, nil
			}
			response.Configured = validHostRoute(hostRoute, config)
			return response, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return dto4sso.DiscoverResponse{}, err
		}
		// Tenant-host probing happens before the user enters an email address.
		// An ordinary application host is therefore a valid, non-configured result,
		// not an invalid-email error.
		if strings.TrimSpace(email) == "" {
			return dto4sso.DiscoverResponse{}, nil
		}
	}
	domain, err := EmailDomain(email)
	if err != nil {
		return dto4sso.DiscoverResponse{}, err
	}
	response := dto4sso.DiscoverResponse{Domain: domain}
	route, err := s.options.Store.GetDomainRoute(ctx, domain)
	if errors.Is(err, ErrNotFound) {
		return response, nil
	}
	if err != nil {
		return dto4sso.DiscoverResponse{}, err
	}
	config, err := s.options.Store.GetConfig(ctx, route.SpaceID)
	if errors.Is(err, ErrNotFound) {
		return response, nil
	}
	if err != nil {
		return dto4sso.DiscoverResponse{}, err
	}
	response.Configured = route.Status == const4sso.StatusActive && config.Status == const4sso.StatusActive &&
		route.ConfigVersion == config.Version && route.Issuer == config.Issuer && containsDomain(config.EmailDomains, domain)
	return response, nil
}

func (s *Service) GetConfig(ctx context.Context, actorUserID, spaceID string) (dto4sso.ConfigResponse, error) {
	if err := validateSpaceID(spaceID); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	if err := s.authorize(ctx, actorUserID, spaceID); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	config, err := s.options.Store.GetConfig(ctx, spaceID)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	return configResponse(config), nil
}

func (s *Service) SaveConfig(ctx context.Context, actorUserID string, request dto4sso.ConfigRequest) (dto4sso.ConfigResponse, error) {
	if err := validateSpaceID(request.SpaceID); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	if err := s.authorize(ctx, actorUserID, request.SpaceID); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	domain, err := NormalizeDomain(request.EmailDomain)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	issuer, err := s.normalizeIssuer(request.Issuer)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	clientID := strings.TrimSpace(request.ClientID)
	if clientID == "" {
		return dto4sso.ConfigResponse{}, fmt.Errorf("%w: client ID is required", ErrInvalidInput)
	}
	now := s.options.Now().UTC()
	config := dbo4sso.Config{
		SpaceID:         request.SpaceID,
		Protocol:        const4sso.ProtocolOIDC,
		Status:          const4sso.StatusConfigured,
		EmailDomains:    []string{domain},
		Issuer:          issuer,
		ClientID:        clientID,
		Version:         1,
		UpdatedAt:       now,
		UpdatedByUserID: actorUserID,
	}
	if strings.TrimSpace(request.LoginHost) != "" {
		loginHost, hostErr := s.normalizeLoginHost(request.LoginHost, domain)
		if hostErr != nil {
			return dto4sso.ConfigResponse{}, hostErr
		}
		config.LoginHosts = []string{loginHost}
	}
	if existing, getErr := s.options.Store.GetConfig(ctx, request.SpaceID); getErr == nil {
		config.Version = existing.Version + 1
		config.EncryptedClientSecret = existing.EncryptedClientSecret
	} else if !errors.Is(getErr, ErrNotFound) {
		return dto4sso.ConfigResponse{}, getErr
	}
	if request.ClientSecret != "" {
		config.EncryptedClientSecret, err = s.options.Cipher.Encrypt(request.SpaceID, request.ClientSecret)
		if err != nil {
			return dto4sso.ConfigResponse{}, err
		}
	}
	if config.EncryptedClientSecret == "" {
		return dto4sso.ConfigResponse{}, fmt.Errorf("%w: client secret is required", ErrInvalidInput)
	}
	if err = s.options.Store.SaveConfig(ctx, config); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	return configResponse(config), nil
}

func (s *Service) StartActivation(ctx context.Context, actorUserID, spaceID string) (dto4sso.StartResponse, error) {
	return s.StartActivationForApplication(ctx, actorUserID, spaceID, "")
}

func (s *Service) StartActivationForApplication(ctx context.Context, actorUserID, spaceID, applicationBaseURL string) (dto4sso.StartResponse, error) {
	if err := validateSpaceID(spaceID); err != nil {
		return dto4sso.StartResponse{}, err
	}
	if err := s.authorize(ctx, actorUserID, spaceID); err != nil {
		return dto4sso.StartResponse{}, err
	}
	config, err := s.options.Store.GetConfig(ctx, spaceID)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	if config.Status != const4sso.StatusConfigured && config.Status != const4sso.StatusVerificationPending {
		return dto4sso.StartResponse{}, fmt.Errorf("%w: SSO must be configured before activation", ErrInvalidInput)
	}
	if err = s.options.Trust.ValidateConfiguration(config, config.EmailDomains[0]); err != nil {
		return dto4sso.StartResponse{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	return s.start(ctx, config, const4sso.FlowKindActivation, actorUserID, config.EmailDomains[0], applicationBaseURL)
}

func (s *Service) StartLogin(ctx context.Context, email string) (dto4sso.StartResponse, error) {
	return s.StartLoginForApplication(ctx, email, "", "")
}

func (s *Service) StartLoginForApplication(ctx context.Context, email, loginHost, applicationBaseURL string) (dto4sso.StartResponse, error) {
	discovery, err := s.DiscoverForHost(ctx, email, loginHost)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	if !discovery.Configured {
		return dto4sso.StartResponse{}, ErrNotFound
	}
	route, err := s.options.Store.GetDomainRoute(ctx, discovery.Domain)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	config, err := s.options.Store.GetConfig(ctx, route.SpaceID)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	return s.start(ctx, config, const4sso.FlowKindLogin, "", discovery.Domain, applicationBaseURL)
}

func (s *Service) start(ctx context.Context, config dbo4sso.Config, kind, actorUserID, domain, applicationBaseURL string) (dto4sso.StartResponse, error) {
	applicationBaseURL, err := s.allowedApplicationBaseURL(applicationBaseURL)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	secret, err := s.options.Cipher.Decrypt(config.SpaceID, config.EncryptedClientSecret)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	client, err := s.options.OIDC.New(ctx, oidc4sso.ProviderConfig{
		Issuer: config.Issuer, ClientID: config.ClientID, ClientSecret: secret, RedirectURL: s.options.CallbackURL,
	})
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	state, err := s.options.Random()
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	nonce, err := s.options.Random()
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	browserBinding, err := s.options.Random()
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	pkce := oidc4sso.GeneratePKCEVerifier()
	now := s.options.Now().UTC()
	flow := dbo4sso.Flow{
		StateHash: hash(state), Kind: kind, SpaceID: config.SpaceID, ExpectedDomain: domain,
		ActorUserID: actorUserID, BrowserBindingHash: hash(browserBinding), Nonce: nonce, PKCEVerifier: pkce, ConfigVersion: config.Version,
		ApplicationBaseURL: applicationBaseURL, CreatedAt: now, ExpiresAt: now.Add(flowLifetime),
	}
	if err = s.options.Store.PutFlow(ctx, flow); err != nil {
		return dto4sso.StartResponse{}, err
	}
	return dto4sso.StartResponse{AuthorizationURL: client.AuthorizationURL(state, nonce, pkce), BrowserBinding: browserBinding}, nil
}

func (s *Service) CompleteCallback(ctx context.Context, state, code string) (CallbackResult, error) {
	if state == "" || code == "" {
		return CallbackResult{}, ErrInvalidFlow
	}
	flow, err := s.options.Store.ConsumeFlow(ctx, hash(state))
	if err != nil || !flow.ExpiresAt.After(s.options.Now()) {
		return CallbackResult{}, ErrInvalidFlow
	}
	config, err := s.options.Store.GetConfig(ctx, flow.SpaceID)
	if err != nil || config.Version != flow.ConfigVersion || !containsDomain(config.EmailDomains, flow.ExpectedDomain) {
		return CallbackResult{}, ErrInvalidFlow
	}
	secret, err := s.options.Cipher.Decrypt(config.SpaceID, config.EncryptedClientSecret)
	if err != nil {
		return CallbackResult{}, err
	}
	client, err := s.options.OIDC.New(ctx, oidc4sso.ProviderConfig{
		Issuer: config.Issuer, ClientID: config.ClientID, ClientSecret: secret, RedirectURL: s.options.CallbackURL,
	})
	if err != nil {
		return CallbackResult{}, err
	}
	identity, err := client.ExchangeAndVerify(ctx, code, flow.PKCEVerifier, flow.Nonce)
	if err != nil {
		return CallbackResult{}, err
	}
	if strings.TrimRight(identity.Issuer, "/") != config.Issuer || identity.Subject == "" {
		return CallbackResult{}, errors.New("verified OIDC identity does not match configured issuer")
	}
	identityDomain, err := EmailDomain(identity.Email)
	if err != nil || identityDomain != flow.ExpectedDomain {
		return CallbackResult{}, errors.New("verified OIDC identity is outside the configured email domain")
	}
	if flow.Kind == const4sso.FlowKindActivation {
		return s.completeActivation(ctx, config, flow, identity, secret)
	}
	if flow.Kind != const4sso.FlowKindLogin || config.Status != const4sso.StatusActive {
		return CallbackResult{}, ErrInvalidFlow
	}
	return s.completeLogin(ctx, config, identity, flow.ApplicationBaseURL, flow.BrowserBindingHash)
}

func (s *Service) completeActivation(ctx context.Context, config dbo4sso.Config, flow dbo4sso.Flow, identity oidc4sso.Identity, secret string) (CallbackResult, error) {
	if err := s.authorize(ctx, flow.ActorUserID, flow.SpaceID); err != nil {
		return CallbackResult{}, err
	}
	evidence, err := s.options.Trust.Verify(ctx, config, identity, flow.ExpectedDomain, secret)
	if err != nil || !evidence.EmailTrusted {
		if err == nil {
			err = errors.New("OIDC provider did not provide trusted domain evidence")
		}
		return CallbackResult{}, err
	}
	now := s.options.Now().UTC()
	config.Status = const4sso.StatusActive
	config.ProviderKind = evidence.ProviderKind
	config.TenantID = evidence.TenantID
	config.TrustEvidence = evidence.Evidence
	config.VerifiedAt = &now
	config.VerifiedByUserID = flow.ActorUserID
	route := dbo4sso.DomainRoute{
		Domain: flow.ExpectedDomain, SpaceID: config.SpaceID, Status: const4sso.StatusActive,
		Issuer: config.Issuer, ConfigVersion: config.Version, ActivatedAt: now,
	}
	var hostRoute *dbo4sso.HostRoute
	if len(config.LoginHosts) == 1 {
		hostRoute = &dbo4sso.HostRoute{
			Host: config.LoginHosts[0], Domain: flow.ExpectedDomain, SpaceID: config.SpaceID,
			Status: const4sso.StatusActive, Issuer: config.Issuer, ConfigVersion: config.Version, ActivatedAt: now,
		}
	}
	if err = s.options.Store.Activate(ctx, config, route, hostRoute); err != nil {
		return CallbackResult{}, err
	}
	return CallbackResult{
		RedirectURL: applicationURL(flow.ApplicationBaseURL, "/spaces/"+url.PathEscape(config.SpaceID)+"/settings/sso?activated=1"),
		SpaceID:     config.SpaceID, Activated: true,
	}, nil
}

func (s *Service) completeLogin(ctx context.Context, config dbo4sso.Config, identity oidc4sso.Identity, applicationBaseURL, browserBindingHash string) (CallbackResult, error) {
	if err := validateActiveIdentity(config, identity); err != nil {
		return CallbackResult{}, err
	}
	identityKey := externalIdentityKey(identity.Issuer, identity.Subject)
	linked, err := s.options.Store.GetExternalIdentity(ctx, identityKey)
	userID := linked.UserID
	if errors.Is(err, ErrNotFound) {
		userID, _, err = s.options.Users.FindByEmail(ctx, strings.ToLower(identity.Email))
		if err == nil && userID == "" {
			userID, err = s.options.Users.Create(ctx, strings.ToLower(identity.Email), identity.Name)
		}
		if err != nil {
			return CallbackResult{}, err
		}
		linked = dbo4sso.ExternalIdentity{
			Key: identityKey, Provider: const4sso.ProtocolOIDC, Issuer: identity.Issuer, Subject: identity.Subject,
			UserID: userID, SpaceIDs: []string{config.SpaceID}, EmailAtLinkTime: strings.ToLower(identity.Email), LinkedAt: s.options.Now().UTC(),
		}
		if err = s.options.Store.LinkExternalIdentity(ctx, linked); err != nil {
			return CallbackResult{}, err
		}
	} else if err != nil {
		return CallbackResult{}, err
	} else if err = s.options.Store.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{
		Key: linked.Key, Provider: linked.Provider, Issuer: linked.Issuer, Subject: linked.Subject, UserID: linked.UserID,
		SpaceIDs: []string{config.SpaceID}, EmailAtLinkTime: linked.EmailAtLinkTime, LinkedAt: linked.LinkedAt,
	}); err != nil {
		return CallbackResult{}, err
	}
	if err = s.options.SneatUsers.Ensure(ctx, userID, identity); err != nil {
		return CallbackResult{}, err
	}
	if err = s.options.Memberships.EnsureMember(ctx, userID, config.SpaceID, identity); err != nil {
		return CallbackResult{}, err
	}
	code, err := s.options.Random()
	if err != nil {
		return CallbackResult{}, err
	}
	now := s.options.Now().UTC()
	exchange := dbo4sso.Exchange{
		CodeHash: hash(code), UserID: userID, SpaceID: config.SpaceID, Issuer: identity.Issuer,
		BrowserBindingHash: browserBindingHash, CreatedAt: now, ExpiresAt: now.Add(exchangeLifetime),
	}
	if err = s.options.Store.PutExchange(ctx, exchange); err != nil {
		return CallbackResult{}, err
	}
	return CallbackResult{
		RedirectURL: applicationURL(applicationBaseURL, "/sso/callback?code="+url.QueryEscape(code)),
		UserID:      userID, SpaceID: config.SpaceID,
	}, nil
}

func (s *Service) Exchange(ctx context.Context, code, browserBinding string) (dto4sso.ExchangeResponse, error) {
	if code == "" || browserBinding == "" {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	exchange, err := s.options.Store.ConsumeExchange(ctx, hash(code))
	if err != nil || !exchange.ExpiresAt.After(s.options.Now()) {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	if subtle.ConstantTimeCompare([]byte(exchange.BrowserBindingHash), []byte(hash(browserBinding))) != 1 {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	token, err := s.options.Users.CustomToken(ctx, exchange.UserID, exchange.Issuer)
	if err != nil {
		return dto4sso.ExchangeResponse{}, err
	}
	return dto4sso.ExchangeResponse{FirebaseCustomToken: token, UserID: exchange.UserID, SpaceID: exchange.SpaceID}, nil
}

func (s *Service) authorize(ctx context.Context, userID, spaceID string) error {
	if userID == "" || spaceID == "" {
		return ErrForbidden
	}
	if err := s.options.Access.RequireAdmin(ctx, userID, spaceID); err != nil {
		return fmt.Errorf("%w: %v", ErrForbidden, err)
	}
	return nil
}

func (s *Service) normalizeIssuer(value string) (string, error) {
	parsed, err := strictAbsoluteURL(strings.TrimRight(strings.TrimSpace(value), "/"), s.options.AllowInsecureIssuer)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: issuer must be an absolute HTTPS URL", ErrInvalidInput)
	}
	return parsed.String(), nil
}

func strictAbsoluteURL(value string, allowHTTP bool) (*url.URL, error) {
	parsed, err := url.Parse(value)
	httpAllowed := allowHTTP && parsed != nil && parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname())
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Scheme != "https" && !httpAllowed {
		return nil, errors.New("absolute HTTPS URL required")
	}
	return parsed, nil
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
}

func validateActiveIdentity(config dbo4sso.Config, identity oidc4sso.Identity) error {
	if config.ProviderKind == "entra" {
		if config.TenantID == "" || !strings.EqualFold(config.TenantID, identity.TenantID) {
			return errors.New("Microsoft Entra tenant does not match activated configuration")
		}
	} else if !identity.EmailVerifiedPresent || !identity.EmailVerified {
		return errors.New("generic OIDC login requires a verified email claim")
	}
	if config.TrustEvidence == "" {
		return errors.New("active SSO configuration is missing trust evidence")
	}
	return nil
}

func configResponse(config dbo4sso.Config) dto4sso.ConfigResponse {
	return dto4sso.ConfigResponse{
		SpaceID: config.SpaceID, Protocol: config.Protocol, Status: config.Status, EmailDomains: config.EmailDomains,
		Issuer: config.Issuer, ClientID: config.ClientID, HasClientSecret: config.EncryptedClientSecret != "",
		VerifiedAt: config.VerifiedAt, VerifiedByUID: config.VerifiedByUserID, LoginHosts: config.LoginHosts,
	}
}

func (s *Service) allowedApplicationBaseURL(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return strings.TrimRight(s.options.ApplicationBaseURL, "/"), nil
	}
	parsed, err := strictAbsoluteURL(strings.TrimRight(strings.TrimSpace(value), "/"), s.options.AllowInsecureIssuer)
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: invalid application base URL", ErrInvalidInput)
	}
	baseURL := strings.TrimRight(parsed.String(), "/")
	allowed := append([]string{s.options.ApplicationBaseURL}, s.options.AllowedApplicationBaseURLs...)
	for _, pattern := range allowed {
		pattern = strings.TrimRight(strings.TrimSpace(pattern), "/")
		if baseURL == pattern || baseURLMatchesWildcard(parsed, pattern) {
			return baseURL, nil
		}
	}
	return "", fmt.Errorf("%w: application base URL is not allowed", ErrInvalidInput)
}

func baseURLMatchesWildcard(baseURL *url.URL, pattern string) bool {
	parsed, err := url.Parse(pattern)
	if err != nil || !strings.HasPrefix(parsed.Hostname(), "*.") || parsed.Scheme != baseURL.Scheme || parsed.Port() != baseURL.Port() {
		return false
	}
	suffix := strings.TrimPrefix(parsed.Hostname(), "*.")
	return baseURL.Hostname() != suffix && strings.HasSuffix(baseURL.Hostname(), "."+suffix)
}

func (s *Service) normalizeLoginHost(value, domain string) (string, error) {
	host, err := normalizeHost(value)
	if err != nil {
		return "", err
	}
	allowed := false
	for _, suffix := range s.options.AllowedLoginHostSuffixes {
		suffix = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(suffix)), ".")
		if suffix != "" && strings.HasSuffix(host, "."+suffix) {
			prefix := strings.TrimSuffix(host, "."+suffix)
			allowed = prefix == strings.Split(domain, ".")[0]
			if allowed {
				break
			}
		}
	}
	if !allowed {
		return "", fmt.Errorf("%w: login host must use an allowed Sneat-owned suffix and match the company domain label", ErrInvalidInput)
	}
	return host, nil
}

func normalizeHost(value string) (string, error) {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(value), "."))
	if host == "" || strings.ContainsAny(host, "/:@ ") || !strings.Contains(host, ".") {
		return "", fmt.Errorf("%w: invalid login host", ErrInvalidInput)
	}
	return host, nil
}

func validHostRoute(route dbo4sso.HostRoute, config dbo4sso.Config) bool {
	return route.Status == const4sso.StatusActive && config.Status == const4sso.StatusActive &&
		route.ConfigVersion == config.Version && route.Issuer == config.Issuer &&
		containsDomain(config.EmailDomains, route.Domain) && containsDomain(config.LoginHosts, route.Host)
}

func applicationURL(origin, path string) string {
	return strings.TrimRight(origin, "/") + path
}

func containsDomain(domains []string, domain string) bool {
	for _, value := range domains {
		if value == domain {
			return true
		}
	}
	return false
}

func externalIdentityKey(issuer, subject string) string { return hash(issuer + "\x00" + subject) }

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func validateSpaceID(spaceID string) error {
	if err := coretypes.ValidateSpaceID(coretypes.SpaceID(spaceID)); err != nil {
		return fmt.Errorf("%w: invalid space ID", ErrInvalidInput)
	}
	return nil
}
