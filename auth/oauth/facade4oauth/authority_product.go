// Copyright 2026 Sneat.app

package facade4oauth

import (
	"context"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

type authorityStoreMode interface {
	ProductAuthorityRealm() string
	ProductAuthorityFirebaseProject() string
}

// NewAuthorityProductService is the reserved two-client mode used by the
// auth-owned bundle. It cannot register routes or accept an ordinary store.
// Client IDs/audiences and scope policies are compiled, never caller supplied.
func NewAuthorityProductService(store ProductStore, config ProductConfig) (*Service, error) {
	if nilProductDependency(store) || len(config.Clients) != 0 {
		return nil, ErrInvalidClient
	}
	mode, ok := store.(authorityStoreMode)
	if !ok || mode.ProductAuthorityRealm() != config.PublicOrigin+sneatauth.ProductDelegationPath || mode.ProductAuthorityFirebaseProject() != config.FirebaseProject {
		return nil, ErrInvalidClient
	}
	legacy := DefaultClients()
	cli, web := legacy[const4oauth.ClientIDDataTugCLI], legacy[const4oauth.ClientIDDataTugWeb]
	cli.ID, cli.Audience = const4oauth.ClientIDDataTugAuthorityCLI, const4oauth.ClientIDDataTugAuthorityCLI
	web.ID, web.Audience = const4oauth.ClientIDDataTugAuthorityWeb, const4oauth.ClientIDDataTugAuthorityWeb
	cli.DefaultScopes = []string{"openid", "profile", "datatug:projects:read"}
	web.DefaultScopes = append([]string(nil), cli.DefaultScopes...)
	config.Clients = map[string]ClientPolicy{cli.ID: cli, web.ID: web}
	return newProductService(store, noBrowserAuthority{}, config, true)
}

// ProductAuthorityRealm is a wiring fence only. Actual eligibility requires
// the bound store's current source/binding join on every admission/read.
func (s *Service) ProductAuthorityRealm() string {
	if s == nil || s.product == nil {
		return ""
	}
	return s.product.authorityRealm
}

type noBrowserAuthority struct{}

func (noBrowserAuthority) VerifyIDToken(context.Context, string) (VerifiedIdentity, error) {
	return VerifiedIdentity{}, ErrInvalidGrant
}
