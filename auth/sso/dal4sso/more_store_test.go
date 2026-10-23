// Copyright 2026 Sneat.app

package dal4sso

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/sso/const4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/dbo4sso"
	"github.com/sneat-co/sneat-core-modules/auth/sso/facade4sso"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockDB struct {
	dal.DB
	getErr  error
	getHook func(ctx context.Context, record record.Record) error
	txHook  func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction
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
	return m.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if m.txHook != nil {
			return f(ctx, m.txHook(tx))
		}
		return f(ctx, tx)
	}, options...)
}

type mockTx struct {
	dal.ReadwriteTransaction
	matchKey   func(key *record.Key) bool
	getHook    func(ctx context.Context, record record.Record) error
	getErr     error
	existsHook func(ctx context.Context, key *record.Key) (bool, error)
	existsErr  error
	insertErr  error
	setErr     error
	setHook    func(ctx context.Context, record record.Record) error
	deleteErr  error
	deleteHook func(ctx context.Context, key *record.Key) error
}

func (m mockTx) Get(ctx context.Context, record record.Record) error {
	if m.getHook != nil {
		return m.getHook(ctx, record)
	}
	if m.getErr != nil {
		if m.matchKey == nil || m.matchKey(record.Key()) {
			return m.getErr
		}
	}
	return m.ReadwriteTransaction.Get(ctx, record)
}

func (m mockTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	if m.existsHook != nil {
		return m.existsHook(ctx, key)
	}
	if m.existsErr != nil {
		if m.matchKey == nil || m.matchKey(key) {
			return false, m.existsErr
		}
	}
	return m.ReadwriteTransaction.Exists(ctx, key)
}

func (m mockTx) Insert(ctx context.Context, record record.Record, options ...dal.InsertOption) error {
	if m.insertErr != nil {
		if m.matchKey == nil || m.matchKey(record.Key()) {
			return m.insertErr
		}
	}
	return m.ReadwriteTransaction.Insert(ctx, record, options...)
}

func (m mockTx) Set(ctx context.Context, record record.Record) error {
	if m.setHook != nil {
		return m.setHook(ctx, record)
	}
	if m.setErr != nil {
		if m.matchKey == nil || m.matchKey(record.Key()) {
			return m.setErr
		}
	}
	return m.ReadwriteTransaction.Set(ctx, record)
}

func (m mockTx) Delete(ctx context.Context, key *record.Key) error {
	if m.deleteHook != nil {
		return m.deleteHook(ctx, key)
	}
	if m.deleteErr != nil {
		if m.matchKey == nil || m.matchKey(key) {
			return m.deleteErr
		}
	}
	return m.ReadwriteTransaction.Delete(ctx, key)
}

func insertRecord(ctx context.Context, db dal.DB, rec record.Record) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, rec)
	})
}

func deleteRecord(ctx context.Context, db dal.DB, key *record.Key) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, key)
	})
}

func validTestConfig(spaceID string, version int) dbo4sso.Config {
	now := time.Date(2026, time.September, 1, 12, 0, 0, 0, time.UTC)
	return dbo4sso.Config{
		SpaceID:               spaceID,
		Protocol:              const4sso.ProtocolOIDC,
		Status:                const4sso.StatusConfigured,
		EmailDomains:          []string{"acme.test"},
		LoginHosts:            []string{"login.acme.test"},
		Issuer:                "https://idp.test",
		ClientID:              "client-id",
		EncryptedClientSecret: "v1:secret",
		Version:               version,
		UpdatedAt:             now,
		UpdatedByUserID:       "user-1",
	}
}

func TestNewStore_NilDB(t *testing.T) {
	s, err := NewStore(nil)
	assert.Nil(t, s)
	assert.EqualError(t, err, "SSO store requires a DALgo database")
}

func TestKeys(t *testing.T) {
	assert.Equal(t, const4sso.HostCollection, hostKey("h1").Collection())
	assert.Equal(t, const4sso.ExchangeCollection, exchangeKey("e1").Collection())
	assert.Equal(t, const4sso.AuditCollection, auditKey("a1").Collection())
}

func TestStore_GetConfig(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, err := NewStore(memDB)
	require.NoError(t, err)

	// Not found
	_, err = store.GetConfig(ctx, "nonexistent")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	// Found
	cfg := validTestConfig("space_get", 1)
	err = store.SaveConfig(ctx, cfg)
	require.NoError(t, err)

	got, err := store.GetConfig(ctx, "space_get")
	require.NoError(t, err)
	assert.Equal(t, "space_get", got.SpaceID)

	// Generic error
	dbErr := errors.New("db failure")
	mDB := mockDB{DB: memDB, getErr: dbErr}
	mStore, err := NewStore(mDB)
	require.NoError(t, err)
	_, err = mStore.GetConfig(ctx, "space_get")
	assert.ErrorIs(t, err, dbErr)
}

func TestStore_SaveConfig_ValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, err := NewStore(memDB)
	require.NoError(t, err)

	// Invalid config
	err = store.SaveConfig(ctx, dbo4sso.Config{})
	assert.Error(t, err)

	// Version != 1 when no previous
	badVersion := validTestConfig("space_v2", 2)
	err = store.SaveConfig(ctx, badVersion)
	assert.ErrorIs(t, err, facade4sso.ErrInvalidFlow)

	// Save v1
	cfg1 := validTestConfig("space_v1", 1)
	err = store.SaveConfig(ctx, cfg1)
	require.NoError(t, err)

	// Update with invalid next version (3 instead of 2)
	cfg3 := validTestConfig("space_v1", 3)
	err = store.SaveConfig(ctx, cfg3)
	assert.ErrorIs(t, err, facade4sso.ErrInvalidFlow)

	// Update with previous domain and host routes present
	// Seed domain route and host route for space_v1
	now := time.Now().UTC()
	err = insertRecord(ctx, memDB, newRecord(domainKey("acme.test"), &dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "space_v1", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	require.NoError(t, err)
	err = insertRecord(ctx, memDB, newRecord(hostKey("login.acme.test"), &dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "space_v1", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	require.NoError(t, err)

	// Save v2 with different domains/hosts to trigger deletion of existing routes
	cfg2 := validTestConfig("space_v1", 2)
	cfg2.EmailDomains = []string{"newdomain.test"}
	cfg2.LoginHosts = []string{"newlogin.test"}
	err = store.SaveConfig(ctx, cfg2)
	require.NoError(t, err)

	// Verify old routes were deleted
	_, err = store.GetDomainRoute(ctx, "acme.test")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)
	_, err = store.GetHostRoute(ctx, "login.acme.test")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	// Test case where existing routes belong to another space (route.route.SpaceID != config.SpaceID)
	// Seed route for another space
	err = insertRecord(ctx, memDB, newRecord(domainKey("other.test"), &dbo4sso.DomainRoute{
		Domain: "other.test", SpaceID: "other_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	require.NoError(t, err)
	err = insertRecord(ctx, memDB, newRecord(hostKey("other.host"), &dbo4sso.HostRoute{
		Host: "other.host", Domain: "other.test", SpaceID: "other_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	require.NoError(t, err)

	cfgOtherPrevious := validTestConfig("space_other", 1)
	cfgOtherPrevious.EmailDomains = []string{"other.test"}
	cfgOtherPrevious.LoginHosts = []string{"other.host"}
	err = store.SaveConfig(ctx, cfgOtherPrevious)
	require.NoError(t, err)

	cfgOtherV2 := validTestConfig("space_other", 2)
	cfgOtherV2.EmailDomains = []string{"other2.test"}
	cfgOtherV2.LoginHosts = []string{"other2.host"}
	err = store.SaveConfig(ctx, cfgOtherV2)
	require.NoError(t, err)
}

func TestStore_SaveConfig_TxErrors(t *testing.T) {
	ctx := context.Background()
	failErr := errors.New("tx failure")

	// 1. getOptional config fails
	mDB := mockDB{
		DB: sneatcoretesting.NewMemoryDB(),
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == "ext"
				},
				getErr: failErr,
			}
		},
	}
	s, _ := NewStore(mDB)
	err := s.SaveConfig(ctx, validTestConfig("sp1", 1))
	assert.ErrorIs(t, err, failErr)

	// Save initial config in memoryDB first
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)
	cfg1 := validTestConfig("sp1", 1)
	require.NoError(t, store.SaveConfig(ctx, cfg1))

	// 2. getOptional domain route fails
	mDB2 := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				getErr: failErr,
			}
		},
	}
	s2, _ := NewStore(mDB2)
	cfg2 := validTestConfig("sp1", 2)
	assert.ErrorIs(t, s2.SaveConfig(ctx, cfg2), failErr)

	// 3. getOptional host route fails
	mDB3 := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				getErr: failErr,
			}
		},
	}
	s3, _ := NewStore(mDB3)
	assert.ErrorIs(t, s3.SaveConfig(ctx, cfg2), failErr)

	// Seed domain and host routes for sp1
	now := time.Now().UTC()
	_ = insertRecord(ctx, memDB, newRecord(domainKey("acme.test"), &dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "sp1", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	_ = insertRecord(ctx, memDB, newRecord(hostKey("login.acme.test"), &dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "sp1", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))

	// 4. tx.Delete domain fails
	mDB4 := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				deleteErr: failErr,
			}
		},
	}
	s4, _ := NewStore(mDB4)
	assert.ErrorIs(t, s4.SaveConfig(ctx, cfg2), failErr)

	// 5. tx.Delete host fails
	mDB5 := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				deleteErr: failErr,
			}
		},
	}
	s5, _ := NewStore(mDB5)
	assert.ErrorIs(t, s5.SaveConfig(ctx, cfg2), failErr)

	// 6. tx.Set config fails
	mDB6 := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				setErr:               failErr,
			}
		},
	}
	s6, _ := NewStore(mDB6)
	assert.ErrorIs(t, s6.SaveConfig(ctx, cfg2), failErr)
}

func TestStore_DeleteConfig(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, err := NewStore(memDB)
	require.NoError(t, err)

	// 1. Config not found
	err = store.DeleteConfig(ctx, "nonexistent", 1)
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	// 2. Version mismatch
	cfg := validTestConfig("space_del", 1)
	require.NoError(t, store.SaveConfig(ctx, cfg))

	err = store.DeleteConfig(ctx, "space_del", 2)
	assert.ErrorIs(t, err, facade4sso.ErrInvalidFlow)

	// 3. Seed domain and host routes for space_del
	now := time.Now().UTC()
	require.NoError(t, insertRecord(ctx, memDB, newRecord(domainKey("acme.test"), &dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "space_del", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))
	require.NoError(t, insertRecord(ctx, memDB, newRecord(hostKey("login.acme.test"), &dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "space_del", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))

	// DeleteConfig successfully cleans routes and config
	err = store.DeleteConfig(ctx, "space_del", 1)
	require.NoError(t, err)

	_, err = store.GetConfig(ctx, "space_del")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)
	_, err = store.GetDomainRoute(ctx, "acme.test")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)
	_, err = store.GetHostRoute(ctx, "login.acme.test")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	// 4. Config where domain / host route belongs to different space (should not be deleted)
	cfgDiff := validTestConfig("space_diff", 1)
	cfgDiff.EmailDomains = []string{"diff.test"}
	cfgDiff.LoginHosts = []string{"diff.host"}
	require.NoError(t, store.SaveConfig(ctx, cfgDiff))

	require.NoError(t, insertRecord(ctx, memDB, newRecord(domainKey("diff.test"), &dbo4sso.DomainRoute{
		Domain: "diff.test", SpaceID: "another_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))
	require.NoError(t, insertRecord(ctx, memDB, newRecord(hostKey("diff.host"), &dbo4sso.HostRoute{
		Host: "diff.host", Domain: "diff.test", SpaceID: "another_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))

	err = store.DeleteConfig(ctx, "space_diff", 1)
	require.NoError(t, err)

	// Routes still exist for another_space
	r, err := store.GetDomainRoute(ctx, "diff.test")
	require.NoError(t, err)
	assert.Equal(t, "another_space", r.SpaceID)
	hr, err := store.GetHostRoute(ctx, "diff.host")
	require.NoError(t, err)
	assert.Equal(t, "another_space", hr.SpaceID)
}

func TestStore_DeleteConfig_TxErrors(t *testing.T) {
	ctx := context.Background()
	failErr := errors.New("delete error")
	now := time.Now().UTC()

	setupDB := func() (dal.DB, dbo4sso.Config) {
		memDB := sneatcoretesting.NewMemoryDB()
		s, _ := NewStore(memDB)
		cfg := validTestConfig("sp_err", 1)
		_ = s.SaveConfig(ctx, cfg)
		_ = insertRecord(ctx, memDB, newRecord(domainKey("acme.test"), &dbo4sso.DomainRoute{
			Domain: "acme.test", SpaceID: "sp_err", Status: const4sso.StatusActive,
			Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
		}))
		_ = insertRecord(ctx, memDB, newRecord(hostKey("login.acme.test"), &dbo4sso.HostRoute{
			Host: "login.acme.test", Domain: "acme.test", SpaceID: "sp_err", Status: const4sso.StatusActive,
			Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
		}))
		return memDB, cfg
	}

	// 1. Error fetching domain route
	baseDB, _ := setupDB()
	mDB1 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				getErr: failErr,
			}
		},
	}
	s1, _ := NewStore(mDB1)
	assert.ErrorIs(t, s1.DeleteConfig(ctx, "sp_err", 1), failErr)

	// 2. Error fetching host route
	baseDB, _ = setupDB()
	mDB2 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				getErr: failErr,
			}
		},
	}
	s2, _ := NewStore(mDB2)
	assert.ErrorIs(t, s2.DeleteConfig(ctx, "sp_err", 1), failErr)

	// 3. Error deleting domain route
	baseDB, _ = setupDB()
	mDB3 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				deleteErr: failErr,
			}
		},
	}
	s3, _ := NewStore(mDB3)
	assert.ErrorIs(t, s3.DeleteConfig(ctx, "sp_err", 1), failErr)

	// 4. Error deleting host route
	baseDB, _ = setupDB()
	mDB4 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				deleteErr: failErr,
			}
		},
	}
	s4, _ := NewStore(mDB4)
	assert.ErrorIs(t, s4.DeleteConfig(ctx, "sp_err", 1), failErr)

	// 5. Error deleting config
	baseDB, _ = setupDB()
	mDB5 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == "ext"
				},
				deleteErr: failErr,
			}
		},
	}
	s5, _ := NewStore(mDB5)
	assert.ErrorIs(t, s5.DeleteConfig(ctx, "sp_err", 1), failErr)
}

func TestStore_GetHostRoute(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	_, err := store.GetHostRoute(ctx, "unknown.test")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	now := time.Now().UTC()
	err = insertRecord(ctx, memDB, newRecord(hostKey("known.test"), &dbo4sso.HostRoute{
		Host: "known.test", Domain: "acme.test", SpaceID: "sp1", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}))
	require.NoError(t, err)

	hr, err := store.GetHostRoute(ctx, "known.test")
	require.NoError(t, err)
	assert.Equal(t, "known.test", hr.Host)
}

func TestStore_PutFlow_Errors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	// Validation error
	err := store.PutFlow(ctx, dbo4sso.Flow{})
	assert.Error(t, err)

	// Conflict error
	now := time.Now().UTC()
	flow := dbo4sso.Flow{
		StateHash: "hash-flow", Kind: const4sso.FlowKindLogin, Protocol: const4sso.ProtocolOIDC,
		SpaceID: "sp1", ExpectedDomain: "acme.test", BrowserBindingHash: "bh", Nonce: "n",
		PKCEVerifier: "pk", ConfigVersion: 1, ApplicationBaseURL: "https://app.test",
		CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}
	require.NoError(t, store.PutFlow(ctx, flow))

	err = store.PutFlow(ctx, flow)
	assert.EqualError(t, err, "SSO single-use record already exists")

	// Tx Exists error
	failErr := errors.New("exists failed")
	mDB := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				existsErr:            failErr,
			}
		},
	}
	s2, _ := NewStore(mDB)
	flow2 := flow
	flow2.StateHash = "hash-flow-2"
	assert.ErrorIs(t, s2.PutFlow(ctx, flow2), failErr)
}

func TestStore_ConsumeFlow_TxError(t *testing.T) {
	ctx := context.Background()
	failErr := errors.New("get flow error")
	memDB := sneatcoretesting.NewMemoryDB()
	mDB := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				getErr:               failErr,
			}
		},
	}
	store, _ := NewStore(mDB)
	_, err := store.ConsumeFlow(ctx, "some-hash")
	assert.ErrorIs(t, err, failErr)
}

func TestStore_Activate_ValidationsAndErrors(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)
	now := time.Now().UTC()

	cfg := validTestConfig("sp_act", 1)
	cfg.Status = const4sso.StatusActive
	cfg.VerifiedAt = &now
	cfg.VerifiedByUserID = "user-1"

	route := dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "sp_act", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}

	hostRoute := dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "sp_act", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}

	// 1. Config validation fails
	assert.Error(t, store.Activate(ctx, dbo4sso.Config{}, route, &hostRoute))

	// 2. Route validation fails
	assert.Error(t, store.Activate(ctx, cfg, dbo4sso.DomainRoute{}, &hostRoute))

	// 3. Host route validation fails
	assert.Error(t, store.Activate(ctx, cfg, route, &dbo4sso.HostRoute{}))

	// 4. Config not found in DB
	err := store.Activate(ctx, cfg, route, &hostRoute)
	assert.ErrorIs(t, err, facade4sso.ErrInvalidFlow)

	// Save cfg with version 1 in DB
	cfgDraft := cfg
	cfgDraft.Status = const4sso.StatusConfigured
	require.NoError(t, store.SaveConfig(ctx, cfgDraft))

	// 5. Version mismatch
	cfgV2 := cfg
	cfgV2.Version = 2
	assert.ErrorIs(t, store.Activate(ctx, cfgV2, route, &hostRoute), facade4sso.ErrInvalidFlow)

	// 6. Domain claimed by another space
	require.NoError(t, insertRecord(ctx, memDB, newRecord(domainKey("acme.test"), &dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "other_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))
	assert.ErrorIs(t, store.Activate(ctx, cfg, route, &hostRoute), facade4sso.ErrDomainClaimed)

	// Delete conflicting domain route and reinsert for sp_act
	require.NoError(t, deleteRecord(ctx, memDB, domainKey("acme.test")))

	// 7. Host claimed by another space
	require.NoError(t, insertRecord(ctx, memDB, newRecord(hostKey("login.acme.test"), &dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "other_space", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	})))
	assert.ErrorIs(t, store.Activate(ctx, cfg, route, &hostRoute), facade4sso.ErrDomainClaimed)

	require.NoError(t, deleteRecord(ctx, memDB, hostKey("login.acme.test")))

	// 8. Success with hostRoute != nil
	require.NoError(t, store.Activate(ctx, cfg, route, &hostRoute))

	hr, err := store.GetHostRoute(ctx, "login.acme.test")
	require.NoError(t, err)
	assert.Equal(t, "sp_act", hr.SpaceID)

	dr, err := store.GetDomainRoute(ctx, "acme.test")
	require.NoError(t, err)
	assert.Equal(t, "sp_act", dr.SpaceID)
}

func TestStore_Activate_TxErrors(t *testing.T) {
	ctx := context.Background()
	failErr := errors.New("activate error")
	now := time.Now().UTC()

	cfg := validTestConfig("sp_tx", 1)
	cfg.Status = const4sso.StatusActive
	cfg.VerifiedAt = &now
	cfg.VerifiedByUserID = "user-1"

	route := dbo4sso.DomainRoute{
		Domain: "acme.test", SpaceID: "sp_tx", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}
	hostRoute := dbo4sso.HostRoute{
		Host: "login.acme.test", Domain: "acme.test", SpaceID: "sp_tx", Status: const4sso.StatusActive,
		Issuer: "https://idp.test", ConfigVersion: 1, ActivatedAt: now,
	}

	setup := func() dal.DB {
		memDB := sneatcoretesting.NewMemoryDB()
		s, _ := NewStore(memDB)
		cfgDraft := cfg
		cfgDraft.Status = const4sso.StatusConfigured
		_ = s.SaveConfig(ctx, cfgDraft)
		return memDB
	}

	// 1. getOptional domainRoute fails
	baseDB := setup()
	mDB1 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				getErr: failErr,
			}
		},
	}
	s1, _ := NewStore(mDB1)
	assert.ErrorIs(t, s1.Activate(ctx, cfg, route, &hostRoute), failErr)

	// 2. getOptional hostRoute fails
	baseDB = setup()
	mDB2 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				getErr: failErr,
			}
		},
	}
	s2, _ := NewStore(mDB2)
	assert.ErrorIs(t, s2.Activate(ctx, cfg, route, &hostRoute), failErr)

	// 3. tx.Set config fails
	baseDB = setup()
	mDB3 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == "ext"
				},
				setErr: failErr,
			}
		},
	}
	s3, _ := NewStore(mDB3)
	assert.ErrorIs(t, s3.Activate(ctx, cfg, route, &hostRoute), failErr)

	// 4. tx.Set domain route fails
	baseDB = setup()
	mDB4 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.DomainCollection
				},
				setErr: failErr,
			}
		},
	}
	s4, _ := NewStore(mDB4)
	assert.ErrorIs(t, s4.Activate(ctx, cfg, route, &hostRoute), failErr)

	// 5. tx.Set host route fails
	baseDB = setup()
	mDB5 := mockDB{
		DB: baseDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				matchKey: func(k *record.Key) bool {
					return k.Collection() == const4sso.HostCollection
				},
				setErr: failErr,
			}
		},
	}
	s5, _ := NewStore(mDB5)
	assert.ErrorIs(t, s5.Activate(ctx, cfg, route, &hostRoute), failErr)
}

func TestStore_GetExternalIdentity(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	_, err := store.GetExternalIdentity(ctx, "nonexistent")
	assert.ErrorIs(t, err, facade4sso.ErrNotFound)

	now := time.Now().UTC()
	ident := dbo4sso.ExternalIdentity{
		Key: "id-key-1", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test", Subject: "sub-1",
		UserID: "user-1", SpaceIDs: []string{"sp-1"}, EmailAtLinkTime: "user@acme.test", LinkedAt: now,
	}
	require.NoError(t, store.LinkExternalIdentity(ctx, ident))

	got, err := store.GetExternalIdentity(ctx, "id-key-1")
	require.NoError(t, err)
	assert.Equal(t, "user-1", got.UserID)
}

func TestStore_LinkExternalIdentity(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	// 1. Validation error
	assert.Error(t, store.LinkExternalIdentity(ctx, dbo4sso.ExternalIdentity{}))

	now := time.Now().UTC()
	ident := dbo4sso.ExternalIdentity{
		Key: "id-link-1", Provider: const4sso.ProtocolOIDC, Issuer: "https://idp.test", Subject: "sub-1",
		UserID: "user-1", SpaceIDs: []string{"sp-1"}, EmailAtLinkTime: "user@acme.test", LinkedAt: now,
	}

	// 2. Initial link
	require.NoError(t, store.LinkExternalIdentity(ctx, ident))

	// 3. Link again with same user, existing space AND new space (tests contains true and false)
	ident2 := ident
	ident2.SpaceIDs = []string{"sp-1", "sp-2"}
	require.NoError(t, store.LinkExternalIdentity(ctx, ident2))

	got, err := store.GetExternalIdentity(ctx, "id-link-1")
	require.NoError(t, err)
	assert.Equal(t, []string{"sp-1", "sp-2"}, got.SpaceIDs)

	// 4. Tx get error
	failErr := errors.New("link tx error")
	mDB := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				getErr:               failErr,
			}
		},
	}
	sErr, _ := NewStore(mDB)
	assert.ErrorIs(t, sErr.LinkExternalIdentity(ctx, ident), failErr)
}

func TestStore_Exchange(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	// 1. PutExchange validation error
	assert.Error(t, store.PutExchange(ctx, dbo4sso.Exchange{}))

	// 2. PutExchange success
	now := time.Now().UTC()
	exch := dbo4sso.Exchange{
		CodeHash: "hash-code", UserID: "uid-1", SpaceID: "sp-1", Issuer: "https://idp.test",
		Protocol: const4sso.ProtocolOIDC, BrowserBindingHash: "binding",
		CreatedAt: now, ExpiresAt: now.Add(5 * time.Minute),
	}
	require.NoError(t, store.PutExchange(ctx, exch))

	// Duplicate
	err := store.PutExchange(ctx, exch)
	assert.EqualError(t, err, "SSO single-use record already exists")

	// 3. ConsumeExchange
	consumed, err := store.ConsumeExchange(ctx, "hash-code")
	require.NoError(t, err)
	assert.Equal(t, "uid-1", consumed.UserID)

	// Second consume -> not found / invalid flow
	_, err = store.ConsumeExchange(ctx, "hash-code")
	assert.ErrorIs(t, err, facade4sso.ErrInvalidFlow)

	// ConsumeExchange tx error
	failErr := errors.New("consume exchange error")
	mDB := mockDB{
		DB: memDB,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{
				ReadwriteTransaction: tx,
				getErr:               failErr,
			}
		},
	}
	sErr, _ := NewStore(mDB)
	_, err = sErr.ConsumeExchange(ctx, "some-code")
	assert.ErrorIs(t, err, failErr)
}

func TestStore_AppendAudit(t *testing.T) {
	ctx := context.Background()
	memDB := sneatcoretesting.NewMemoryDB()
	store, _ := NewStore(memDB)

	// Validation error
	assert.Error(t, store.AppendAudit(ctx, dbo4sso.AuditEvent{}))

	now := time.Now().UTC()
	event := dbo4sso.AuditEvent{
		ID: "audit-1", SpaceID: "sp-1", Type: "login", Outcome: "success", CreatedAt: now,
	}
	require.NoError(t, store.AppendAudit(ctx, event))

	// Duplicate
	err := store.AppendAudit(ctx, event)
	assert.EqualError(t, err, "SSO single-use record already exists")
}

func TestStore_Get_GenericError(t *testing.T) {
	ctx := context.Background()
	failErr := errors.New("generic getter failure")
	mDB := mockDB{
		DB:     sneatcoretesting.NewMemoryDB(),
		getErr: failErr,
	}
	store, _ := NewStore(mDB)
	_, err := store.GetDomainRoute(ctx, "anything")
	assert.ErrorIs(t, err, failErr)
}
