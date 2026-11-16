// Copyright 2026 Sneat.app

package facade4oauth

import (
	"context"
	"encoding/base64"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

type authorityModeStoreStub struct {
	*productStoreStub
	realm, project string
}

func (s authorityModeStoreStub) ProductAuthorityRealm() string           { return s.realm }
func (s authorityModeStoreStub) ProductAuthorityFirebaseProject() string { return s.project }

func TestAuthorityProductRegistryCannotEnterOrdinaryModes(t *testing.T) {
	ordinary, store, _ := productServiceFixture(t)
	for _, reserved := range []string{const4oauth.ClientIDDataTugAuthorityCLI, const4oauth.ClientIDDataTugAuthorityWeb} {
		for _, field := range []string{"map key", "policy ID", "audience"} {
			t.Run(reserved+"/"+field, func(t *testing.T) {
				cfg := ordinary.config
				cfg.Clients = DefaultClients()
				policy := cfg.Clients[const4oauth.ClientIDDataTugCLI]
				key := const4oauth.ClientIDDataTugCLI
				switch field {
				case "map key":
					key = reserved
				case "policy ID":
					policy.ID = reserved
				case "audience":
					policy.Audience = reserved
				}
				cfg.Clients[key] = policy
				_, err := NewService(store, noFirebaseIssuer{}, noBrowserAuthority{}, cfg)
				require.ErrorIs(t, err, ErrInvalidClient)
				_, err = NewProductService(store, productFactsVerifier{}, ProductConfig{Config: cfg, FirebaseProject: ordinary.product.project})
				require.ErrorIs(t, err, ErrInvalidClient)
			})
		}
	}
	// Mutating a retained configuration map cannot inject a reserved client
	// after validation, even for the old Firebase bootstrap service.
	cfg := ordinary.config
	cfg.Clients = DefaultClients()
	legacy, err := NewService(store, noFirebaseIssuer{}, noBrowserAuthority{}, cfg)
	require.NoError(t, err)
	policy := cfg.Clients[const4oauth.ClientIDDataTugCLI]
	policy.ID, policy.Audience = const4oauth.ClientIDDataTugAuthorityCLI, const4oauth.ClientIDDataTugAuthorityCLI
	cfg.Clients[policy.ID] = policy
	_, err = legacy.StartDevice(context.Background(), DeviceStartRequest{ClientID: policy.ID})
	require.ErrorIs(t, err, ErrInvalidClient)
}

func TestAuthorityProductConstructorHasClosedModeAndNoStringNativeAdmission(t *testing.T) {
	ordinary, store, _ := productServiceFixture(t)
	config := ProductConfig{Config: ordinary.config, FirebaseProject: ordinary.product.project}
	config.Clients = nil
	bound := authorityModeStoreStub{productStoreStub: store, realm: ordinary.ProductIssuer(), project: ordinary.ProductFirebaseProject()}
	service, err := NewAuthorityProductService(bound, config)
	require.NoError(t, err)
	require.Equal(t, bound.realm, service.ProductAuthorityRealm())
	require.Len(t, service.config.Clients, 2)
	for key, policy := range service.config.Clients {
		require.True(t, const4oauth.IsAuthorityClientIdentifier(key))
		require.Equal(t, key, policy.ID)
		require.Equal(t, key, policy.Audience)
		require.Equal(t, "datatug", policy.Product)
	}
	_, err = service.AuthenticateBrowser(context.Background(), "owned.fixture.token")
	require.ErrorIs(t, err, ErrInvalidGrant)
	_, err = NewService(bound, noFirebaseIssuer{}, noBrowserAuthority{}, config.Config)
	require.ErrorIs(t, err, ErrInvalidClient)
	_, err = NewProductService(bound, productFactsVerifier{}, config)
	require.ErrorIs(t, err, ErrInvalidClient)
	for _, bad := range []ProductStore{nil, store, authorityModeStoreStub{productStoreStub: store, realm: "https://other.example" + sneatauth.ProductDelegationPath, project: bound.project}, authorityModeStoreStub{productStoreStub: store, realm: bound.realm, project: "other-project"}} {
		_, err = NewAuthorityProductService(bad, config)
		require.ErrorIs(t, err, ErrInvalidClient)
	}
	config.Clients = DefaultClients()
	_, err = NewAuthorityProductService(bound, config)
	require.ErrorIs(t, err, ErrInvalidClient)
	var absent *Service
	require.Empty(t, absent.ProductAuthorityRealm())
	require.Empty(t, (&Service{}).ProductAuthorityRealm())
}

func authorityServiceFixture(t *testing.T) (*Service, *mockStore) {
	t.Helper()
	ordinary, store, _ := productServiceFixture(t)
	config := ProductConfig{Config: ordinary.config, FirebaseProject: ordinary.product.project}
	config.Clients = nil
	mock := &mockStore{}
	bound := authorityModeStoreStub{
		productStoreStub: &productStoreStub{mockStore: mock, device: store.device, code: store.code, get: store.get, revoke: store.revoke},
		realm:            ordinary.ProductIssuer(), project: ordinary.ProductFirebaseProject(),
	}
	service, err := NewAuthorityProductService(bound, config)
	require.NoError(t, err)
	return service, mock
}

func TestAuthorityProductStartDeviceStampsBindingVersion(t *testing.T) {
	service, store := authorityServiceFixture(t)
	var stored dbo4oauth.DeviceAuthorization
	store.createDeviceAuthFunc = func(_ context.Context, _, _ string, a dbo4oauth.DeviceAuthorization, _ dbo4oauth.UserCodeRef) error {
		stored = a
		return nil
	}
	_, err := service.StartDevice(context.Background(), DeviceStartRequest{ClientID: const4oauth.ClientIDDataTugAuthorityCLI})
	require.NoError(t, err)
	require.EqualValues(t, 1, stored.AuthorityBindingVersion)
	require.Equal(t, service.ProductIssuer(), stored.CredentialIssuer)
	require.Equal(t, service.ProductFirebaseProject(), stored.FirebaseProject)
}

func TestAuthorityProductAuthorizeStampsBindingVersion(t *testing.T) {
	service, store := authorityServiceFixture(t)
	var stored dbo4oauth.AuthorizationCode
	store.putAuthCodeFunc = func(_ context.Context, _ string, c dbo4oauth.AuthorizationCode) error {
		stored = c
		return nil
	}
	web := service.config.Clients[const4oauth.ClientIDDataTugAuthorityWeb]
	response, err := service.Authorize(context.Background(), "authority-user", AuthorizeRequest{
		ClientID: web.ID, RedirectURI: web.RedirectURIs[0], State: "state", CodeChallengeMethod: "S256",
		CodeChallenge: base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	})
	require.NoError(t, err)
	require.NotEmpty(t, response.Code)
	require.EqualValues(t, 1, stored.AuthorityBindingVersion)
	require.Equal(t, "authority-user", stored.UserID)
	require.Equal(t, service.ProductIssuer(), stored.CredentialIssuer)
}
