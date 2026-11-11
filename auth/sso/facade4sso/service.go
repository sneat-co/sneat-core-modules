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
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dto4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/oidc4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/secret4sso"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

const (
	flowLifetime     = 10 * time.Minute
	exchangeLifetime = time.Minute
)

type Options struct {
	PaidAccess                 PaidAccessOptions
	Store                      Store
	Cipher                     secret4sso.Cipher
	OIDC                       oidc4sso.Factory
	SAML                       SAMLFactory
	Trust                      oidc4sso.TrustVerifier
	DNS                        DomainTXTResolver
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
	if err := options.PaidAccess.validate(); err != nil {
		return nil, err
	}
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
	if options.DNS == nil {
		options.DNS = net.DefaultResolver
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
		route.ConfigVersion == config.Version && route.Issuer == configProviderID(config) &&
		(route.Protocol == "" || route.Protocol == config.Protocol) && containsDomain(config.EmailDomains, domain)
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
	protocol, providerPreset, err := normalizeProvider(request.Protocol, request.ProviderPreset)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	now := s.options.Now().UTC()
	config := dbo4sso.Config{
		SpaceID:         request.SpaceID,
		Protocol:        protocol,
		ProviderPreset:  providerPreset,
		Status:          const4sso.StatusConfigured,
		EmailDomains:    []string{domain},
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
		if existing.EmailDomains[0] == domain {
			config.DomainVerification = existing.DomainVerification
		}
		if protocol == const4sso.ProtocolOIDC && existing.Protocol == protocol {
			config.EncryptedClientSecret = existing.EncryptedClientSecret
		}
		if protocol == const4sso.ProtocolSAML && existing.Protocol == protocol {
			config.SAMLIDPMetadataXML = existing.SAMLIDPMetadataXML
			config.SAMLIDPEntityID = existing.SAMLIDPEntityID
		}
	} else if !errors.Is(getErr, ErrNotFound) {
		return dto4sso.ConfigResponse{}, getErr
	}
	if config.DomainVerification == nil {
		config.DomainVerification, err = s.newDomainChallenge(domain, now)
		if err != nil {
			return dto4sso.ConfigResponse{}, err
		}
	}
	switch protocol {
	case const4sso.ProtocolOIDC:
		config.Issuer, err = s.normalizeIssuer(request.Issuer)
		if err != nil {
			return dto4sso.ConfigResponse{}, err
		}
		config.ClientID = strings.TrimSpace(request.ClientID)
		if config.ClientID == "" {
			return dto4sso.ConfigResponse{}, fmt.Errorf("%w: client ID is required", ErrInvalidInput)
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
	case const4sso.ProtocolSAML:
		if s.options.SAML == nil {
			return dto4sso.ConfigResponse{}, fmt.Errorf("%w: SAML is not configured on this server", ErrInvalidInput)
		}
		if replacement := strings.TrimSpace(request.SAMLIDPMetadataXML); replacement != "" {
			config.SAMLIDPMetadataXML = replacement
			config.SAMLIDPEntityID, err = s.options.SAML.ValidateMetadata(config.SAMLIDPMetadataXML)
			if err != nil {
				return dto4sso.ConfigResponse{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
			}
		}
		if config.SAMLIDPMetadataXML == "" || config.SAMLIDPEntityID == "" {
			return dto4sso.ConfigResponse{}, fmt.Errorf("%w: SAML IdP metadata is required", ErrInvalidInput)
		}
	}
	if err = s.options.Store.SaveConfig(ctx, config); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	s.audit(ctx, config, "config_saved", "success", actorUserID, "")
	return configResponse(config), nil
}

func (s *Service) PrepareDomain(ctx context.Context, actorUserID string, request dto4sso.DomainChallengeRequest) (dto4sso.ConfigResponse, error) {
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
	protocol, providerPreset, err := normalizeProvider(request.Protocol, request.ProviderPreset)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	now := s.options.Now().UTC()
	config := dbo4sso.Config{
		SpaceID: request.SpaceID, Protocol: protocol, ProviderPreset: providerPreset,
		Status: const4sso.StatusDraft, EmailDomains: []string{domain}, Version: 1,
		UpdatedAt: now, UpdatedByUserID: actorUserID,
	}
	if existing, getErr := s.options.Store.GetConfig(ctx, request.SpaceID); getErr == nil {
		if existing.EmailDomains[0] == domain && existing.Protocol == protocol && existing.ProviderPreset == providerPreset && existing.DomainVerification != nil {
			return configResponse(existing), nil
		}
		config.Version = existing.Version + 1
	} else if !errors.Is(getErr, ErrNotFound) {
		return dto4sso.ConfigResponse{}, getErr
	}
	config.DomainVerification, err = s.newDomainChallenge(domain, now)
	if err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	if err = s.options.Store.SaveConfig(ctx, config); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	s.audit(ctx, config, "domain_challenge_created", "success", actorUserID, "")
	return configResponse(config), nil
}

func (s *Service) VerifyDomain(ctx context.Context, actorUserID, spaceID string) (dto4sso.ConfigResponse, error) {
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
	domain := config.EmailDomains[0]
	if config.DomainVerification == nil || !config.DomainVerification.ValidFor(domain) {
		return dto4sso.ConfigResponse{}, fmt.Errorf("%w: create a DNS challenge first", ErrInvalidInput)
	}
	values, err := s.options.DNS.LookupTXT(ctx, config.DomainVerification.RecordName)
	if err != nil || !slices.Contains(values, config.DomainVerification.RecordValue) {
		s.audit(ctx, config, "domain_verification", "failed", actorUserID, "")
		return dto4sso.ConfigResponse{}, fmt.Errorf("%w: expected DNS TXT record was not found", ErrInvalidInput)
	}
	now := s.options.Now().UTC()
	config.DomainVerification.VerifiedAt = &now
	config.DomainVerification.VerifiedByUserID = actorUserID
	config.Version++
	config.UpdatedAt = now
	config.UpdatedByUserID = actorUserID
	if err = s.options.Store.SaveConfig(ctx, config); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	s.audit(ctx, config, "domain_verification", "success", actorUserID, "")
	return configResponse(config), nil
}

func (s *Service) Disable(ctx context.Context, actorUserID, spaceID string) (dto4sso.ConfigResponse, error) {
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
	if config.Status == const4sso.StatusDisabled {
		return configResponse(config), nil
	}
	now := s.options.Now().UTC()
	config.Status = const4sso.StatusDisabled
	config.DisabledAt = &now
	config.DisabledByUserID = actorUserID
	config.Version++
	config.UpdatedAt = now
	config.UpdatedByUserID = actorUserID
	if err = s.options.Store.SaveConfig(ctx, config); err != nil {
		return dto4sso.ConfigResponse{}, err
	}
	s.audit(ctx, config, "config_disabled", "success", actorUserID, "")
	return configResponse(config), nil
}

func (s *Service) Delete(ctx context.Context, actorUserID, spaceID string) error {
	if err := validateSpaceID(spaceID); err != nil {
		return err
	}
	if err := s.authorize(ctx, actorUserID, spaceID); err != nil {
		return err
	}
	config, err := s.options.Store.GetConfig(ctx, spaceID)
	if err != nil {
		return err
	}
	if err = s.options.Store.DeleteConfig(ctx, spaceID, config.Version); err != nil {
		return err
	}
	s.audit(ctx, config, "config_deleted", "success", actorUserID, "")
	return nil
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
	if config.Status != const4sso.StatusConfigured && config.Status != const4sso.StatusVerificationPending && config.Status != const4sso.StatusDisabled {
		return dto4sso.StartResponse{}, fmt.Errorf("%w: SSO must be configured before activation", ErrInvalidInput)
	}
	switch config.Protocol {
	case const4sso.ProtocolOIDC:
		if err = s.options.Trust.ValidateConfiguration(config, config.EmailDomains[0]); err != nil {
			return dto4sso.StartResponse{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
	case const4sso.ProtocolSAML:
		if s.options.SAML == nil || !domainVerified(config) {
			return dto4sso.StartResponse{}, fmt.Errorf("%w: verify the email domain by DNS before activating SAML", ErrInvalidInput)
		}
	default:
		return dto4sso.StartResponse{}, ErrInvalidInput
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
	if kind == const4sso.FlowKindLogin && config.Status != const4sso.StatusActive {
		return dto4sso.StartResponse{}, ErrInvalidFlow
	}
	if err := s.requireCurrentAccess(ctx, config); err != nil {
		return dto4sso.StartResponse{}, err
	}
	applicationBaseURL, err := s.allowedApplicationBaseURL(applicationBaseURL)
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	state, err := s.options.Random()
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	browserBinding, err := s.options.Random()
	if err != nil {
		return dto4sso.StartResponse{}, err
	}
	now := s.options.Now().UTC()
	flow := dbo4sso.Flow{
		StateHash: hash(state), Kind: kind, Protocol: config.Protocol, SpaceID: config.SpaceID, ExpectedDomain: domain,
		ActorUserID: actorUserID, BrowserBindingHash: hash(browserBinding), ConfigVersion: config.Version,
		ApplicationBaseURL: applicationBaseURL, CreatedAt: now, ExpiresAt: now.Add(flowLifetime),
	}
	var authorizationURL string
	switch config.Protocol {
	case const4sso.ProtocolOIDC:
		secret, decryptErr := s.options.Cipher.Decrypt(config.SpaceID, config.EncryptedClientSecret)
		if decryptErr != nil {
			return dto4sso.StartResponse{}, decryptErr
		}
		client, clientErr := s.options.OIDC.New(ctx, oidc4sso.ProviderConfig{
			Issuer: config.Issuer, ClientID: config.ClientID, ClientSecret: secret, RedirectURL: s.options.CallbackURL,
		})
		if clientErr != nil {
			return dto4sso.StartResponse{}, clientErr
		}
		flow.Nonce, err = s.options.Random()
		if err != nil {
			return dto4sso.StartResponse{}, err
		}
		flow.PKCEVerifier = oidc4sso.GeneratePKCEVerifier()
		authorizationURL = client.AuthorizationURL(state, flow.Nonce, flow.PKCEVerifier)
	case const4sso.ProtocolSAML:
		if s.options.SAML == nil {
			return dto4sso.StartResponse{}, errors.New("SAML is not configured")
		}
		client, clientErr := s.options.SAML.New(saml4sso.ProviderConfig{IDPMetadataXML: config.SAMLIDPMetadataXML})
		if clientErr != nil {
			return dto4sso.StartResponse{}, clientErr
		}
		authorizationURL, flow.ProviderRequestID, err = client.AuthorizationURL(state)
		if err != nil {
			return dto4sso.StartResponse{}, err
		}
	default:
		return dto4sso.StartResponse{}, ErrInvalidInput
	}
	if err = s.options.Store.PutFlow(ctx, flow); err != nil {
		return dto4sso.StartResponse{}, err
	}
	if kind == const4sso.FlowKindActivation {
		s.audit(ctx, config, "activation_started", "success", actorUserID, "")
	}
	return dto4sso.StartResponse{AuthorizationURL: authorizationURL, BrowserBinding: browserBinding}, nil
}

func (s *Service) CompleteCallback(ctx context.Context, state, code string) (CallbackResult, error) {
	if state == "" || code == "" {
		return CallbackResult{}, ErrInvalidFlow
	}
	flow, config, err := s.consumeFlow(ctx, state, const4sso.ProtocolOIDC)
	if err != nil {
		return CallbackResult{}, err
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
		evidence, trustErr := s.options.Trust.Verify(ctx, config, identity, flow.ExpectedDomain, secret)
		if trustErr != nil || !evidence.EmailTrusted {
			if trustErr == nil {
				trustErr = errors.New("OIDC provider did not provide trusted domain evidence")
			}
			s.audit(ctx, config, "activation_completed", "failed", flow.ActorUserID, "")
			return CallbackResult{}, trustErr
		}
		return s.completeActivation(ctx, config, flow, Identity{
			Protocol: const4sso.ProtocolOIDC, Issuer: identity.Issuer, Subject: identity.Subject,
			Email: identity.Email, Name: identity.Name,
		}, evidence)
	}
	if flow.Kind != const4sso.FlowKindLogin || config.Status != const4sso.StatusActive {
		return CallbackResult{}, ErrInvalidFlow
	}
	if err = validateActiveIdentity(config, identity); err != nil {
		return CallbackResult{}, err
	}
	return s.completeLogin(ctx, config, Identity{
		Protocol: const4sso.ProtocolOIDC, Issuer: identity.Issuer, Subject: identity.Subject,
		Email: identity.Email, Name: identity.Name,
	}, flow.ApplicationBaseURL, flow.BrowserBindingHash)
}

func (s *Service) CompleteSAMLCallback(ctx context.Context, request *http.Request) (CallbackResult, error) {
	if s.options.SAML == nil {
		return CallbackResult{}, ErrInvalidFlow
	}
	if err := request.ParseForm(); err != nil {
		return CallbackResult{}, ErrInvalidFlow
	}
	state := request.PostForm.Get("RelayState")
	flow, config, err := s.consumeFlow(ctx, state, const4sso.ProtocolSAML)
	if err != nil {
		return CallbackResult{}, err
	}
	client, err := s.options.SAML.New(saml4sso.ProviderConfig{IDPMetadataXML: config.SAMLIDPMetadataXML})
	if err != nil {
		return CallbackResult{}, err
	}
	samlIdentity, err := client.VerifyResponse(request, flow.ProviderRequestID)
	if err != nil || samlIdentity.Issuer != config.SAMLIDPEntityID || samlIdentity.Subject == "" {
		s.audit(ctx, config, "saml_assertion", "failed", flow.ActorUserID, "")
		return CallbackResult{}, errors.New("SAML assertion validation failed")
	}
	identityDomain, err := EmailDomain(samlIdentity.Email)
	if err != nil || identityDomain != flow.ExpectedDomain || !domainVerified(config) {
		return CallbackResult{}, errors.New("verified SAML identity is outside the DNS-verified email domain")
	}
	identity := Identity{
		Protocol: const4sso.ProtocolSAML, Issuer: samlIdentity.Issuer, Subject: samlIdentity.Subject,
		Email: samlIdentity.Email, Name: samlIdentity.Name,
	}
	if flow.Kind == const4sso.FlowKindActivation {
		return s.completeActivation(ctx, config, flow, identity, oidc4sso.TrustEvidence{
			ProviderKind: "saml", Evidence: "dns_txt_and_signed_saml_assertion", EmailTrusted: true,
		})
	}
	if flow.Kind != const4sso.FlowKindLogin || config.Status != const4sso.StatusActive || config.TrustEvidence == "" {
		return CallbackResult{}, ErrInvalidFlow
	}
	return s.completeLogin(ctx, config, identity, flow.ApplicationBaseURL, flow.BrowserBindingHash)
}

func (s *Service) consumeFlow(ctx context.Context, state, protocol string) (dbo4sso.Flow, dbo4sso.Config, error) {
	if state == "" {
		return dbo4sso.Flow{}, dbo4sso.Config{}, ErrInvalidFlow
	}
	flow, err := s.options.Store.ConsumeFlow(ctx, hash(state))
	if err != nil || !flow.ExpiresAt.After(s.options.Now()) || flow.Protocol != protocol {
		return dbo4sso.Flow{}, dbo4sso.Config{}, ErrInvalidFlow
	}
	config, err := s.options.Store.GetConfig(ctx, flow.SpaceID)
	if err != nil || config.Version != flow.ConfigVersion || config.Protocol != protocol || !containsDomain(config.EmailDomains, flow.ExpectedDomain) {
		return dbo4sso.Flow{}, dbo4sso.Config{}, ErrInvalidFlow
	}
	if err = s.requireCurrentAccess(ctx, config); err != nil {
		return dbo4sso.Flow{}, dbo4sso.Config{}, err
	}
	return flow, config, nil
}

func (s *Service) SAMLMetadata() ([]byte, error) {
	if s.options.SAML == nil {
		return nil, ErrNotFound
	}
	return s.options.SAML.Metadata()
}

func (s *Service) completeActivation(ctx context.Context, config dbo4sso.Config, flow dbo4sso.Flow, identity Identity, evidence oidc4sso.TrustEvidence) (CallbackResult, error) {
	if err := s.authorize(ctx, flow.ActorUserID, flow.SpaceID); err != nil {
		return CallbackResult{}, err
	}
	if err := s.requireCurrentAccess(ctx, config); err != nil {
		return CallbackResult{}, err
	}
	now := s.options.Now().UTC()
	config.Status = const4sso.StatusActive
	config.ProviderKind = evidence.ProviderKind
	config.TenantID = evidence.TenantID
	config.TrustEvidence = evidence.Evidence
	config.VerifiedAt = &now
	config.VerifiedByUserID = flow.ActorUserID
	config.DisabledAt = nil
	config.DisabledByUserID = ""
	providerID := configProviderID(config)
	route := dbo4sso.DomainRoute{
		Domain: flow.ExpectedDomain, SpaceID: config.SpaceID, Status: const4sso.StatusActive,
		Issuer: providerID, Protocol: config.Protocol, ConfigVersion: config.Version, ActivatedAt: now,
	}
	var hostRoute *dbo4sso.HostRoute
	if len(config.LoginHosts) == 1 {
		hostRoute = &dbo4sso.HostRoute{
			Host: config.LoginHosts[0], Domain: flow.ExpectedDomain, SpaceID: config.SpaceID,
			Status: const4sso.StatusActive, Issuer: providerID, Protocol: config.Protocol, ConfigVersion: config.Version, ActivatedAt: now,
		}
	}
	if err := s.options.Store.Activate(ctx, config, route, hostRoute); err != nil {
		return CallbackResult{}, err
	}
	s.audit(ctx, config, "activation_completed", "success", flow.ActorUserID, "")
	if err := s.requireCurrentAccess(ctx, config); err != nil {
		return CallbackResult{}, err
	}
	return CallbackResult{
		RedirectURL: applicationURL(flow.ApplicationBaseURL, "/spaces/"+url.PathEscape(config.SpaceID)+"/settings/sso?activated=1"),
		SpaceID:     config.SpaceID, Activated: true,
	}, nil
}

func (s *Service) completeLogin(ctx context.Context, config dbo4sso.Config, identity Identity, applicationBaseURL, browserBindingHash string) (CallbackResult, error) {
	if err := s.requireCurrentAccess(ctx, config); err != nil {
		return CallbackResult{}, err
	}
	identityKey := externalIdentityKey(identity.Protocol, identity.Issuer, identity.Subject)
	linked, err := s.options.Store.GetExternalIdentity(ctx, identityKey)
	if errors.Is(err, ErrNotFound) && identity.Protocol == const4sso.ProtocolOIDC {
		// Read the pre-protocol-key MVP shape so an early deployment upgrades
		// without duplicating users; successful login writes the new key below.
		linked, err = s.options.Store.GetExternalIdentity(ctx, legacyExternalIdentityKey(identity.Issuer, identity.Subject))
	}
	var userID string
	if errors.Is(err, ErrNotFound) {
		userID, _, err = s.options.Users.FindByEmail(ctx, strings.ToLower(identity.Email))
		if err != nil {
			return CallbackResult{}, err
		}
		if userID != "" {
			if err = accountguard.CheckRequiredUID(userID); err != nil {
				return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
			}
		} else {
			userID, err = s.options.Users.Create(ctx, strings.ToLower(identity.Email), identity.Name)
			if err != nil {
				return CallbackResult{}, err
			}
			if err = accountguard.CheckRequiredUID(userID); err != nil {
				return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
			}
		}
		linked = dbo4sso.ExternalIdentity{
			Key: identityKey, Provider: identity.Protocol, Issuer: identity.Issuer, Subject: identity.Subject,
			UserID: userID, SpaceIDs: []string{config.SpaceID}, EmailAtLinkTime: strings.ToLower(identity.Email), LinkedAt: s.options.Now().UTC(),
		}
		if err = s.options.Store.LinkExternalIdentity(ctx, linked); err != nil {
			if errors.Is(err, sneatauth.ErrReservedExternalUID) || errors.Is(err, sneatauth.ErrInvalidExternalUID) {
				return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
			}
			return CallbackResult{}, err
		}
	} else if err != nil {
		return CallbackResult{}, err
	} else {
		if err = accountguard.CheckRequiredUID(linked.UserID); err != nil {
			return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
		}
		userID = linked.UserID
		if err = s.options.Store.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{
			Key: identityKey, Provider: identity.Protocol, Issuer: identity.Issuer, Subject: identity.Subject, UserID: linked.UserID,
			SpaceIDs: []string{config.SpaceID}, EmailAtLinkTime: linked.EmailAtLinkTime, LinkedAt: linked.LinkedAt,
		}); err != nil {
			if errors.Is(err, sneatauth.ErrReservedExternalUID) || errors.Is(err, sneatauth.ErrInvalidExternalUID) {
				return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
			}
			return CallbackResult{}, err
		}
	}
	if err = accountguard.CheckRequiredUID(userID); err != nil {
		return CallbackResult{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
	}
	if err = s.options.SneatUsers.Ensure(ctx, userID, identity); err != nil {
		return CallbackResult{}, err
	}
	if err = s.options.Memberships.EnsureMember(ctx, userID, config.SpaceID, identity); err != nil {
		return CallbackResult{}, err
	}
	// External provisioning can finish after paid service expires. Its idempotent
	// records remain, but no new sign-in code is issued without a fresh check.
	if err = s.requireCurrentAccess(ctx, config); err != nil {
		return CallbackResult{}, err
	}
	code, err := s.options.Random()
	if err != nil {
		return CallbackResult{}, err
	}
	now := s.options.Now().UTC()
	exchange := dbo4sso.Exchange{
		CodeHash: hash(code), UserID: userID, SpaceID: config.SpaceID, Issuer: identity.Issuer, Protocol: identity.Protocol,
		ConfigVersion:      config.Version,
		BrowserBindingHash: browserBindingHash, CreatedAt: now, ExpiresAt: now.Add(exchangeLifetime),
	}
	if err = s.options.Store.PutExchange(ctx, exchange); err != nil {
		return CallbackResult{}, err
	}
	s.audit(ctx, config, "login_completed", "success", "", userID)
	if err = s.requireCurrentAccess(ctx, config); err != nil {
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
	if err != nil {
		if errors.Is(err, sneatauth.ErrReservedExternalUID) || errors.Is(err, sneatauth.ErrInvalidExternalUID) {
			return dto4sso.ExchangeResponse{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
		}
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	if !exchange.ExpiresAt.After(s.options.Now()) {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	if err = accountguard.CheckRequiredUID(exchange.UserID); err != nil {
		return dto4sso.ExchangeResponse{}, fmt.Errorf("%w: %w", ErrInvalidFlow, err)
	}
	if subtle.ConstantTimeCompare([]byte(exchange.BrowserBindingHash), []byte(hash(browserBinding))) != 1 {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	config, err := s.options.Store.GetConfig(ctx, exchange.SpaceID)
	providerID := exchange.Issuer
	if exchange.Protocol == const4sso.ProtocolOIDC {
		providerID = strings.TrimRight(providerID, "/")
	}
	if err != nil || config.Status != const4sso.StatusActive || config.Protocol != exchange.Protocol ||
		configProviderID(config) != providerID || exchange.ConfigVersion != 0 && config.Version != exchange.ConfigVersion {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	// Pre-field exchanges may finish in unarmed hosts during an upgrade. A paid
	// host requires the version binding before minting a service token.
	if exchange.ConfigVersion == 0 && s.options.PaidAccess.Enforcement == PaidAccessRequired {
		return dto4sso.ExchangeResponse{}, ErrInvalidFlow
	}
	if err = s.requireCurrentAccess(ctx, config); err != nil {
		return dto4sso.ExchangeResponse{}, err
	}
	token, err := s.options.Users.CustomToken(ctx, exchange.UserID, exchange.Issuer)
	if err != nil {
		return dto4sso.ExchangeResponse{}, err
	}
	// Minting can cross paid end or race an administrator's disable. Discard the
	// token unless access is still proved after the external mint completes.
	if err = s.requireCurrentAccess(ctx, config); err != nil {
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
			return errors.New("microsoft Entra tenant does not match activated configuration")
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
	response := dto4sso.ConfigResponse{
		SpaceID: config.SpaceID, Protocol: config.Protocol, Status: config.Status, EmailDomains: config.EmailDomains,
		ProviderPreset: config.ProviderPreset,
		Issuer:         config.Issuer, ClientID: config.ClientID, HasClientSecret: config.EncryptedClientSecret != "",
		VerifiedAt: config.VerifiedAt, VerifiedByUID: config.VerifiedByUserID, LoginHosts: config.LoginHosts,
		SAMLIDPEntityID: config.SAMLIDPEntityID, HasSAMLMetadata: config.SAMLIDPMetadataXML != "", DisabledAt: config.DisabledAt,
	}
	if config.DomainVerification != nil {
		response.DomainVerification = &dto4sso.DomainVerificationResponse{
			RecordName: config.DomainVerification.RecordName, RecordValue: config.DomainVerification.RecordValue,
			VerifiedAt: config.DomainVerification.VerifiedAt,
		}
	}
	return response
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
		route.ConfigVersion == config.Version && route.Issuer == configProviderID(config) &&
		(route.Protocol == "" || route.Protocol == config.Protocol) &&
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

func externalIdentityKey(protocol, issuer, subject string) string {
	return hash(protocol + "\x00" + issuer + "\x00" + subject)
}

func legacyExternalIdentityKey(issuer, subject string) string { return hash(issuer + "\x00" + subject) }

func configProviderID(config dbo4sso.Config) string {
	if config.Protocol == const4sso.ProtocolSAML {
		return config.SAMLIDPEntityID
	}
	return config.Issuer
}

func domainVerified(config dbo4sso.Config) bool {
	return len(config.EmailDomains) == 1 && config.DomainVerification.IsVerifiedFor(config.EmailDomains[0])
}

func normalizeProvider(protocol, preset string) (string, string, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		protocol = const4sso.ProtocolOIDC
	}
	preset = strings.ToLower(strings.TrimSpace(preset))
	if preset == "" {
		if protocol == const4sso.ProtocolSAML {
			preset = const4sso.ProviderGenericSAML
		} else {
			preset = const4sso.ProviderGenericOIDC
		}
	}
	if protocol == const4sso.ProtocolOIDC && !slices.Contains([]string{
		const4sso.ProviderEntra, const4sso.ProviderOkta, const4sso.ProviderKeycloak, const4sso.ProviderGenericOIDC,
	}, preset) {
		return "", "", fmt.Errorf("%w: invalid OIDC provider preset", ErrInvalidInput)
	}
	if protocol == const4sso.ProtocolSAML && preset != const4sso.ProviderGenericSAML {
		return "", "", fmt.Errorf("%w: invalid SAML provider preset", ErrInvalidInput)
	}
	if protocol != const4sso.ProtocolOIDC && protocol != const4sso.ProtocolSAML {
		return "", "", fmt.Errorf("%w: unsupported SSO protocol", ErrInvalidInput)
	}
	return protocol, preset, nil
}

func (s *Service) newDomainChallenge(domain string, now time.Time) (*dbo4sso.DomainVerification, error) {
	token, err := s.options.Random()
	if err != nil {
		return nil, err
	}
	return &dbo4sso.DomainVerification{
		RecordName: "_sneat-sso." + domain, RecordValue: "sneat-domain-verification=" + token, RequestedAt: now,
	}, nil
}

func (s *Service) audit(ctx context.Context, config dbo4sso.Config, eventType, outcome, actorUserID, userID string) {
	id, err := s.options.Random()
	if err != nil {
		slog.WarnContext(ctx, "failed to allocate enterprise SSO audit event", "eventType", eventType)
		return
	}
	if err = s.options.Store.AppendAudit(ctx, dbo4sso.AuditEvent{
		ID: id, SpaceID: config.SpaceID, Type: eventType, Outcome: outcome,
		ActorUserID: actorUserID, UserID: userID, Protocol: config.Protocol,
		Domain: config.EmailDomains[0], CreatedAt: s.options.Now().UTC(),
	}); err != nil {
		// Authentication remains available during an audit sink outage. Emit
		// only non-sensitive routing data so operations can alert and recover.
		slog.WarnContext(ctx, "failed to persist enterprise SSO audit event", "eventType", eventType, "spaceID", config.SpaceID)
	}
}

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

var randRead = rand.Read

func randomToken() (string, error) {
	value := make([]byte, 32)
	if _, err := randRead(value); err != nil {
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
