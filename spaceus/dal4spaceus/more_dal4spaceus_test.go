package dal4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

type dummyModuleDbo struct {
	ValErr error
}

func (d *dummyModuleDbo) Validate() error {
	return d.ValErr
}

type dummyItemDbo struct {
	ValErr error
}

func (d *dummyItemDbo) Validate() error {
	return d.ValErr
}

func validSpaceDbo(userID string) *dbo4spaceus.SpaceDbo {
	now := time.Now()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = coretypes.SpaceTypeGroup
	dbo.Status = dbmodels.StatusActive
	dbo.UserIDs = []string{userID}
	dbo.CreatedBy = userID
	dbo.CreatedAt = now
	dbo.UpdatedBy = userID
	dbo.UpdatedAt = now
	dbo.Version = 1
	return dbo
}

func TestTxUpdateSpaceAndModule(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. txUpdateSpace with invalid space
	invalidSpace := dbo4spaceus.NewSpaceEntry("space1")
	invalidSpace.Data = &dbo4spaceus.SpaceDbo{} // missing required fields
	err := txUpdateSpace(ctx, tx, time.Now(), invalidSpace, nil)
	assert.Error(t, err)

	// 2. txUpdateSpace with valid space - mock txUpdate
	origTxUpdate := txUpdate
	defer func() { txUpdate = origTxUpdate }()

	var txUpdateCalled bool
	txUpdate = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, data []update.Update, opts ...dal.Precondition) error {
		txUpdateCalled = true
		return nil
	}

	validSpace := dbo4spaceus.NewSpaceEntryWithDbo("space1", validSpaceDbo("user1"))
	err = txUpdateSpace(ctx, tx, time.Now(), validSpace, nil)
	assert.NoError(t, err)
	assert.True(t, txUpdateCalled)

	// 3. txUpdateSpaceModule with non-existing record
	spaceModKey := dbo4spaceus.NewSpaceModuleKey("space1", "testmod")
	modEntry := record.NewDataWithID[coretypes.ExtID, *dummyModuleDbo]("testmod", spaceModKey, &dummyModuleDbo{})
	modEntry.Record.SetError(record.ErrRecordNotFound)
	err = txUpdateSpaceModule(ctx, tx, time.Now(), modEntry, nil)
	assert.Error(t, err)

	// 4. txUpdateSpaceModule with existing record
	modEntry.Record.SetError(nil)
	txUpdateCalled = false
	err = txUpdateSpaceModule(ctx, tx, time.Now(), modEntry, nil)
	assert.NoError(t, err)
	assert.True(t, txUpdateCalled)
}

func TestSpaceModuleItemKeyGenerator(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. tx == nil panics
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil tx")
			}
		}()
		_, _, _ = GenerateNewSpaceModuleItemKey(ctx, nil, "s1", "m1", "c1", 10, 3)
	}()

	// 2. length <= 0 returns error from newSpaceModuleItemID (line 28)
	_, _, err := GenerateNewSpaceModuleItemKey(ctx, tx, "s1", "m1", "c1", 0, 3)
	assert.Error(t, err)

	// 3. randRead error (line 59)
	origRandRead := randRead
	defer func() { randRead = origRandRead }()
	randRead = func(b []byte) (int, error) {
		return 0, errors.New("simulated rand error")
	}
	_, err = newSpaceModuleItemID(10)
	assert.Error(t, err)
}

func TestModuleSpaceWorkerBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	ctx := facade.NewContextWithUserID(context.Background(), "user1")

	// 1. RunModuleSpaceWorkerNoUpdates arg validations
	// data is nil -> panic
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil data")
			}
		}()
		_ = RunModuleSpaceWorkerNoUpdates[*dummyModuleDbo](ctx, tx, "s1", "m1", nil, nil)
	}()

	// moduleID is empty -> panic
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for empty moduleID")
			}
		}()
		_ = RunModuleSpaceWorkerNoUpdates(ctx, tx, "s1", "", &dummyModuleDbo{}, nil)
	}()

	// spaceID is empty -> returns error
	err := RunModuleSpaceWorkerNoUpdates(ctx, tx, "", "m1", &dummyModuleDbo{}, nil)
	assert.Error(t, err)

	// worker is nil -> panic
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil worker")
			}
		}()
		_ = RunModuleSpaceWorkerNoUpdates(ctx, tx, "s1", "m1", &dummyModuleDbo{}, nil)
	}()

	// valid RunModuleSpaceWorkerNoUpdates
	var noUpdatesWorkerCalled bool
	err = RunModuleSpaceWorkerNoUpdates(ctx, tx, "s1", "m1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		noUpdatesWorkerCalled = true
		return nil
	})
	assert.NoError(t, err)
	assert.True(t, noUpdatesWorkerCalled)

	// 2. RunModuleSpaceWorkerTx
	// spaceID empty -> error
	err = RunModuleSpaceWorkerTx(ctx, tx, "", "m1", &dummyModuleDbo{}, nil)
	assert.Error(t, err)

	// loadSpaceRecord fails
	tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("db error")).Times(1)
	err = RunModuleSpaceWorkerTx(ctx, tx, "space1", "m1", &dummyModuleDbo{}, nil)
	assert.Error(t, err)
}

func TestSpaceWorkerLoadAndGetRecords(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. loadSpaceRecord second time: spaceRecordLoaded == true -> returns nil
	params := NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.spaceRecordLoaded = true
	err := params.loadSpaceRecord(ctx, tx)
	assert.NoError(t, err)

	// 2. loadSpaceRecord with invalid Space.Data -> logs to monitoring, returns nil
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	tx.EXPECT().GetMulti(ctx, gomock.Any()).Do(func(ctx context.Context, records []record.Record) error {
		for _, r := range records {
			r.SetError(nil)
		}
		// space data is invalid
		params.Space.Data = &dbo4spaceus.SpaceDbo{}
		return nil
	}).Times(1)
	err = params.loadSpaceRecord(ctx, tx)
	assert.NoError(t, err)

	// 3. GetRecords: tx.GetMulti returns error
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	tx.EXPECT().GetMulti(ctx, gomock.Any()).Return(errors.New("getmulti fail")).Times(1)
	err = params.GetRecords(ctx, tx)
	assert.Error(t, err)

	// 4. GetRecords: space record does not exist
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	tx.EXPECT().GetMulti(ctx, gomock.Any()).Do(func(ctx context.Context, records []record.Record) error {
		for _, r := range records {
			r.SetError(record.ErrRecordNotFound)
		}
		return nil
	}).Times(1)
	err = params.GetRecords(ctx, tx)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "space record does not exist")
}

func TestRunSpaceWorkerRunnersAndApplyUpdates(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "user1")
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. RunSpaceWorkerWithUserContext with empty spaceID
	err := RunSpaceWorkerWithUserContext(ctx, "", nil)
	assert.Error(t, err)

	// 2. runSpaceWorker with empty spaceID
	err = runSpaceWorker(ctx, "", nil)
	assert.Error(t, err)

	// 3. runSpaceWorker with valid db and spaceID
	memDB := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, memDB, "space1", coretypes.SpaceTypeGroup, []string{"user1"})
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), ctx.User())

	var workerRun bool
	err = runSpaceWorker(ctxWithDB, "space1", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		workerRun = true
		return nil
	})
	assert.NoError(t, err)
	assert.True(t, workerRun)

	// 4. runSpaceWorkerTx with beforeWorker error
	params := NewSpaceWorkerParams(ctx.User(), "space1")
	err = runSpaceWorkerTx(ctx, tx, params, func(ctx context.Context) error {
		return errors.New("beforeWorker error")
	}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		return nil
	})
	assert.Error(t, err)

	// 5. runSpaceWorkerTx with worker error
	err = runSpaceWorkerTx(ctx, tx, params, nil, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		return errors.New("worker failed")
	})
	assert.Error(t, err)

	// 6. runSpaceWorkerTx with nil Record in RecordUpdates -> panics
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil Record in RecordUpdates")
			}
		}()
		_ = runSpaceWorkerTx(ctx, tx, params, nil, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
			params.RecordUpdates = []record.Updates{{Record: nil}}
			return nil
		})
	}()

	// 7. applyRecordUpdates with nil Record -> panics
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil Record in applyRecordUpdates")
			}
		}()
		_ = applyRecordUpdates(context.Background(), tx, []record.Updates{{Record: nil}})
	}()

	// 8. applyRecordUpdates with tx.Update error (testing both fieldName and fieldPath)
	dummyRec := record.NewRecord(record.NewKeyWithID("kind", "id"))
	tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("update err")).Times(1)
	err = applyRecordUpdates(context.Background(), tx, []record.Updates{{
		Record: dummyRec,
		Updates: []update.Update{
			update.ByFieldName("field1", "val1"),
			update.ByFieldPath([]string{"nested", "path"}, "val2"),
		},
	}})
	assert.Error(t, err)
}

func TestApplySpaceUpdatesBranches(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. len(SpaceUpdates) == 0 && !HasChanged() -> returns nil
	params := NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	err := applySpaceUpdates(ctx, tx, params)
	assert.NoError(t, err)

	// 2. Space.Record.Error() != nil -> returns error
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	params.Space.Record.SetError(errors.New("record err"))
	err = applySpaceUpdates(ctx, tx, params)
	assert.Error(t, err)

	// 3. !HasChanged() when SpaceUpdates > 0 -> returns error
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	// Record error is nil, HasChanged is false
	err = applySpaceUpdates(ctx, tx, params)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "space record should be marked as changed")

	// 4. Data.Validate() error
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	params.Space.Data = &dbo4spaceus.SpaceDbo{} // changed, but invalid
	params.Space.Record.MarkAsChanged()
	err = applySpaceUpdates(ctx, tx, params)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "space record is not valid")

	// 5. !Space.Record.Exists() -> tx.Insert
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	params.Space.Data = validSpaceDbo("user1")
	params.Space.Record.MarkAsChanged()
	params.Space.Record.SetError(record.ErrRecordNotFound)
	tx.EXPECT().Insert(ctx, params.Space.Record).Return(nil).Times(1)
	err = applySpaceUpdates(ctx, tx, params)
	assert.NoError(t, err)

	// 6. Space.Record.Exists() and len(SpaceUpdates) == 0 -> tx.Set
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.Space.Data = validSpaceDbo("user1")
	params.Space.Record.MarkAsChanged()
	params.Space.Record.SetError(nil)
	tx.EXPECT().Set(ctx, params.Space.Record).Return(nil).Times(1)
	err = applySpaceUpdates(ctx, tx, params)
	assert.NoError(t, err)

	// 7. Space.Record.Exists() and len(SpaceUpdates) > 0 -> TxUpdateSpace fails
	params = NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	params.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	params.Space.Data = validSpaceDbo("user1")
	params.Space.Record.MarkAsChanged()
	params.Space.Record.SetError(nil)
	origTxUpdate := txUpdate
	defer func() { txUpdate = origTxUpdate }()
	txUpdate = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, data []update.Update, opts ...dal.Precondition) error {
		return errors.New("txupdate failed")
	}
	err = applySpaceUpdates(ctx, tx, params)
	assert.Error(t, err)
}

func TestApplySpaceModuleUpdatesBranches(t *testing.T) {
	ctx := context.Background()
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. len(SpaceModuleUpdates) == 0 && !HasChanged() -> returns nil
	spaceParams := NewSpaceWorkerParams(facade.NewUserContext("user1"), "space1")
	modParams := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	err := applySpaceModuleUpdates(ctx, tx, modParams)
	assert.NoError(t, err)

	// 2. SpaceModuleEntry.Record.Error() != nil && !IsNotFound(err) -> returns error
	modParams = NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams.SpaceModuleUpdates = []update.Update{update.ByFieldName("f", "v")}
	modParams.SpaceModuleEntry.Record.SetError(errors.New("db err"))
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.Error(t, err)

	// 3. !HasChanged() -> returns error
	modParams = NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams.SpaceModuleUpdates = []update.Update{update.ByFieldName("f", "v")}
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "space module record should be marked as changed")

	// 4. Data.Validate() error -> returns error
	modParams = NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{ValErr: errors.New("val err")})
	modParams.SpaceModuleUpdates = []update.Update{update.ByFieldName("f", "v")}
	modParams.SpaceModuleEntry.Record.MarkAsChanged()
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "space module record is not valid")

	// 5. Exists() and len(SpaceModuleUpdates) == 0 -> tx.Set
	modParams = NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams.SpaceModuleEntry.Record.SetError(nil)
	modParams.SpaceModuleEntry.Record.MarkAsChanged()
	tx.EXPECT().Set(ctx, modParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.NoError(t, err)

	// 6. Exists() and len(SpaceModuleUpdates) > 0 -> txUpdateSpaceModule
	origTxUpdate := txUpdate
	defer func() { txUpdate = origTxUpdate }()
	txUpdate = func(ctx context.Context, tx dal.ReadwriteTransaction, key *record.Key, data []update.Update, opts ...dal.Precondition) error {
		return errors.New("txupdate module fail")
	}
	modParams.SpaceModuleUpdates = []update.Update{update.ByFieldName("f", "v")}
	modParams.SpaceModuleEntry.Record.SetError(nil)
	modParams.SpaceModuleEntry.Record.MarkAsChanged()
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.Error(t, err)

	// 7. !Exists() -> tx.Insert
	modParams = NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams.SpaceModuleUpdates = []update.Update{update.ByFieldName("f", "v")}
	modParams.SpaceModuleEntry.Record.SetError(record.ErrRecordNotFound)
	modParams.SpaceModuleEntry.Record.MarkAsChanged()
	tx.EXPECT().Insert(ctx, modParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	err = applySpaceModuleUpdates(ctx, tx, modParams)
	assert.NoError(t, err)
}

func TestCreateSpaceItemBranches(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "user1")
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	_ = tx

	// 1. worker == nil -> panics
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected panic for nil worker")
			}
		}()
		_ = CreateSpaceItem[*dummyModuleDbo](ctx, dto4spaceus.SpaceRequest{SpaceID: "s1"}, "m1", &dummyModuleDbo{}, nil)
	}()

	// 2. spaceRequest.Validate() error (empty spaceID)
	err := CreateSpaceItem(ctx, dto4spaceus.SpaceRequest{SpaceID: ""}, "m1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.Error(t, err)

	// 3. Run with DB:
	memDB := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, memDB, "space1", coretypes.SpaceTypeGroup, []string{"user1"})
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), ctx.User())

	// worker returns error
	err = CreateSpaceItem(ctxWithDB, dto4spaceus.SpaceRequest{SpaceID: "space1"}, "m1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return errors.New("item worker failed")
	})
	assert.Error(t, err)

	// space.Data.Validate() error after worker
	err = CreateSpaceItem(ctxWithDB, dto4spaceus.SpaceRequest{SpaceID: "space1"}, "m1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		spaceWorkerParams.Space.Data.Type = "" // invalidate
		return nil
	})
	assert.Error(t, err)

	// full success
	err = CreateSpaceItem(ctxWithDB, dto4spaceus.SpaceRequest{SpaceID: "space1"}, "m1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.NoError(t, err)
}

func TestSpaceItemWorker(t *testing.T) {
	ctx := facade.NewContextWithUserID(context.Background(), "user1")
	mockCtrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	// 1. NewMapBriefsAdapter
	adapter := NewMapBriefsAdapter(
		func(spaceModuleDbo *dummyModuleDbo) int { return 42 },
		func(spaceModuleDbo *dummyModuleDbo, id string) ([]update.Update, error) {
			return []update.Update{update.ByFieldName("briefDeleted", id)}, nil
		},
	)
	assert.Equal(t, 42, adapter.GetBriefsCount(&dummyModuleDbo{}))
	upds, err := adapter.DeleteBrief(&dummyModuleDbo{}, "item1")
	assert.NoError(t, err)
	assert.Equal(t, 1, len(upds))

	// 2. SpaceItemWorkerParams.GetRecords
	spaceParams := NewSpaceWorkerParams(ctx.User(), "space1")
	spaceParams.Space.Data.UserIDs = []string{"user1"}
	modParams := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	itemKey := dbo4spaceus.NewSpaceModuleItemKey("space1", "mod1", "items", "item1")
	itemParams := &SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]{
		ModuleSpaceWorkerParams: modParams,
		SpaceItem:               record.NewDataWithID("item1", itemKey, &dummyItemDbo{}),
	}
	tx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	err = itemParams.GetRecords(context.Background(), tx)
	assert.NoError(t, err)

	// 3. RunSpaceItemWorker with DB
	memDB := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, memDB, "space1", coretypes.SpaceTypeGroup, []string{"user1"})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		itemRec := record.NewDataWithID("item1", itemKey, &dummyItemDbo{})
		return tx.Set(c, itemRec.Record)
	})
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), ctx.User())

	req := dto4spaceus.SpaceItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
		ID:           "item1",
	}

	// worker returns error
	err = RunSpaceItemWorker(ctxWithDB, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
		return errors.New("space item worker fail")
	})
	assert.Error(t, err)

	// worker succeeds and sets SpaceItemUpdates
	err = RunSpaceItemWorker(ctxWithDB, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
		params.SpaceItemUpdates = []update.Update{update.ByFieldName("title", "New Title")}
		return nil
	})
	assert.NoError(t, err)

	// 4. DeleteSpaceItem and deleteSpaceItemTxWorker:
	// a. Space.Record fails to load
	txFailSpace := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txFailSpace.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("space get fail")).Times(1)
	err = deleteSpaceItemTxWorker(ctx, txFailSpace, itemParams, adapter, nil)
	assert.Error(t, err)

	// b. SpaceItem.Record fails to load (non-NotFound error)
	txFailItem := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txFailItem.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txFailItem.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(errors.New("item get fail")).Times(1)
	err = deleteSpaceItemTxWorker(ctx, txFailItem, itemParams, adapter, nil)
	assert.Error(t, err)

	// c. SpaceModuleEntry.Record fails to load
	txFailMod := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txFailMod.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txFailMod.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(record.ErrRecordNotFound).Times(1)
	txFailMod.EXPECT().Get(gomock.Any(), itemParams.SpaceModuleEntry.Record).Return(errors.New("mod get fail")).Times(1)
	err = deleteSpaceItemTxWorker(ctx, txFailMod, itemParams, adapter, nil)
	assert.Error(t, err)

	// d. worker != nil and returns error
	txWorkerErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txWorkerErr.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txWorkerErr.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(record.ErrRecordNotFound).Times(1)
	txWorkerErr.EXPECT().Get(gomock.Any(), itemParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	err = deleteSpaceItemTxWorker(ctx, txWorkerErr, itemParams, adapter, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
		return errors.New("custom worker fail")
	})
	assert.Error(t, err)

	// e. SpaceUpdates > 0: TxUpdateSpace error
	txSpaceUpdErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txSpaceUpdErr.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txSpaceUpdErr.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(record.ErrRecordNotFound).Times(1)
	txSpaceUpdErr.EXPECT().Get(gomock.Any(), itemParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	itemParams.SpaceUpdates = []update.Update{update.ByFieldName("f", "v")}
	itemParams.Space.Data = &dbo4spaceus.SpaceDbo{}   // invalid space -> TxUpdateSpace fails
	itemParams.Space.Data.UserIDs = []string{"user1"} // still a member: nil worker requires it
	err = deleteSpaceItemTxWorker(ctx, txSpaceUpdErr, itemParams, adapter, nil)
	assert.Error(t, err)
	itemParams.SpaceUpdates = nil

	// f. deleteBrief adapter error
	errAdapter := NewMapBriefsAdapter(
		func(*dummyModuleDbo) int { return 0 },
		func(*dummyModuleDbo, string) ([]update.Update, error) {
			return nil, errors.New("deleteBrief fail")
		},
	)
	txBriefErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txBriefErr.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txBriefErr.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(record.ErrRecordNotFound).Times(1)
	txBriefErr.EXPECT().Get(gomock.Any(), itemParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	err = deleteSpaceItemTxWorker(ctx, txBriefErr, itemParams, errAdapter, nil)
	assert.Error(t, err)

	// g. SpaceItem.Record.Exists() -> tx.Delete fails
	txDelErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txDelErr.EXPECT().Get(gomock.Any(), itemParams.Space.Record).Return(nil).Times(1)
	txDelErr.EXPECT().Get(gomock.Any(), itemParams.SpaceItem.Record).Return(nil).Times(1)
	txDelErr.EXPECT().Get(gomock.Any(), itemParams.SpaceModuleEntry.Record).Return(nil).Times(1)
	txDelErr.EXPECT().Delete(gomock.Any(), itemParams.SpaceItem.Key).Return(errors.New("delete item fail")).Times(1)
	itemParams.SpaceItem.Record.SetError(nil)
	err = deleteSpaceItemTxWorker(ctx, txDelErr, itemParams, adapter, nil)
	assert.Error(t, err)

	// h. Full success with DeleteSpaceItem via DB
	memDB2 := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, memDB2, "space1", coretypes.SpaceTypeGroup, []string{"user1"})
	modEntry := dbo4spaceus.NewSpaceModuleEntry("space1", "mod1", &dummyModuleDbo{})
	_ = memDB2.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, modEntry.Record)
	})
	ctxWithDB2 := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB2), ctx.User())
	err = DeleteSpaceItem(ctxWithDB2, req, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, nil, nil)
	assert.NoError(t, err)
}

func TestDal4SpaceusFinalCoverage(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	userCtx := facade.NewUserContext("user1")
	ctx := facade.NewContextWithUser(context.Background(), userCtx)
	memDB := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, memDB, "space1", coretypes.SpaceTypeGroup, []string{"user1"})
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), ctx.User())

	// 1. loadSpaceAndModuleRecords:
	// a. len(records) == 0
	spaceParams := NewSpaceWorkerParams(ctx.User(), "space1")
	modParams := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams.spaceRecordLoaded = true
	modParams.spaceModuleRecordLoaded = true
	assert.NoError(t, modParams.loadSpaceAndModuleRecords(ctx, nil))

	// b. tx.GetMulti returns error
	modParams2 := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMock.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail")).Times(1)
	assert.Error(t, modParams2.loadSpaceAndModuleRecords(ctx, txMock))

	// c. validateErr != nil on space record
	modParams3 := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	txMock2 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMock2.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	modParams3.Space.Data = &dbo4spaceus.SpaceDbo{} // invalid space: Type is empty
	assert.NoError(t, modParams3.loadSpaceAndModuleRecords(ctx, txMock2))

	// 2. runModuleSpaceWorkerReadonlyTx worker error
	err := runModuleSpaceWorkerReadonlyTx(ctx, txMock, modParams, func(ctx context.Context, tx dal.ReadTransaction, p *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return errors.New("readonly worker err")
	})
	assert.Error(t, err)

	// 3. runModuleSpaceWorkerReadwriteTx:
	// a. worker == nil -> panic
	assert.Panics(t, func() {
		_ = runModuleSpaceWorkerReadwriteTx(ctx, txMock, modParams, nil)
	})

	// b. applySpaceModuleUpdates error
	modParams4 := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modParams4.SpaceModuleEntry.Record.MarkAsChanged()
	modParams4.SpaceModuleEntry.Record.SetError(nil) // Exists() == true
	modParams4.SpaceModuleUpdates = []update.Update{update.ByFieldName("invalid", "val")}
	txMock3 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMock3.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("update fail")).Times(1)
	err = runModuleSpaceWorkerReadwriteTx(ctx, txMock3, modParams4, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.Error(t, err)

	// 4. RunModuleSpaceWorkerWithUserCtx:
	// a. DB provider returns error
	ctxWithErrDB := facade.NewContextWithUser(facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		return nil, errors.New("db provider err")
	}), ctx.User())
	err = RunModuleSpaceWorkerWithUserCtx(ctxWithErrDB, "space1", "mod1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.Error(t, err)

	// b. db.Get outside tx fails (non-existent space)
	err = RunModuleSpaceWorkerWithUserCtx(ctxWithDB, "nonexistent", "mod1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.Error(t, err)

	// c. db tx fails in loadSpaceAndModuleRecords
	mockDB := mock_dal.NewMockBackend(mockCtrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec record.Record) error {
		sp := rec.Data().(*dbo4spaceus.SpaceDbo)
		sp.Type = coretypes.SpaceTypeGroup
		sp.UserIDs = []string{"user1"}
		return nil
	}).Times(1)
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("tx getmulti fail")).Times(1)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
		return f(ctx, mockTx)
	}).Times(1)
	ctxWithMockDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), ctx.User())
	err = RunModuleSpaceWorkerWithUserCtx(ctxWithMockDB, "space1", "mod1", &dummyModuleDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *ModuleSpaceWorkerParams[*dummyModuleDbo]) error {
		return nil
	})
	assert.Error(t, err)

	// 5. validateRunModuleSpaceWorkerArgs panics when data is nil
	assert.Panics(t, func() {
		_ = validateRunModuleSpaceWorkerArgs[SpaceModuleDbo]("space1", "mod1", nil)
	})

	// 6. RunSpaceItemWorker: tx.Update fails on non-existent item
	reqItem := dto4spaceus.SpaceItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
		ID:           "nonexistent-item",
	}
	err = RunSpaceItemWorker(ctxWithDB, reqItem, "mod1", &dummyModuleDbo{}, "items", &dummyItemDbo{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceItemWorkerParams[*dummyModuleDbo, *dummyItemDbo]) error {
		params.SpaceItemUpdates = []update.Update{update.ByFieldName("title", "New Title")}
		return nil
	})
	assert.Error(t, err)

	// 7. RunSpaceWorkerWithUserContext: happy path (covers line 209)
	err = RunSpaceWorkerWithUserContext(ctxWithDB, "space1", func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		return nil
	})
	assert.NoError(t, err)

	// 8. runSpaceWorkerTx:
	// a. applySpaceUpdates fails
	txMockSpace := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	spParams := NewSpaceWorkerParams(ctx.User(), "space1")
	spParams.SpaceUpdates = []update.Update{update.ByFieldName("title", "T")}
	spParams.Space.Data = &dbo4spaceus.SpaceDbo{} // invalid space -> TxUpdateSpace fails
	err = runSpaceWorkerTx(ctx, txMockSpace, spParams, nil, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		return nil
	})
	assert.Error(t, err)

	// b. applyRecordUpdates fails
	txMockRec := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockRec.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("record update fail")).Times(1)
	spParamsRec := NewSpaceWorkerParams(ctx.User(), "space1")
	spParamsRec.RecordUpdates = []record.Updates{
		{
			Record:  record.NewDataWithID("rec1", record.NewKeyWithID("recs", "rec1"), &dummyItemDbo{}).Record,
			Updates: []update.Update{update.ByFieldName("f", "v")},
		},
	}
	err = runSpaceWorkerTx(ctx, txMockRec, spParamsRec, nil, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) error {
		return nil
	})
	assert.Error(t, err)

	// 9. applySpaceModuleUpdates:
	// a. SpaceModuleEntry.Record.Exists() == true, len(params.SpaceModuleUpdates) == 0, tx.Set fails (lines 333-334)
	modPSet := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modPSet.SpaceModuleEntry.Record.MarkAsChanged()
	modPSet.SpaceModuleEntry.Record.SetError(nil) // Exists() == true
	txMockSet := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockSet.EXPECT().Set(gomock.Any(), modPSet.SpaceModuleEntry.Record).Return(errors.New("set fail")).Times(1)
	err = applySpaceModuleUpdates(ctx, txMockSet, modPSet)
	assert.Error(t, err)

	// b. SpaceModuleEntry.Record.Exists() == false, tx.Insert fails (lines 339-340)
	modPIns := NewSpaceModuleWorkerParams("mod1", spaceParams, &dummyModuleDbo{})
	modPIns.SpaceModuleEntry.Record.MarkAsChanged()
	modPIns.SpaceModuleEntry.Record.SetError(record.ErrRecordNotFound) // Exists() == false
	txMockIns := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockIns.EXPECT().Insert(gomock.Any(), modPIns.SpaceModuleEntry.Record).Return(errors.New("insert fail")).Times(1)
	err = applySpaceModuleUpdates(ctx, txMockIns, modPIns)
	assert.Error(t, err)
}
