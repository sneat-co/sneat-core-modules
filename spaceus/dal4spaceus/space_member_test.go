package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func runRequireSpaceMember(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, userID string) (params *SpaceWorkerParams, err error) {
	t.Helper()
	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		params = NewSpaceWorkerParams(facade.NewUserContext(userID), spaceID)
		return params.RequireSpaceMember(ctx, tx)
	})
	return params, err
}

// The point of RequireSpaceMember: unlike AuthorizeSpaceAccess it does NOT
// admit a non-member to a system Space.
func TestSpaceWorkerParams_RequireSpaceMember(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_sys", coretypes.SpaceTypeSystem, []string{"member"})
	seedAuthzTestSpace(t, db, "s_family", coretypes.SpaceTypeFamily, []string{"member"})

	for _, spaceID := range []coretypes.SpaceID{"s_sys", "s_family"} {
		t.Run(string(spaceID)+"/member_is_allowed_and_space_is_loaded_once", func(t *testing.T) {
			params, err := runRequireSpaceMember(t, db, spaceID, "member")
			require.NoError(t, err)
			require.True(t, params.spaceRecordLoaded)
		})
		t.Run(string(spaceID)+"/non_member_is_refused", func(t *testing.T) {
			_, err := runRequireSpaceMember(t, db, spaceID, "outsider")
			require.ErrorIs(t, err, ErrNotSpaceMember)
			require.Same(t, ErrNotSpaceMember, err, "the refusal must come back unwrapped")
		})
	}

	t.Run("system_space_differs_from_AuthorizeSpaceAccess", func(t *testing.T) {
		_, err := runAuthorizeSpaceAccess(t, db, "s_sys", "outsider")
		require.NoError(t, err, "AuthorizeSpaceAccess keeps admitting any signed-in user to a system Space")
	})

	// Carbon review F3 round 2: the exact raw ID must be in UserIDs. TrimSpace
	// only detects a blank ID, so " member " must not be admitted as "member".
	t.Run("padded_id_is_refused", func(t *testing.T) {
		_, err := runRequireSpaceMember(t, db, "s_family", " member ")
		require.ErrorIs(t, err, ErrNotSpaceMember)
		require.Same(t, ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	})

	t.Run("missing_space_gets_the_same_answer", func(t *testing.T) {
		_, err := runRequireSpaceMember(t, db, "s_no_such_space", "outsider")
		require.ErrorIs(t, err, ErrNotSpaceMember)
		require.Same(t, ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	})

	// One sentinel: the ordinary-Space refusal IS ErrNotSpaceMember.
	t.Run("authorizeSpaceAccess_returns_the_sentinel", func(t *testing.T) {
		_, err := runAuthorizeSpaceAccess(t, db, "s_family", "outsider")
		require.ErrorIs(t, err, ErrNotSpaceMember)
		require.Same(t, ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	})

	for name, userID := range map[string]string{"empty": "", "blank": "  \t "} {
		t.Run(name+"_user_is_refused_before_any_read", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			tx := mock_dal.NewMockReadwriteTransaction(ctrl) // no expectations: any read fails the test
			params := NewSpaceWorkerParams(userIDOf(userID), "s_sys")
			err := params.RequireSpaceMember(context.Background(), tx)
			require.True(t, errors.Is(err, facade.ErrUnauthorized), "got: %v", err)
			require.NotErrorIs(t, err, ErrNotSpaceMember)
		})
	}

	t.Run("load_failure_is_returned", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		loadErr := errors.New("load failed")
		tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(loadErr)
		params := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_sys")
		err := params.RequireSpaceMember(context.Background(), tx)
		require.ErrorIs(t, err, loadErr)
		require.False(t, errors.Is(err, facade.ErrUnauthorized))
	})
}

func TestAsSpaceMemberRefusal(t *testing.T) {
	require.Nil(t, AsSpaceMemberRefusal(nil))
	other := errors.New("other")
	require.Equal(t, other, AsSpaceMemberRefusal(other))
	wrapped := fmt.Errorf("failed to execute space worker: %w", ErrNotSpaceMember)
	require.Equal(t, ErrNotSpaceMember, AsSpaceMemberRefusal(wrapped))
}

func TestRunSpaceMemberWorker(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_sys_run", coretypes.SpaceTypeSystem, []string{"member"})
	run := func(userID string) (ran bool, err error) {
		ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), db), facade.NewUserContext(userID))
		err = RunSpaceMemberWorker(ctx, "s_sys_run", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
			ran = true
			return nil
		})
		return ran, err
	}

	ran, err := run("outsider")
	require.ErrorIs(t, err, ErrNotSpaceMember, "refusal comes back unwrapped")
	require.False(t, ran, "the worker must not run for a non-member")

	ran, err = run("member")
	require.NoError(t, err)
	require.True(t, ran)
}

// readRecordingDB records the key of every record read inside a transaction.
type readRecordingDB struct {
	dal.DB
	reads *[]string
}

func (d readRecordingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, readRecordingTx{ReadwriteTransaction: tx, reads: d.reads})
	}, options...)
}

type readRecordingTx struct {
	dal.ReadwriteTransaction
	reads *[]string
}

func (t readRecordingTx) Get(ctx context.Context, r record.Record) error {
	*t.reads = append(*t.reads, r.Key().String())
	return t.ReadwriteTransaction.Get(ctx, r)
}

func (t readRecordingTx) GetMulti(ctx context.Context, records []record.Record) error {
	for _, r := range records {
		*t.reads = append(*t.reads, r.Key().String())
	}
	return t.ReadwriteTransaction.GetMulti(ctx, records)
}

// Carbon review F2.1 on sneat-co/sneat-core-modules#413: with no worker, no
// owning extension authorizes the delete, and a system Space admits any
// signed-in user, so DeleteSpaceItem let a non-member delete its items.
// (Ordinary Spaces are refused by the runner before the transaction, so only
// the system Space exercises the nil-worker check.)
func TestDeleteSpaceItem_NilWorkerRequiresMembership(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_del", coretypes.SpaceTypeSystem, []string{"member"})
	itemKey := dbo4spaceus.NewSpaceModuleItemKey("s_del", "mod1", "items", "victim")
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, dbo4spaceus.NewSpaceModuleEntry("s_del", "mod1", &dummyModuleDbo{}).Record); err != nil {
			return err
		}
		return tx.Set(ctx, record.NewDataWithID("victim", itemKey, &dummyItemDbo{}).Record)
	}))
	var reads []string
	deleteAs := func(userID string) error {
		reads = nil
		ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), readRecordingDB{DB: db, reads: &reads}), facade.NewUserContext(userID))
		req := dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s_del"}, ID: "victim"}
		return DeleteSpaceItem(ctx, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, nil, nil)
	}
	itemExists := func() bool {
		item := record.NewDataWithID("victim", itemKey, &dummyItemDbo{})
		err := db.Get(context.Background(), item.Record)
		require.True(t, err == nil || record.IsNotFound(err), "got: %v", err)
		return err == nil
	}

	require.ErrorIs(t, deleteAs("outsider"), ErrNotSpaceMember)

	require.Same(t, ErrNotSpaceMember, deleteAs("outsider"), "the refusal must come back unwrapped")
	require.NotContains(t, reads, itemKey.String(), "the item record must not be read for an outsider")
	require.True(t, itemExists(), "a non-member must not delete the item")

	require.NoError(t, deleteAs("member"))
	require.Contains(t, reads, itemKey.String())
	require.False(t, itemExists())
}

// The runner loads the Space and module entry in the transaction; the delete
// worker must not read either a second time.
func TestDeleteSpaceItem_ReadsEachRecordOnce(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_del_once", coretypes.SpaceTypeSystem, []string{"member"})
	itemKey := dbo4spaceus.NewSpaceModuleItemKey("s_del_once", "mod1", "items", "victim")
	moduleRecord := dbo4spaceus.NewSpaceModuleEntry("s_del_once", "mod1", &dummyModuleDbo{}).Record
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, moduleRecord); err != nil {
			return err
		}
		return tx.Set(ctx, record.NewDataWithID("victim", itemKey, &dummyItemDbo{}).Record)
	}))
	var reads []string
	ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), readRecordingDB{DB: db, reads: &reads}), facade.NewUserContext("member"))
	req := dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s_del_once"}, ID: "victim"}
	require.NoError(t, DeleteSpaceItem(ctx, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, nil, nil))

	spaceKey := dbo4spaceus.NewSpaceKey("s_del_once").String()
	count := map[string]int{}
	for _, k := range reads {
		count[k]++
	}
	require.Equal(t, 1, count[spaceKey], "the Space key must be read exactly once; reads: %v", reads)
	require.Equal(t, 1, count[itemKey.String()], "reads: %v", reads)
	require.Equal(t, 1, count[moduleRecord.Key().String()], "reads: %v", reads)
	require.Len(t, count, 3, "only the Space, module and item keys are read; reads: %v", reads)
}

// A module entry that was never written must still refuse the delete with a
// not-found error, and write nothing. The removed tx.Get did the same in
// production: dalgo2firestore's single Get returns the Firestore NotFound
// status as a dal not-found error (only GetMulti, which the runner uses,
// tolerates a missing document). The in-memory database behaves alike: its
// GetMulti tolerates not-found and its Get returns it.
func TestDeleteSpaceItem_MissingModuleEntryIsRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_del_nomod", coretypes.SpaceTypeSystem, []string{"member"})
	itemKey := dbo4spaceus.NewSpaceModuleItemKey("s_del_nomod", "mod1", "items", "victim")
	moduleKey := dbo4spaceus.NewSpaceModuleEntry("s_del_nomod", "mod1", &dummyModuleDbo{}).Record.Key()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewDataWithID("victim", itemKey, &dummyItemDbo{}).Record)
	}))
	var reads []string
	ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), readRecordingDB{DB: db, reads: &reads}), facade.NewUserContext("member"))
	req := dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s_del_nomod"}, ID: "victim"}

	err := DeleteSpaceItem(ctx, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, nil, nil)
	require.Error(t, err)
	require.True(t, record.IsNotFound(err), "got: %v", err)
	require.ErrorIs(t, err, record.ErrRecordNotFound)

	item := record.NewDataWithID("victim", itemKey, &dummyItemDbo{})
	require.NoError(t, db.Get(context.Background(), item.Record), "the item must not be deleted")
	module := record.NewDataWithID("mod1", moduleKey, &dummyModuleDbo{})
	require.True(t, record.IsNotFound(db.Get(context.Background(), module.Record)), "nothing may be written to the module entry")

	n := 0
	for _, k := range reads {
		if k == moduleKey.String() {
			n++
		}
	}
	require.Equal(t, 1, n, "the module entry is read exactly once; reads: %v", reads)
}

// vanishingSpaceDB deletes the Space just before each transaction starts, so
// the pre-transaction read sees it and the transactional load does not.
type vanishingSpaceDB struct {
	dal.DB
	spaceKey *record.Key
}

func (d vanishingSpaceDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	if err := d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(ctx, d.spaceKey)
	}); err != nil {
		return err
	}
	return d.DB.RunReadwriteTransaction(ctx, f, options...)
}

// A Space that is gone by the time the transaction loads it must refuse the
// delete inside the transaction, even when an owning extension's worker is set.
// The answer is the non-member refusal, the same as for a Space that was
// already missing at the early check, so it does not reveal which it was.
func TestDeleteSpaceItem_SpaceMissingInTransactionIsRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, "s_del_nospace", coretypes.SpaceTypeFamily, []string{"member"})
	itemKey := dbo4spaceus.NewSpaceModuleItemKey("s_del_nospace", "mod1", "items", "victim")
	moduleRecord := dbo4spaceus.NewSpaceModuleEntry("s_del_nospace", "mod1", &dummyModuleDbo{}).Record
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, moduleRecord); err != nil {
			return err
		}
		return tx.Set(ctx, record.NewDataWithID("victim", itemKey, &dummyItemDbo{}).Record)
	}))
	spaceKey := dbo4spaceus.NewSpaceKey("s_del_nospace")
	var reads []string
	ctx := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), readRecordingDB{DB: vanishingSpaceDB{DB: db, spaceKey: spaceKey}, reads: &reads}), facade.NewUserContext("member"))
	req := dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s_del_nospace"}, ID: "victim"}
	workerRan := false
	worker := func(facade.ContextWithUser, dal.ReadwriteTransaction, *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
		workerRan = true
		return nil
	}

	err := DeleteSpaceItem(ctx, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, nil, worker)
	require.Equal(t, ErrNotSpaceMember, err)
	require.False(t, workerRan)

	item := record.NewDataWithID("victim", itemKey, &dummyItemDbo{})
	require.NoError(t, db.Get(context.Background(), item.Record), "the item must not be deleted")
	n := 0
	for _, k := range reads {
		if k == spaceKey.String() {
			n++
		}
	}
	require.Equal(t, 1, n, "the Space key is read exactly once; reads: %v", reads)
}

// Params that were never loaded in the transaction must be refused, not panic
// in Record.Exists().
func TestDeleteSpaceItemTxWorker_RefusesParamsThatWereNeverLoaded(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		spaceParams := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_unloaded")
		moduleParams := NewSpaceModuleWorkerParams[*dummyModuleDbo]("mod1", spaceParams, &dummyModuleDbo{})
		params := &SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]{ModuleSpaceWorkerParams: moduleParams}
		worker := func(facade.ContextWithUser, dal.ReadwriteTransaction, *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
			return nil
		}
		require.NotPanics(t, func() {
			err := deleteSpaceItemTxWorker[*dummyModuleDbo, *dummyItemDbo](facade.NewContextWithUser(ctx, facade.NewUserContext("member")), tx, params, nil, worker)
			require.ErrorContains(t, err, "must be loaded")
		})
		return nil
	})
	require.NoError(t, err)
}

// A Space whose transactional load failed (not merely not found) is refused
// with that failure.
func TestDeleteSpaceItemTxWorker_RefusesASpaceThatFailedToLoad(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		spaceParams := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_failed")
		moduleParams := NewSpaceModuleWorkerParams[*dummyModuleDbo]("mod1", spaceParams, &dummyModuleDbo{})
		params := &SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]{ModuleSpaceWorkerParams: moduleParams}
		params.spaceRecordLoaded, params.spaceModuleRecordLoaded = true, true
		params.Space.Record.SetError(errors.New("space load failed"))
		worker := func(facade.ContextWithUser, dal.ReadwriteTransaction, *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
			return nil
		}
		err := deleteSpaceItemTxWorker[*dummyModuleDbo, *dummyItemDbo](facade.NewContextWithUser(ctx, facade.NewUserContext("member")), tx, params, nil, worker)
		require.ErrorContains(t, err, "space load failed")
		return nil
	})
	require.NoError(t, err)
}

// The runner refuses a missing Space first; should params for one still get
// here, the delete is refused as not found.
func TestDeleteSpaceItemTxWorker_RefusesAMissingSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		spaceParams := NewSpaceWorkerParams(facade.NewUserContext("member"), "s_missing")
		moduleParams := NewSpaceModuleWorkerParams[*dummyModuleDbo]("mod1", spaceParams, &dummyModuleDbo{})
		params := &SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]{ModuleSpaceWorkerParams: moduleParams}
		require.NoError(t, moduleParams.loadSpaceAndModuleRecords(ctx, tx))
		worker := func(facade.ContextWithUser, dal.ReadwriteTransaction, *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
			t.Fatal("the worker must not run for a missing Space")
			return nil
		}
		err := deleteSpaceItemTxWorker[*dummyModuleDbo, *dummyItemDbo](facade.NewContextWithUser(ctx, facade.NewUserContext("member")), tx, params, nil, worker)
		require.ErrorIs(t, err, record.ErrRecordNotFound)
		return nil
	})
	require.NoError(t, err)
}
