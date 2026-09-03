// Copyright 2026 Sneat.app

package const4sso

const (
	ExtensionID = "sso"

	ProtocolOIDC = "oidc"
	ProtocolSAML = "saml"

	ProviderEntra       = "entra"
	ProviderOkta        = "okta"
	ProviderKeycloak    = "keycloak"
	ProviderGenericOIDC = "generic_oidc"
	ProviderGenericSAML = "generic_saml"

	StatusDraft               = "draft"
	StatusConfigured          = "configured"
	StatusVerificationPending = "verification_pending"
	StatusActive              = "active"
	StatusDisabled            = "disabled"

	FlowKindActivation = "activation"
	FlowKindLogin      = "login"

	DomainCollection   = "sso-domains"
	HostCollection     = "sso-hosts"
	IdentityCollection = "sso-identities"
	FlowCollection     = "sso-flows"
	ExchangeCollection = "sso-exchanges"
	AuditCollection    = "sso-audit"
)
