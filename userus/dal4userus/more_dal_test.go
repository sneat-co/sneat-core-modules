// Copyright 2026 Sneat.app

package dal4userus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/media/models4media"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

type sampleExtDbo struct {
	Value string `json:"value"`
}

func (sampleExtDbo) Validate() error {
	return nil
}

type mockSpaceContacts struct {
	contactID string
	brief     *briefs4contactus.ContactBrief
}

func (m mockSpaceContacts) GetContactBriefByUserID(string) (string, *briefs4contactus.ContactBrief) {
	return m.contactID, m.brief
}

func createValidUserEntry(userID string) dbo4userus.UserEntry {
	user := dbo4userus.NewUserEntry(userID)
	user.Data.ContactBase = briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Gender:   "unknown",
			AgeGroup: "unknown",
			Names:    &person.NameFields{FirstName: "Test"},
		},
		Status: briefs4contactus.ContactStatusActive,
	}
	user.Data.CountryID = with.UnknownCountryID
	user.Data.CreatedAt = time.Now()
	user.Data.CreatedBy = userID
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	return user
}

func TestMediaTargetAdapter_ValidationAndErrors(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	adapter := MediaTargetAdapter{}

	// Invalid target
	badTargets := []models4media.Target{
		{Scope: "space", Type: "user", ID: "u1"},
		{Scope: models4media.TargetScopeRoot, Type: "space", ID: "u1"},
		{Scope: models4media.TargetScopeRoot, Type: "user", ID: ""},
	}
	for _, target := range badTargets {
		assert.Error(t, validateUserMediaTarget(target, "avatar"))
		_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := adapter.Current(ctx, tx, target, "avatar")
			assert.Error(t, err)
			assert.Error(t, adapter.Set(ctx, tx, target, "avatar", nil))
			return nil
		})
	}
	// Bad role
	validTarget := models4media.Target{Scope: models4media.TargetScopeRoot, Type: "user", ID: "u1"}
	assert.Error(t, validateUserMediaTarget(validTarget, "header"))

	// Current with non-existent user
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := adapter.Current(ctx, tx, validTarget, "avatar")
		assert.Error(t, err)
		return nil
	})
}

func TestUserExt(t *testing.T) {
	key := NewUserExtKey("u1", "ext1")
	require.NotNil(t, key)
	assert.Equal(t, coretypes.ExtID("ext1"), key.ID)

	data := &sampleExtDbo{Value: "val1"}
	entry := NewUserExtEntry("u1", "ext1", data)
	assert.Equal(t, data, entry.Data)
}

func TestUserGetByID(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	ctx = facade.WithSneatDB(ctx, db)

	// User not found
	user, err := GetUserByID(ctx, nil, "u1")
	assert.Error(t, err)
	assert.Equal(t, "u1", user.ID)

	// Insert valid user
	validUser := createValidUserEntry("u1")
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, validUser.Record)
	}))

	// Get with tx == nil (fetches from context DB)
	user, err = GetUserByID(ctx, nil, "u1")
	require.NoError(t, err)
	assert.Equal(t, "u1", user.ID)

	// Get with explicit tx
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := GetUser(ctx, tx, validUser)
		assert.NoError(t, err)
		return nil
	})

	// Get with DB error from context
	errCtx := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("db provider error")
	})
	assert.Error(t, GetUser(errCtx, nil, validUser))

	// GetUsersByIDs with DB error
	_, err = GetUsersByIDs(errCtx, []string{"u1"})
	assert.Error(t, err)
}

type mockTx struct {
	dal.ReadwriteTransaction
	getErr    error
	setErr    error
	updateErr error
	insertErr error
	getHook   func(rec record.Record) error
}

func (m mockTx) Get(ctx context.Context, rec record.Record) error {
	if m.getHook != nil {
		return m.getHook(rec)
	}
	if m.getErr != nil {
		return m.getErr
	}
	return m.ReadwriteTransaction.Get(ctx, rec)
}

func (m mockTx) Set(ctx context.Context, rec record.Record) error {
	if m.setErr != nil {
		return m.setErr
	}
	return m.ReadwriteTransaction.Set(ctx, rec)
}

func (m mockTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if m.updateErr != nil {
		return m.updateErr
	}
	return m.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (m mockTx) Insert(ctx context.Context, rec record.Record, options ...dal.InsertOption) error {
	if m.insertErr != nil {
		return m.insertErr
	}
	return m.ReadwriteTransaction.Insert(ctx, rec, options...)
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

type mockGetter struct {
	dal.ReadSession
	getFunc func(ctx context.Context, rec record.Record) error
}

func (m mockGetter) Get(ctx context.Context, rec record.Record) error {
	return m.getFunc(ctx, rec)
}

type mockMultiDB struct {
	dal.DB
	getMultiErr error
}

func (m mockMultiDB) GetMulti(ctx context.Context, records []record.Record) error {
	if m.getMultiErr != nil {
		return m.getMultiErr
	}
	return m.DB.GetMulti(ctx, records)
}

func TestUsers_TxMethodsAndContactID(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	ctx = facade.WithSneatDB(ctx, db)
	now := time.Now()

	// TxUpdateUser panics
	assert.Panics(t, func() {
		_ = TxUpdateUser(ctx, nil, now, record.NewKeyWithID("users", "u1"), nil)
	})
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		assert.Panics(t, func() {
			_ = TxUpdateUser(ctx, tx, now, nil, nil)
		})
		return nil
	})

	// Insert user first
	validUserTx := createValidUserEntry("u_tx")
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, validUserTx.Record)
	})

	// TxGetUsers with empty slice and non-empty slice
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		assert.NoError(t, TxGetUsers(ctx, tx, nil))
		assert.NoError(t, TxGetUsers(ctx, tx, []record.Record{}))
		uLoad := dbo4userus.NewUserEntry("u_tx")
		assert.NoError(t, TxGetUsers(ctx, tx, []record.Record{uLoad.Record}))
		return nil
	})

	// GetUserSpaceContactID: found in spaceContacts
	scFound := mockSpaceContacts{contactID: "c1", brief: &briefs4contactus.ContactBrief{}}
	cid, err := GetUserSpaceContactID(ctx, db, "u1", "s1", scFound)
	require.NoError(t, err)
	assert.Equal(t, "c1", cid)

	// GetUserSpaceContactID: not in spaceContacts, user not found
	scNotFound := mockSpaceContacts{}
	_, err = GetUserSpaceContactID(ctx, db, "u-nonexistent", "s1", scNotFound)
	assert.Error(t, err)

	// Insert user without space brief
	validUser := createValidUserEntry("u1")
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, validUser.Record)
	}))

	// Space brief not found
	_, err = GetUserSpaceContactID(ctx, db, "u1", "s1", scNotFound)
	assert.ErrorContains(t, err, "user's space brief is not found")

	// Space brief exists but empty UserContactID (via mockGetter)
	getterEmptyContact := mockGetter{
		ReadSession: db,
		getFunc: func(ctx context.Context, rec record.Record) error {
			user := rec.Data().(*dbo4userus.UserDbo)
			user.Spaces = map[string]*dbo4userus.UserSpaceBrief{
				"s1": {UserContactID: ""},
			}
			rec.SetError(nil)
			return nil
		},
	}
	_, err = GetUserSpaceContactID(ctx, getterEmptyContact, "u1", "s1", scNotFound)
	assert.ErrorContains(t, err, "has no value in 'userContactID' field")

	// Space brief has valid UserContactID (via mockGetter)
	getterWithContact := mockGetter{
		ReadSession: db,
		getFunc: func(ctx context.Context, rec record.Record) error {
			user := rec.Data().(*dbo4userus.UserDbo)
			user.Spaces = map[string]*dbo4userus.UserSpaceBrief{
				"s1": {UserContactID: "contact-123"},
			}
			rec.SetError(nil)
			return nil
		},
	}
	cid, err = GetUserSpaceContactID(ctx, getterWithContact, "u1", "s1", scNotFound)
	require.NoError(t, err)
	assert.Equal(t, "contact-123", cid)

	// GetUsersByIDs with DB GetMulti error
	mockDB := mockMultiDB{DB: db, getMultiErr: errors.New("multi get failed")}
	ctxMultiErr := facade.WithSneatDB(context.Background(), mockDB)
	_, err = GetUsersByIDs(ctxMultiErr, []string{"u1"})
	assert.ErrorContains(t, err, "multi get failed")
}

func TestRunUserWorker(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	ctx = facade.WithSneatDB(ctx, db)

	uCtx := facade.NewUserContext("u1")
	ctxWithUser := facade.NewContextWithUser(ctx, uCtx)

	// Panic on nil userCtx in RunUserWorkerTx
	assert.Panics(t, func() {
		_ = RunUserWorkerTx(ctxWithUser, nil, nil, false, nil)
	})

	// User record must exist but doesn't
	err := RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		return nil
	})
	assert.Error(t, err)

	// User record not found and userRecordMustExists = false -> creates new record (Insert)
	err = RunUserWorker(ctxWithUser, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		valid := createValidUserEntry("u1")
		*p.User.Data = *valid.Data
		p.User.Record.MarkAsChanged()
		return nil
	})
	require.NoError(t, err)

	// Worker returns error
	err = RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		return errors.New("worker failed")
	})
	assert.ErrorContains(t, err, "worker failed")

	// Worker leaves user invalid
	err = RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		p.User.Data.CountryID = "TOO_LONG"
		return nil
	})
	assert.ErrorContains(t, err, "user record is not valid after userWorker completion")

	// Worker marks as changed, existing record, len(UserUpdates) == 0 -> Set
	err = RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		p.User.Record.MarkAsChanged()
		return nil
	})
	require.NoError(t, err)

	// Worker marks as changed, existing record, len(UserUpdates) > 0 -> Update
	err = RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		p.User.Record.MarkAsChanged()
		p.UserUpdates = []update.Update{
			update.ByFieldName("title", "Mr"),
		}
		return nil
	})
	require.NoError(t, err)

	// Worker does NOT mark as changed, but len(UserUpdates) > 0 -> Error
	err = RunUserWorker(ctxWithUser, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
		p.UserUpdates = []update.Update{
			update.ByFieldName("title", "Mr"),
		}
		return nil
	})
	assert.ErrorContains(t, err, "user record is not marked as changed but there are updates to apply")

	// Direct tests on RunUserWorkerTx with mockTx
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// tx.Get error other than not found
		errTxGet := mockTx{ReadwriteTransaction: tx, getErr: errors.New("tx get failed")}
		err = RunUserWorkerTx(ctxWithUser, errTxGet, uCtx, false, func(facade.ContextWithUser, dal.ReadwriteTransaction, *UserWorkerParams) error { return nil })
		assert.ErrorContains(t, err, "tx get failed")

		// Invalid data on load
		errTxInvalid := mockTx{
			ReadwriteTransaction: tx,
			getHook: func(rec record.Record) error {
				u := rec.Data().(*dbo4userus.UserDbo)
				u.CountryID = "INVALID_COUNTRY_CODE_TOO_LONG"
				rec.SetError(nil)
				return nil
			},
		}
		err = RunUserWorkerTx(ctxWithUser, errTxInvalid, uCtx, true, func(facade.ContextWithUser, dal.ReadwriteTransaction, *UserWorkerParams) error { return nil })
		assert.ErrorContains(t, err, "user record loaded from DB is not valid")

		// TxUpdateUser failure
		errTxUpdate := mockTx{ReadwriteTransaction: tx, updateErr: errors.New("update user failed")}
		err = RunUserWorkerTx(ctxWithUser, errTxUpdate, uCtx, false, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
			valid := createValidUserEntry("u1")
			valid.Data.AccountContinuityID = p.User.Data.AccountContinuityID
			*p.User.Data = *valid.Data
			p.User.Record.SetError(nil)
			p.User.Record.MarkAsChanged()
			p.UserUpdates = []update.Update{update.ByFieldName("title", "Mr")}
			return nil
		})
		assert.ErrorContains(t, err, "update user failed")

		// tx.Set failure
		errTxSet := mockTx{ReadwriteTransaction: tx, setErr: errors.New("set user failed")}
		err = RunUserWorkerTx(ctxWithUser, errTxSet, uCtx, false, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
			valid := createValidUserEntry("u1")
			valid.Data.AccountContinuityID = p.User.Data.AccountContinuityID
			*p.User.Data = *valid.Data
			p.User.Record.SetError(nil)
			p.User.Record.MarkAsChanged()
			return nil
		})
		assert.ErrorContains(t, err, "set user failed")

		// tx.Insert failure
		errTxInsert := mockTx{ReadwriteTransaction: tx, insertErr: errors.New("insert user failed")}
		err = RunUserWorkerTx(ctxWithUser, errTxInsert, uCtx, false, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserWorkerParams) error {
			valid := createValidUserEntry("u1")
			valid.Data.AccountContinuityID = p.User.Data.AccountContinuityID
			*p.User.Data = *valid.Data
			p.User.Record.SetError(record.ErrRecordNotFound)
			p.User.Record.MarkAsChanged()
			return nil
		})
		assert.ErrorContains(t, err, "insert user failed")
		return nil
	})
}

func TestRunUserExtWorker(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	ctx = facade.WithSneatDB(ctx, db)

	uCtx := facade.NewUserContext("u1")
	ctxWithUser := facade.NewContextWithUser(ctx, uCtx)

	// 1. Worker error
	err := RunUserExtWorkerWithUserContext[sampleExtDbo](ctxWithUser, "ext1", &sampleExtDbo{}, func(c facade.ContextWithUser, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		return errors.New("ext worker failed")
	})
	assert.ErrorContains(t, err, "ext worker failed")

	// 2. Insert new ext record (!Exists && HasChanged)
	err = RunUserExtWorker[sampleExtDbo](ctx, "u1", "ext1", &sampleExtDbo{Value: "v1"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(record.ErrRecordNotFound)
		p.UserExt.Record.MarkAsChanged()
		return nil
	})
	require.NoError(t, err)

	// 3. Update existing ext record with Set (Exists && HasChanged && len(UserExtUpdates) == 0)
	err = RunUserExtWorker[sampleExtDbo](ctx, "u1", "ext1", &sampleExtDbo{Value: "v2"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(nil)
		p.UserExt.Record.MarkAsChanged()
		return nil
	})
	require.NoError(t, err)

	// 4. Update existing ext record with Update (Exists && HasChanged && len(UserExtUpdates) > 0)
	err = RunUserExtWorker[sampleExtDbo](ctx, "u1", "ext1", &sampleExtDbo{Value: "v3"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(nil)
		p.UserExt.Record.MarkAsChanged()
		p.UserExtUpdates = []update.Update{
			update.ByFieldName("value", "v3-updated"),
		}
		return nil
	})
	require.NoError(t, err)

	// 5. Not marked as changed but len(UserExtUpdates) > 0
	err = RunUserExtWorker[sampleExtDbo](ctx, "u1", "ext1", &sampleExtDbo{}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExtUpdates = []update.Update{
			update.ByFieldName("value", "bad"),
		}
		return nil
	})
	assert.ErrorContains(t, err, "len(params.UserExtUpdates) > 0 but params.UserExt.Record.HasChanged() == false")

	// 6. tx.Update error
	dbUpdateErr := mockTxDB{
		DB: db,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, updateErr: errors.New("ext update failed")}
		},
	}
	ctxUpdateErr := facade.WithSneatDB(context.Background(), dbUpdateErr)
	err = RunUserExtWorker[sampleExtDbo](ctxUpdateErr, "u1", "ext1", &sampleExtDbo{Value: "v"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(nil)
		p.UserExt.Record.MarkAsChanged()
		p.UserExtUpdates = []update.Update{update.ByFieldName("value", "v")}
		return nil
	})
	assert.ErrorContains(t, err, "failed to update user's extension record")

	// 7. tx.Set error
	dbSetErr := mockTxDB{
		DB: db,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, setErr: errors.New("ext set failed")}
		},
	}
	ctxSetErr := facade.WithSneatDB(context.Background(), dbSetErr)
	err = RunUserExtWorker[sampleExtDbo](ctxSetErr, "u1", "ext1", &sampleExtDbo{Value: "v"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(nil)
		p.UserExt.Record.MarkAsChanged()
		return nil
	})
	assert.ErrorContains(t, err, "failed to rewrite user's extension record")

	// 8. tx.Insert error
	dbInsertErr := mockTxDB{
		DB: db,
		txHook: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, insertErr: errors.New("ext insert failed")}
		},
	}
	ctxInsertErr := facade.WithSneatDB(context.Background(), dbInsertErr)
	err = RunUserExtWorker[sampleExtDbo](ctxInsertErr, "u1", "ext1", &sampleExtDbo{Value: "v"}, func(c context.Context, tx dal.ReadwriteTransaction, p *UserExtWorkerParams[sampleExtDbo]) error {
		p.UserExt.Record.SetError(record.ErrRecordNotFound)
		p.UserExt.Record.MarkAsChanged()
		return nil
	})
	assert.ErrorContains(t, err, "failed to insert user's extension record")
}
