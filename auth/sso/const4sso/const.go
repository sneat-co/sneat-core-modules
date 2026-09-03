// Copyright 2026 Sneat.app

package const4sso

const (
	ExtensionID = "sso"

	ProtocolOIDC = "oidc"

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
)
