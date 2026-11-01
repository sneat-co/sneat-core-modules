// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
)

type failedAuthorityReadonlyDB struct{ dal.DB }

func (failedAuthorityReadonlyDB) RunReadonlyTransaction(context.Context, dal.ROTxWorker, ...dal.TransactionOption) error {
	return errProductStoreFailure
}

func TestAuthorityStoreAliasesCannotDowngradeModes(t *testing.T) {
	store, db, id, principal := boundLookupFixture(t, false)
	device, err := get[dbo4oauth.DeviceAuthorization](context.Background(), db, deviceKey(id))
	require.NoError(t, err)
	noIO := *store
	noIO.db = nil // These invalid aliases must refuse before any database call.
	for name, call := range map[string]func() error{
		"legacy prepare": func() error {
			_, _, err := noIO.PrepareDeviceExchange(context.Background(), id, principal.ClientID, store.now())
			return err
		},
		"legacy consume": func() error {
			return noIO.ConsumeDeviceAuthorization(context.Background(), id, principal.ClientID, store.now())
		},
		"legacy revoke":       func() error { return noIO.RevokeGrant(context.Background(), id, principal.UserID, store.now()) },
		"legacy active":       func() error { return noIO.IsGrantActive(context.Background(), id, principal.UserID, store.now()) },
		"legacy code get":     func() error { _, err := noIO.GetAuthorizationCode(context.Background(), id); return err },
		"legacy code consume": func() error { return noIO.ConsumeAuthorizationCode(context.Background(), id, store.now()) },
		"bad device source ID": func() error {
			return noIO.CreateDeviceAuthorization(context.Background(), "bad", id, device, dbo4oauth.UserCodeRef{})
		},
		"bad user-code ID": func() error {
			_, _, err := noIO.GetDeviceAuthorizationByUserCode(context.Background(), "bad")
			return err
		},
		"bad code source ID": func() error {
			return noIO.PutAuthorizationCode(context.Background(), "bad", dbo4oauth.AuthorizationCode{})
		},
		"bad device exchange ID": func() error {
			_, _, err := noIO.ExchangeProductDevice(context.Background(), "bad", principal.ClientID, facade4oauth.ProductIssuance{})
			return err
		},
		"bad code exchange ID": func() error {
			_, err := noIO.ExchangeProductCode(context.Background(), "bad", principal.ClientID, "", "", facade4oauth.ProductIssuance{})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) { require.ErrorIs(t, call(), facade4oauth.ErrInvalidGrant) })
	}
	old := device
	old.AuthorityBindingVersion = 0
	require.ErrorIs(t, noIO.CreateDeviceAuthorization(context.Background(), id, ownedSourceID(63), old, dbo4oauth.UserCodeRef{}), facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, noIO.CreateDeviceAuthorization(context.Background(), id, ownedSourceID(63), device, dbo4oauth.UserCodeRef{}), facade4oauth.ErrInvalidGrant)
	preapproved := device
	preapproved.AuthorityBindingID, preapproved.AuthorityBindingRevision = "", 0
	require.ErrorIs(t, noIO.CreateDeviceAuthorization(context.Background(), id, ownedSourceID(63), preapproved, dbo4oauth.UserCodeRef{}), facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, noIO.PutAuthorizationCode(context.Background(), id, dbo4oauth.AuthorizationCode{}), facade4oauth.ErrInvalidGrant)

	ordinary, err := NewStore(db)
	require.NoError(t, err)
	for name, call := range map[string]func() error{
		"prepare bound source": func() error {
			_, _, err := ordinary.PrepareDeviceExchange(context.Background(), id, principal.ClientID, store.now())
			return err
		},
		"consume bound source": func() error {
			return ordinary.ConsumeDeviceAuthorization(context.Background(), id, principal.ClientID, store.now())
		},
		"revoke bound source": func() error { return ordinary.RevokeGrant(context.Background(), id, principal.UserID, store.now()) },
	} {
		t.Run(name, func(t *testing.T) { require.ErrorIs(t, call(), facade4oauth.ErrInvalidGrant) })
	}
	require.ErrorIs(t, ordinary.IsGrantActive(context.Background(), id, principal.UserID, store.now()), facade4oauth.ErrRevoked)
	device.Status, device.CredentialDigest, device.ConsumedAt = dbo4oauth.StatusPending, "", nil
	device.AuthorityBindingID, device.AuthorityBindingRevision = "", 0
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, newRecord(deviceKey(id), &device))
	}))
	require.ErrorIs(t, ordinary.DecideDeviceAuthorization(context.Background(), id, principal.UserID, true, store.now()), facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, store.DecideDeviceAuthorization(context.Background(), id, principal.UserID, true, store.now()), facade4oauth.ErrInvalidGrant)
	latest, err := get[dbo4oauth.DeviceAuthorization](context.Background(), db, deviceKey(id))
	require.NoError(t, err)
	require.Equal(t, device, latest)

	codeStore, codeDB, codeID, webPrincipal := boundLookupFixture(t, true)
	code, err := get[dbo4oauth.AuthorizationCode](context.Background(), codeDB, authorizationCodeKey(codeID))
	require.NoError(t, err)
	code.AuthorityBindingID, code.AuthorityBindingRevision, code.CredentialDigest, code.ConsumedAt = "", 0, "", nil
	require.ErrorIs(t, codeStore.PutAuthorizationCode(context.Background(), ownedSourceID(64), code), facade4oauth.ErrInvalidGrant)
	plainCode, err := NewStore(codeDB)
	require.NoError(t, err)
	require.ErrorIs(t, plainCode.RevokeGrant(context.Background(), "web:"+codeID, webPrincipal.UserID, codeStore.now()), facade4oauth.ErrInvalidGrant)
	_, err = plainCode.GetAuthorizationCode(context.Background(), codeID)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, plainCode.ConsumeAuthorizationCode(context.Background(), codeID, codeStore.now()), facade4oauth.ErrInvalidGrant)
	require.ErrorIs(t, plainCode.IsGrantActive(context.Background(), "web:"+codeID, webPrincipal.UserID, codeStore.now()), facade4oauth.ErrRevoked)
	codeStore.db = failedAuthorityReadonlyDB{codeDB}
	_, err = codeStore.GetProductDelegation(context.Background(), webPrincipal.Digest)
	require.ErrorIs(t, err, errProductStoreFailure)
	_, err = ordinary.GetProductDelegation(context.Background(), principal.Digest)
	require.ErrorIs(t, err, facade4oauth.ErrInvalidGrant)
	require.NoError(t, plainCode.RevokeProductDelegation(context.Background(), webPrincipal.Digest, webPrincipal.Issuer, webPrincipal.FirebaseProject, ""))
	current, err := get[sneatauth.ProductDelegation](context.Background(), codeDB, productKey(webPrincipal.Digest))
	require.NoError(t, err)
	require.Nil(t, current.RevokedAt)
}
