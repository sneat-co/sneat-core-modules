package dal4spaceus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/core/coremodels"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

type fooModuleSpaceData struct {
	Int1 int
	Str1 string
}

func (fooModuleSpaceData) Validate() error {
	return nil
}

func TestRunModuleSpaceWorker(t *testing.T) {
	const userID = "user1"
	request := dto4spaceus.SpaceRequest{SpaceID: "space1"}
	const moduleID = "test_module"
	assertTxWorker := func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*fooModuleSpaceData]) (err error) {
		if err = params.GetRecords(ctx, tx, params.Space.Record); err != nil {
			return err
		}
		assert.NotNil(t, params)
		assert.NotNil(t, params.SpaceModuleEntry)
		assert.NotNil(t, params.SpaceModuleEntry.Record)
		assert.NotNil(t, params.SpaceModuleEntry.Data)
		assert.NotNil(t, params.SpaceModuleEntry.Record.Data())
		return nil
	}
	provider := func(ctx context.Context) (dal.DB, error) {
		ctrl := gomock.NewController(t)
		db := mock_dal.NewMockBackend(ctrl)
		db.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
		isContextWithUser := gomock.Cond(func(ctx context.Context) bool {
			return facade.GetUserContext(ctx) != nil
		})

		db.EXPECT().Get(isContextWithUser, gomock.Any()).DoAndReturn(func(ctx context.Context, record dalrecord.Record) error {
			record.SetError(nil)
			spaceDbo := record.Data().(*dbo4spaceus.SpaceDbo)
			spaceDbo.UserIDs = []string{userID}
			return nil
		})
		//var db2 dal.DB
		//db2.RunReadwriteTransaction()
		db.EXPECT().RunReadwriteTransaction(isContextWithUser, gomock.Any()).DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, options ...dal.TransactionOption) error {
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			//tx.EXPECT().Get(ctx, gomock.Any()).DoAndReturn(func(ctx context.Context, record record.Record) error {
			//	switch key := record.Key(); key.Collection() {
			//	case "spaces":
			//		record.SetError(nil)
			//		spaceDbo := record.Data().(*dbo4spaceus.SpaceDbo)
			//		spaceDbo.CreatedAt = time.Now()
			//		spaceDbo.CreatedBy = "test"
			//		spaceDbo.IncreaseVersion(spaceDbo.CreatedAt, spaceDbo.CreatedBy)
			//		spaceDbo.Type = coretypes.SpaceTypeFamily
			//		spaceDbo.CountryID = "UK"
			//		spaceDbo.Status = dbmodels.StatusActive
			//		spaceDbo.UserIDs = []string{user.ID}
			//	case "ext":
			//		record.SetError(nil)
			//	default:
			//		err := fmt.Errorf("unexpected Get(key=%+v)", key)
			//		record.SetError(err)
			//		return err
			//	}
			//	return nil
			//})
			// AnyTimes, because the number of GetMulti CALLS is not the property
			// under test and is no longer one: the runner now loads the space
			// record transactionally up front (per attempt), and the worker's
			// own GetRecords then fetches the module record. The property that
			// matters — the space DOCUMENT is read at most once — is asserted by
			// spaceGetCounter below, and still holds.
			spaceGetCounter := 0
			tx.EXPECT().GetMulti(isContextWithUser, gomock.Any()).DoAndReturn(func(ctx context.Context, records []dalrecord.Record) error {
				for _, record := range records {
					switch key := record.Key(); key.Collection() {
					case "spaces":
						if key.ID != "space1" {
							t.Errorf("unexpected space ID: %v", key.ID)
						}
						spaceGetCounter++
						if spaceGetCounter > 1 {
							return fmt.Errorf("duplicate call to get space record")
						}
						record.SetError(nil)
						spaceDbo := record.Data().(*dbo4spaceus.SpaceDbo)
						spaceDbo.CreatedAt = time.Now()
						spaceDbo.CreatedBy = "test"
						spaceDbo.IncreaseVersion(spaceDbo.CreatedAt, spaceDbo.CreatedBy)
						spaceDbo.Type = coretypes.SpaceTypeFamily
						spaceDbo.CountryID = "UK"
						spaceDbo.Status = dbmodels.StatusActive
						spaceDbo.UserIDs = []string{userID}
					case coremodels.ExtCollection:
						record.SetError(nil)
					default:
						err := fmt.Errorf("unexpected GetMulti(key=%+v)", key)
						record.SetError(err)
					}
				}
				return nil
			}).AnyTimes()
			return worker(ctx, tx)
		})
		return dal.NewDB(db), nil
	}
	ctxWithUser := facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), provider), userID)
	err := RunModuleSpaceWorkerWithUserCtx(ctxWithUser, request.SpaceID, moduleID, new(fooModuleSpaceData), assertTxWorker)
	assert.Nil(t, err)
	//type args[ModuleDbo SpaceModuleDbo] struct {
	//	ctx      context.Context
	//	user     facade4debtus.User
	//	request  dto4spaceus.SpaceRequest
	//	moduleID string
	//	worker   func(ctx context.Context, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[ModuleDbo]) (err error)
	//}
	//type testCase[ModuleDbo SpaceModuleDbo] struct {
	//	name    string
	//	args    args[ModuleDbo]
	//	wantErr bool
	//}
	//tests := []testCase[ /* TODO: Insert concrete types here */ ]{
	//	// TODO: Add test cases.
	//}
	//for _, tt := range tests {
	//	t.Run(tt.name, func(t *testing.T) {
	//		if err := RunModuleSpaceWorkerWithUserCtx(tt.args.ctx, tt.args.user, tt.args.request, tt.args.moduleID, tt.args.worker); (err != nil) != tt.wantErr {
	//			t.Errorf("RunModuleSpaceWorkerWithUserCtx() error = %v, wantErr %v", err, tt.wantErr)
	//		}
	//	})
	//}
}

func TestRunModuleSpaceWorkerTx(t *testing.T) {
	const userID = "user1"
	ctx := facade.NewContextWithUserID(context.Background(), userID)

	var spaceID coretypes.SpaceID = "space1"
	const moduleID = "test_module"
	//assertTxWorker := func(ctx context.Context, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[*fooModuleSpaceData]) (err error) {
	//	assert.NotNil(t, spaceWorkerParams)
	//	assert.NotNil(t, spaceWorkerParams.SpaceModuleEntry)
	//	assert.NotNil(t, spaceWorkerParams.SpaceModuleEntry.Record)
	//	assert.NotNil(t, spaceWorkerParams.SpaceModuleEntry.Data)
	//	assert.NotNil(t, spaceWorkerParams.SpaceModuleEntry.Record.Data())
	//	return nil
	//}
	assert.Panics(t, func() {
		_ = RunModuleSpaceWorkerTx(ctx, nil, spaceID, moduleID, new(fooModuleSpaceData), nil)
	})
}
