// Copyright 2026 Sneat.app

package dal4oauth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/const4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/dbo4oauth"
	"github.com/sneat-co/sneat-core-modules/auth/oauth/facade4oauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockDB struct {
	dal.DB
	getErr  error
	txErr   error
	getHook func(ctx context.Context, record record.Record) error
}

func (m mockDB) Get(ctx context.Context, record record.Record) error {
	if m.getHook != nil {
		return m.getHook(ctx, record)
	}
	if m.getErr != nil {
		return m.getErr
	}
	return m.DB.Get(ctx, record)
}

func (m mockDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	if m.txErr != nil {
		return m.txErr
	}
	return m.DB.RunReadwriteTransaction(ctx, f, options...)
}

type mockTxDB struct {
	dal.DB
	txHook func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction
}

func (m mockTxDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return m.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if m.txHook != nil {
			return f(ctx, m.txHook(tx))
		}
		return f(ctx, tx)
	}, options...)
}

type mockTx struct {
	dal.ReadwriteTransaction
	matchKey  func(key *record.Key) bool
	existsErr error
	insertErr error
	getErr    error
}

func (m mockTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	if m.existsErr != nil {
		if m.matchKey == nil || m.matchKey(key) {
			return false, m.existsErr
		}
	}
	return m.ReadwriteTransaction.Exists(ctx, key)
}

func (m mockTx) Insert(ctx context.Context, record record.Record, options ...dal.InsertOption) error {
	if m.insertErr != nil {
		return m.insertErr
	}
	return m.ReadwriteTransaction.Insert(ctx, record, options...)
}

func (m mockTx) Get(ctx context.Context, record record.Record) error {
	if m.getErr != nil {
		return m.getErr
	}
	return m.ReadwriteTransaction.Get(ctx, record)
}

func TestNewStore(t *testing.T) {
	_, err := NewStore(nil)
	assert.Error(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	s, err := NewStore(memDB)
	require.NoError(t, err)
	assert.NotNil(t, s)
}

func TestStore_CreateDeviceAuthorization_ValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	now := time.Now().UTC()
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}

	// Invalid auth
	badAuth := auth
	badAuth.ClientID = ""
	assert.Error(t, store.CreateDeviceAuthorization(ctx, "aid", "uid", badAuth, ref))

	// Invalid ref
	badRef := ref
	badRef.AuthorizationID = ""
	assert.Error(t, store.CreateDeviceAuthorization(ctx, "aid", "uid", auth, badRef))

	// Ref AuthID mismatch
	mismatchRef := ref
	mismatchRef.AuthorizationID = "other"
	assert.ErrorContains(t, store.CreateDeviceAuthorization(ctx, "aid", "uid", auth, mismatchRef), "does not match")

	// Ref Expiry mismatch
	expiryRef := ref
	expiryRef.ExpiresAt = now.Add(5 * time.Minute)
	assert.ErrorContains(t, store.CreateDeviceAuthorization(ctx, "aid", "uid", auth, expiryRef), "does not match")

	// Exists error on device
	txErrDB := mockTxDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, existsErr: errors.New("exists failed")}
		},
	}
	sErr, _ := NewStore(txErrDB)
	assert.ErrorContains(t, sErr.CreateDeviceAuthorization(ctx, "aid", "uid", auth, ref), "exists failed")

	// Exists error on userCodeKey
	txUserCodeErrDB := mockTxDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(key *record.Key) bool {
					return key.Collection() == const4oauth.DeviceUserCodesCollection
				},
				existsErr: errors.New("user code exists failed"),
			}
		},
	}
	sUserCodeErr, _ := NewStore(txUserCodeErrDB)
	assert.ErrorContains(t, sUserCodeErr.CreateDeviceAuthorization(ctx, "aid-new", "uid-err", auth, dbo4oauth.UserCodeRef{AuthorizationID: "aid-new", ExpiresAt: auth.ExpiresAt}), "user code exists failed")

	// Duplicate deviceKey -> ErrConflict
	require.NoError(t, store.CreateDeviceAuthorization(ctx, "aid", "uid", auth, ref))
	ref2 := ref
	ref2.AuthorizationID = "aid"
	assert.ErrorIs(t, store.CreateDeviceAuthorization(ctx, "aid", "uid2", auth, ref2), facade4oauth.ErrConflict)

	// Insert error
	txInsertErrDB := mockTxDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, insertErr: errors.New("insert failed")}
		},
	}
	sInsertErr, _ := NewStore(txInsertErrDB)
	assert.ErrorContains(t, sInsertErr.CreateDeviceAuthorization(ctx, "aid3", "uid3", auth, dbo4oauth.UserCodeRef{AuthorizationID: "aid3", ExpiresAt: auth.ExpiresAt}), "insert failed")
}

func TestStore_GetDeviceAuthorizationByUserCode(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	// Not found user code
	_, _, err := store.GetDeviceAuthorizationByUserCode(ctx, "nonexistent")
	assert.ErrorIs(t, err, facade4oauth.ErrNotFound)

	now := time.Now().UTC()
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}
	require.NoError(t, store.CreateDeviceAuthorization(ctx, "aid", "uc1", auth, ref))

	// Success
	aid, loaded, err := store.GetDeviceAuthorizationByUserCode(ctx, "uc1")
	require.NoError(t, err)
	assert.Equal(t, "aid", aid)
	assert.Equal(t, "cid", loaded.ClientID)

	// Missing authorization for existing user code
	orphanRef := dbo4oauth.UserCodeRef{AuthorizationID: "orphan-aid", ExpiresAt: now.Add(10 * time.Minute)}
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, newRecord(userCodeKey("orphan-uc"), &orphanRef))
	}))
	_, _, err = store.GetDeviceAuthorizationByUserCode(ctx, "orphan-uc")
	assert.ErrorIs(t, err, facade4oauth.ErrNotFound)

	// Invalid authorization stored
	badStore, _ := NewStore(mockDB{
		DB: memDB,
		getHook: func(ctx context.Context, rec record.Record) error {
			if rec.Key().Collection() == const4oauth.DeviceUserCodesCollection {
				ref := rec.Data().(*dbo4oauth.UserCodeRef)
				*ref = dbo4oauth.UserCodeRef{AuthorizationID: "bad-aid", ExpiresAt: now.Add(10 * time.Minute)}
				return nil
			}
			bad := rec.Data().(*dbo4oauth.DeviceAuthorization)
			*bad = auth
			bad.ClientID = ""
			return nil
		},
	})
	_, _, err = badStore.GetDeviceAuthorizationByUserCode(ctx, "bad-uc")
	assert.Error(t, err)
}

func TestStore_PrepareDeviceExchange_Branches(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	now := time.Now().UTC()
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}
	require.NoError(t, store.CreateDeviceAuthorization(ctx, "aid", "uc1", auth, ref))

	// Not found
	_, outcome, err := store.PrepareDeviceExchange(ctx, "notfound", "cid", now)
	assert.ErrorIs(t, err, facade4oauth.ErrNotFound)
	assert.Equal(t, facade4oauth.DeviceExchangeInvalid, outcome)

	// ClientID mismatch
	_, outcome, err = store.PrepareDeviceExchange(ctx, "aid", "wrong-cid", now)
	require.NoError(t, err)
	assert.Equal(t, facade4oauth.DeviceExchangeInvalid, outcome)

	// Expired
	_, outcome, err = store.PrepareDeviceExchange(ctx, "aid", "cid", now.Add(11*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, facade4oauth.DeviceExchangeExpired, outcome)

	// Pending - First poll
	_, outcome, err = store.PrepareDeviceExchange(ctx, "aid", "cid", now.Add(time.Second))
	require.NoError(t, err)
	assert.Equal(t, facade4oauth.DeviceExchangePending, outcome)

	// Pending - Polling too fast -> SlowDown
	_, outcome, err = store.PrepareDeviceExchange(ctx, "aid", "cid", now.Add(2*time.Second))
	require.NoError(t, err)
	assert.Equal(t, facade4oauth.DeviceExchangeSlowDown, outcome)

	// Denied
	require.NoError(t, store.DecideDeviceAuthorization(ctx, "aid", "u1", false, now.Add(3*time.Second)))
	_, outcome, err = store.PrepareDeviceExchange(ctx, "aid", "cid", now.Add(4*time.Second))
	require.NoError(t, err)
	assert.Equal(t, facade4oauth.DeviceExchangeDenied, outcome)
}

func TestStore_ConsumeAndDecideDeviceAuthorization_Errors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	now := time.Now().UTC()
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}
	require.NoError(t, store.CreateDeviceAuthorization(ctx, "aid", "uc1", auth, ref))

	// Consume not found
	assert.ErrorIs(t, store.ConsumeDeviceAuthorization(ctx, "notfound", "cid", now), facade4oauth.ErrNotFound)

	// Consume when still pending -> ErrInvalidGrant
	assert.ErrorIs(t, store.ConsumeDeviceAuthorization(ctx, "aid", "cid", now), facade4oauth.ErrInvalidGrant)

	// Decide not found
	assert.ErrorIs(t, store.DecideDeviceAuthorization(ctx, "notfound", "u1", true, now), facade4oauth.ErrNotFound)

	// Decide expired
	assert.ErrorIs(t, store.DecideDeviceAuthorization(ctx, "aid", "u1", true, now.Add(15*time.Minute)), facade4oauth.ErrExpired)

	// Decide success
	require.NoError(t, store.DecideDeviceAuthorization(ctx, "aid", "u1", true, now.Add(time.Second)))

	// Decide conflict (already decided)
	assert.ErrorIs(t, store.DecideDeviceAuthorization(ctx, "aid", "u1", true, now.Add(2*time.Second)), facade4oauth.ErrConflict)

	// Consume with wrong clientID
	assert.ErrorIs(t, store.ConsumeDeviceAuthorization(ctx, "aid", "wrong", now.Add(2*time.Second)), facade4oauth.ErrInvalidGrant)

	// Consume when expired
	assert.ErrorIs(t, store.ConsumeDeviceAuthorization(ctx, "aid", "cid", now.Add(20*time.Minute)), facade4oauth.ErrInvalidGrant)

	// Consume success
	require.NoError(t, store.ConsumeDeviceAuthorization(ctx, "aid", "cid", now.Add(3*time.Second)))
}

func TestStore_RevokeAndIsGrantActive(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	now := time.Now().UTC()

	// Device grant
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}
	require.NoError(t, store.CreateDeviceAuthorization(ctx, "aid", "uc1", auth, ref))

	// Revoke device before consumed -> ErrInvalidGrant
	assert.ErrorIs(t, store.RevokeGrant(ctx, "aid", "u1", now), facade4oauth.ErrInvalidGrant)

	// Decide and consume device grant
	require.NoError(t, store.DecideDeviceAuthorization(ctx, "aid", "u1", true, now.Add(time.Second)))
	require.NoError(t, store.ConsumeDeviceAuthorization(ctx, "aid", "cid", now.Add(2*time.Second)))

	// IsGrantActive with wrong user
	assert.ErrorIs(t, store.IsGrantActive(ctx, "aid", "wrong-u", now), facade4oauth.ErrRevoked)

	// IsGrantActive for active grant
	assert.NoError(t, store.IsGrantActive(ctx, "aid", "u1", now))

	// Revoke device with wrong user -> ErrInvalidGrant
	assert.ErrorIs(t, store.RevokeGrant(ctx, "aid", "wrong-u", now.Add(3*time.Second)), facade4oauth.ErrInvalidGrant)

	// Revoke device success
	require.NoError(t, store.RevokeGrant(ctx, "aid", "u1", now.Add(4*time.Second)))

	// IsGrantActive after revoked
	assert.ErrorIs(t, store.IsGrantActive(ctx, "aid", "u1", now.Add(5*time.Second)), facade4oauth.ErrRevoked)

	// Nonexistent device grant IsGrantActive
	assert.ErrorIs(t, store.IsGrantActive(ctx, "nonexistent", "u1", now), facade4oauth.ErrRevoked)

	// Web grant (AuthorizationCode)
	code := dbo4oauth.AuthorizationCode{
		ClientID: "cid", Audience: "aud", Product: "prod", UserID: "u1",
		RedirectURI: "https://app.test/cb", Scopes: []string{"openid"},
		CodeChallenge: "ch1", CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute),
	}

	// Put invalid code
	badCode := code
	badCode.ClientID = ""
	assert.Error(t, store.PutAuthorizationCode(ctx, "code1", badCode))

	// Put valid code
	require.NoError(t, store.PutAuthorizationCode(ctx, "code1", code))

	// Put duplicate code -> ErrConflict
	assert.ErrorIs(t, store.PutAuthorizationCode(ctx, "code1", code), facade4oauth.ErrConflict)

	// PutAuthorizationCode tx.Exists error
	txCodeExistsErrDB := mockTxDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, existsErr: errors.New("code exists failed")}
		},
	}
	sCodeExistsErr, _ := NewStore(txCodeExistsErrDB)
	assert.ErrorContains(t, sCodeExistsErr.PutAuthorizationCode(ctx, "c-err", code), "code exists failed")

	// Get code
	loadedCode, err := store.GetAuthorizationCode(ctx, "code1")
	require.NoError(t, err)
	assert.Equal(t, "u1", loadedCode.UserID)

	// Revoke web grant before consumed -> ErrInvalidGrant
	assert.ErrorIs(t, store.RevokeGrant(ctx, "web:code1", "u1", now), facade4oauth.ErrInvalidGrant)

	// IsGrantActive web grant before consumed -> ErrRevoked
	assert.ErrorIs(t, store.IsGrantActive(ctx, "web:code1", "u1", now), facade4oauth.ErrRevoked)

	// Consume code expired
	assert.ErrorIs(t, store.ConsumeAuthorizationCode(ctx, "code1", now.Add(10*time.Minute)), facade4oauth.ErrInvalidGrant)

	// Consume code success
	require.NoError(t, store.ConsumeAuthorizationCode(ctx, "code1", now.Add(time.Second)))

	// Consume code already consumed -> ErrInvalidGrant
	assert.ErrorIs(t, store.ConsumeAuthorizationCode(ctx, "code1", now.Add(2*time.Second)), facade4oauth.ErrInvalidGrant)

	// IsGrantActive web grant with wrong user -> ErrRevoked
	assert.ErrorIs(t, store.IsGrantActive(ctx, "web:code1", "wrong-u", now), facade4oauth.ErrRevoked)

	// IsGrantActive web grant active
	assert.NoError(t, store.IsGrantActive(ctx, "web:code1", "u1", now))

	// Revoke web grant with wrong user
	assert.ErrorIs(t, store.RevokeGrant(ctx, "web:code1", "wrong-u", now.Add(3*time.Second)), facade4oauth.ErrInvalidGrant)

	// Revoke web grant success
	require.NoError(t, store.RevokeGrant(ctx, "web:code1", "u1", now.Add(4*time.Second)))

	// IsGrantActive web grant after revoked -> ErrRevoked
	assert.ErrorIs(t, store.IsGrantActive(ctx, "web:code1", "u1", now.Add(5*time.Second)), facade4oauth.ErrRevoked)

	// Nonexistent web grant IsGrantActive
	assert.ErrorIs(t, store.IsGrantActive(ctx, "web:nonexistent", "u1", now), facade4oauth.ErrRevoked)
}

func TestStore_GenericDBErrors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()

	// Generic error in get
	errDB := mockDB{DB: memDB, getErr: errors.New("read failed")}
	s, _ := NewStore(errDB)
	_, err := s.GetAuthorizationCode(ctx, "any")
	assert.ErrorContains(t, err, "read failed")

	// updateDevice callback error
	now := time.Now().UTC()
	auth := dbo4oauth.DeviceAuthorization{
		ClientID: "cid", Audience: "aud", Product: "prod", Scopes: []string{"openid"},
		Status: dbo4oauth.StatusPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute),
		PollIntervalSeconds: 5,
	}
	ref := dbo4oauth.UserCodeRef{AuthorizationID: "aid", ExpiresAt: auth.ExpiresAt}
	sNormal, _ := NewStore(memDB)
	require.NoError(t, sNormal.CreateDeviceAuthorization(ctx, "aid", "uc1", auth, ref))

	err = sNormal.updateDevice(ctx, "aid", func(a *dbo4oauth.DeviceAuthorization) error {
		return errors.New("custom callback error")
	})
	assert.ErrorContains(t, err, "custom callback error")

	// updateAuthorizationCode callback error
	code := dbo4oauth.AuthorizationCode{
		ClientID: "cid", Audience: "aud", Product: "prod", UserID: "u1",
		RedirectURI: "https://app.test/cb", Scopes: []string{"openid"},
		CodeChallenge: "ch1", CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute),
	}
	require.NoError(t, sNormal.PutAuthorizationCode(ctx, "c1", code))
	err = sNormal.updateAuthorizationCode(ctx, "c1", func(c *dbo4oauth.AuthorizationCode) error {
		return errors.New("custom code callback error")
	})
	assert.ErrorContains(t, err, "custom code callback error")
	// updateDevice get error (not found)
	assert.ErrorIs(t, sNormal.updateDevice(ctx, "nonexistent", func(*dbo4oauth.DeviceAuthorization) error { return nil }), facade4oauth.ErrNotFound)

	// updateAuthorizationCode get error (not found)
	assert.ErrorIs(t, sNormal.updateAuthorizationCode(ctx, "nonexistent", func(*dbo4oauth.AuthorizationCode) error { return nil }), facade4oauth.ErrNotFound)
}
