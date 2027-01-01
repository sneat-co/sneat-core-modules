// Copyright 2026 Sneat.app

package facade4sso

import (
	"context"
	"net/http"

	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/saml4sso"
)

type Store interface {
	GetConfig(ctx context.Context, spaceID string) (dbo4sso.Config, error)
	SaveConfig(ctx context.Context, config dbo4sso.Config) error
	DeleteConfig(ctx context.Context, spaceID string, expectedVersion int) error
	GetDomainRoute(ctx context.Context, domain string) (dbo4sso.DomainRoute, error)
	GetHostRoute(ctx context.Context, host string) (dbo4sso.HostRoute, error)
	PutFlow(ctx context.Context, flow dbo4sso.Flow) error
	ConsumeFlow(ctx context.Context, stateHash string) (dbo4sso.Flow, error)
	Activate(ctx context.Context, config dbo4sso.Config, route dbo4sso.DomainRoute, hostRoute *dbo4sso.HostRoute) error
	GetExternalIdentity(ctx context.Context, key string) (dbo4sso.ExternalIdentity, error)
	LinkExternalIdentity(ctx context.Context, identity dbo4sso.ExternalIdentity) error
	PutExchange(ctx context.Context, exchange dbo4sso.Exchange) error
	ConsumeExchange(ctx context.Context, codeHash string) (dbo4sso.Exchange, error)
	AppendAudit(ctx context.Context, event dbo4sso.AuditEvent) error
}

type SpaceAccess interface {
	RequireAdmin(ctx context.Context, userID, spaceID string) error
}

// UserDirectory resolves the account a company identity is linked to.
// FindByEmail and Create fail with ErrAccountEmailUnconfirmed if an existing
// account's own email is not confirmed, and with another error if the account
// cannot be used for another reason, such as being disabled.
type UserDirectory interface {
	FindByEmail(ctx context.Context, email string) (userID string, found bool, err error)
	Create(ctx context.Context, email, name string) (userID string, err error)
	CustomToken(ctx context.Context, userID, issuer string) (string, error)
}

type SneatUsers interface {
	Ensure(ctx context.Context, userID string, identity Identity) error
}

type Memberships interface {
	EnsureMember(ctx context.Context, userID, spaceID string, identity Identity) error
}

type Identity struct {
	Protocol string
	Issuer   string
	Subject  string
	Email    string
	Name     string
}

type DomainTXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type SAMLFactory interface {
	ValidateMetadata(metadataXML string) (entityID string, err error)
	New(config saml4sso.ProviderConfig) (saml4sso.Client, error)
	Metadata() ([]byte, error)
}

type Authenticator interface {
	Authenticate(r *http.Request) (userID string, err error)
}
