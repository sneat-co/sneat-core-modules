// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// This trusted-port fixture tests mode/transaction contracts, not native proof.
type ownedAuthorityPort struct{ fail error }

func (ownedAuthorityPort) AuthorityRealm() string {
	return "https://auth.example/product-delegation/v1"
}
func (ownedAuthorityPort) FirebaseProject() string { return "owned-fixture" }
func (ownedAuthorityPort) AuthenticateBrowserAuthority(context.Context, string) (context.Context, context.CancelFunc, error) {
	panic("DAL store must not perform native SDK/browser I/O")
}
func (v ownedAuthorityPort) VerifyProductBinding(context.Context, dal.ReadSession, contract4authority.Binding) error {
	return v.fail
}

type ownedBindingAdmission struct {
	id, gate string
	fail     error
}

func (v ownedBindingAdmission) AuthorityID() string                                  { return v.id }
func (v ownedBindingAdmission) InviteGate() string                                   { return v.gate }
func (ownedBindingAdmission) BindingID() string                                      { return "owned-binding" }
func (ownedBindingAdmission) Revision() int64                                        { return 1 }
func (v ownedBindingAdmission) VerifyCurrent(context.Context, dal.ReadSession) error { return v.fail }

func TestAuthorityStoreModeAndConsentBoundaries(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	store, err := NewAuthorityProductStore(db, ownedAuthorityPort{}, time.Now)
	require.NoError(t, err)
	require.Equal(t, "https://auth.example/product-delegation/v1", store.ProductAuthorityRealm())
	require.Equal(t, "owned-fixture", store.ProductAuthorityFirebaseProject())
	var absent *Store
	require.Empty(t, absent.ProductAuthorityRealm())
	require.Empty(t, absent.ProductAuthorityFirebaseProject())
	_, err = NewAuthorityProductStore(nil, ownedAuthorityPort{}, time.Now)
	require.Error(t, err)
	_, err = NewAuthorityProductStore(db, ownedAuthorityPort{}, nil)
	require.Error(t, err)
	_, err = NewAuthorityProductStore(db, nil, time.Now)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	var nilPort *ownedAuthorityPort
	_, err = NewAuthorityProductStore(db, nilPort, time.Now)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)

	valid := authoritySource{family: sneatauth.ProductDelegationFamily, issuer: store.authorityRealm, project: store.authorityProject,
		client: const4oauth.ClientIDDataTugAuthorityCLI, audience: const4oauth.ClientIDDataTugAuthorityCLI, product: "datatug", user: "owned-authority", binding: "owned-binding", version: 1, revision: 1, scopes: []string{"openid", "datatug:projects:read"}}
	require.NoError(t, store.guardSource(valid, true))
	for name, mutate := range map[string]func(*authoritySource){
		"family": func(v *authoritySource) { v.family = "" }, "realm": func(v *authoritySource) { v.issuer = "https://other.example/product-delegation/v1" },
		"project": func(v *authoritySource) { v.project = "other-project" }, "tenant": func(v *authoritySource) { v.tenant = "tenant" },
		"old client": func(v *authoritySource) { v.client = const4oauth.ClientIDDataTugCLI }, "old audience": func(v *authoritySource) { v.audience = const4oauth.ClientIDDataTugCLI },
		"other product": func(v *authoritySource) { v.product = "sneat" }, "old pending version": func(v *authoritySource) { v.version = 0 },
		"unknown version": func(v *authoritySource) { v.version = 2 }, "empty scopes": func(v *authoritySource) { v.scopes = nil },
		"unknown scope": func(v *authoritySource) { v.scopes = []string{"datatug:admin"} }, "duplicate scope": func(v *authoritySource) { v.scopes = []string{"openid", "openid"} },
		"missing user": func(v *authoritySource) { v.user = "" }, "missing binding": func(v *authoritySource) { v.binding = "" }, "missing revision": func(v *authoritySource) { v.revision = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := valid
			mutate(&invalid)
			require.ErrorIs(t, store.guardSource(invalid, true), facade4oauth.ErrInvalidGrant)
		})
	}
	pending := valid
	pending.user, pending.binding, pending.revision = "", "", 0
	require.NoError(t, store.guardSource(pending, false))
	require.ErrorIs(t, store.guardSource(valid, false), facade4oauth.ErrInvalidGrant)
	ordinary, err := NewStore(db)
	require.NoError(t, err)
	require.ErrorIs(t, ordinary.guardSource(valid, true), facade4oauth.ErrInvalidGrant)
	legacy := authoritySource{client: const4oauth.ClientIDDataTugCLI, audience: const4oauth.ClientIDDataTugCLI}
	require.NoError(t, ordinary.guardSource(legacy, false))
	legacy.version = 1
	require.ErrorIs(t, ordinary.guardSource(legacy, false), facade4oauth.ErrInvalidGrant)

	_, err = store.consentBinding(context.Background(), db, valid.user)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	admission := ownedBindingAdmission{id: valid.user, gate: "owned-gate"}
	ctx := contract4authority.WithAdmission(context.Background(), admission)
	bound, err := store.consentBinding(ctx, db, valid.user)
	require.NoError(t, err)
	require.Equal(t, admission.BindingID(), bound.BindingID)
	_, err = ordinary.consentBinding(ctx, db, valid.user)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	_, err = store.consentBinding(ctx, db, "different-user")
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	admission.fail = errors.New("owned-private-proof-error")
	_, err = store.consentBinding(contract4authority.WithAdmission(context.Background(), admission), db, valid.user)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	require.NotContains(t, err.Error(), "owned-private-proof-error")
	store.authority = ownedAuthorityPort{fail: admission.fail}
	admission.fail = nil
	_, err = store.consentBinding(contract4authority.WithAdmission(context.Background(), admission), db, valid.user)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, store.verifySourceBinding(context.Background(), db, valid), facade4oauth.ErrInvalidGrant)
	for _, missing := range []context.Context{nil} {
		require.ErrorIs(t, store.verifySourceBinding(missing, db, valid), facade4oauth.ErrInvalidGrant)
	}
	store.authority = ownedAuthorityPort{}
	require.NoError(t, store.verifySourceBinding(context.Background(), db, valid))
}
