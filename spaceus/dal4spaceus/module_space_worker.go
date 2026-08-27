package dal4spaceus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ModuleSpaceWorkerParams passes data to a space worker
type ModuleSpaceWorkerParams[D SpaceModuleDbo] struct {
	*SpaceWorkerParams
	SpaceModuleEntry   dalrecord.DataWithID[coretypes.ExtID, D]
	SpaceModuleUpdates []update.Update
}

func (v *ModuleSpaceWorkerParams[D]) AddSpaceModuleUpdates(updates ...update.Update) {
	if len(updates) > 0 {
		v.SpaceModuleUpdates = append(v.SpaceModuleUpdates, updates...)
		v.SpaceModuleEntry.Record.MarkAsChanged()
	}
}

func (v *ModuleSpaceWorkerParams[D]) GetRecords(ctx context.Context, tx dal.ReadSession, records ...dalrecord.Record) error {
	records = append(records, v.SpaceModuleEntry.Record)
	return v.SpaceWorkerParams.GetRecords(ctx, tx, records...)
}

type SpaceModuleDbo = interface {
	Validate() error
}

func RunModuleSpaceWorkerNoUpdates[D SpaceModuleDbo](
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	moduleID coretypes.ExtID,
	data D,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	if err = validateRunModuleSpaceWorkerArgs[D](spaceID, moduleID, data); err != nil {
		return err
	}
	if worker == nil {
		panic("worker is nil")
	}
	userCtx := ctx.User()
	spaceWorkerParams := NewSpaceWorkerParams(userCtx, spaceID)
	params := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)
	return worker(ctx, tx, params)
}

func NewSpaceModuleWorkerParams[D SpaceModuleDbo](
	moduleID coretypes.ExtID,
	spaceWorkerParams *SpaceWorkerParams,
	data D,
) *ModuleSpaceWorkerParams[D] {
	return &ModuleSpaceWorkerParams[D]{
		SpaceWorkerParams: spaceWorkerParams,
		SpaceModuleEntry: dalrecord.NewDataWithID(moduleID,
			dalrecord.NewKeyWithParentAndID(spaceWorkerParams.Space.Key, dbo4spaceus.SpaceModulesCollection, moduleID),
			data,
		),
	}
}

func runModuleSpaceWorkerReadonlyTx[D SpaceModuleDbo](
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	params *ModuleSpaceWorkerParams[D],
	worker func(ctx context.Context, tx dal.ReadTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	if err = worker(ctx, tx, params); err != nil {
		return fmt.Errorf("failed to execute module space worker inside runModuleSpaceWorkerReadonlyTx: %w", err)
	}
	return nil
}

func runModuleSpaceWorkerReadwriteTx[D SpaceModuleDbo](
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *ModuleSpaceWorkerParams[D],
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	if worker == nil {
		panic("worker is nil")
	}
	if err = worker(ctx, tx, params); err != nil {
		return fmt.Errorf("failed to execute module space worker inside runModuleSpaceWorkerReadwriteTx: %w", err)
	}
	if err = applySpaceModuleUpdates(ctx, tx, params); err != nil {
		return fmt.Errorf("space module worker failed to apply space module record updates: %w", err)
	}
	return nil
}

func RunReadonlyModuleSpaceWorker[D SpaceModuleDbo](
	ctx context.Context,
	userCtx facade.UserContext,
	request dto4spaceus.SpaceRequest,
	moduleID coretypes.ExtID,
	data D,
	worker func(ctx context.Context, tx dal.ReadTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	spaceWorkerParams := NewSpaceWorkerParams(userCtx, request.SpaceID)
	params := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)

	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		return runModuleSpaceWorkerReadonlyTx(ctx, tx, params, worker)
	})
}

func RunModuleSpaceWorkerWithUserCtx[D SpaceModuleDbo](
	ctx facade.ContextWithUser,
	spaceID coretypes.SpaceID,
	moduleID coretypes.ExtID,
	data D,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	//const singleCall = "singleCall"
	//if ctx.Value(singleCall) != nil {
	//	panic("duplicate call")
	//}
	//ctx = context.WithValue(ctx, singleCall, true)

	spaceWorkerParams := NewSpaceWorkerParams(ctx.User(), spaceID)
	var db dal.DB
	if db, err = facade.GetSneatDB(ctx); err != nil {
		return fmt.Errorf("failed to get sneat db: %w", err)
	}
	if err = db.Get(ctx, spaceWorkerParams.Space.Record); err != nil {
		return fmt.Errorf("failed to get space record outside of transaction: %w", err)
	}
	if err = authorizeSpaceAccess(spaceWorkerParams.Space, spaceWorkerParams.UserID()); err != nil {
		return err
	}
	userCtx := ctx.User()
	err = facade.RunReadwriteTransactionWithDB(ctx, db, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		txSpaceWorker := func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *SpaceWorkerParams) (err error) {
			moduleWorkerParams := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)
			if err = runModuleSpaceWorkerReadwriteTx(ctx, tx, moduleWorkerParams, worker); err != nil {
				return fmt.Errorf("failed in runModuleSpaceWorkerReadwriteTx(): %w", err)
			}
			return nil
		}
		ctxWithUser := facade.NewContextWithUser(ctx, userCtx)
		if err = runSpaceWorkerTx(ctxWithUser, tx, spaceWorkerParams, nil, txSpaceWorker); err != nil {
			return fmt.Errorf("failed in runSpaceWorkerTx(): %w", err)
		}
		return
	})
	if err != nil {
		err = fmt.Errorf("failed in RunReadwriteTransactionWithDB(): %w", err)
	}
	return err
}

// RunModuleSpaceWorkerTx runs a module space worker inside a transaction the
// caller already opened. Unlike RunModuleSpaceWorkerWithUserCtx (the non-tx
// path), it used to run the worker with NO membership check at all unless the
// worker itself happened to call params.GetRecords — a worker that never read
// the space record ran fully unauthorized. This now loads the space record
// transactionally and applies the same membership rule unconditionally,
// before the worker (and therefore before any write the worker or
// runModuleSpaceWorkerReadwriteTx's applySpaceModuleUpdates might queue) runs.
// The load is done via loadSpaceRecord/spaceRecordLoaded so a worker that
// subsequently calls params.GetRecords does not pay for a second read of the
// same space document within this transaction.
func RunModuleSpaceWorkerTx[D SpaceModuleDbo](
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	moduleID coretypes.ExtID,
	data D,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceWorkerParams *ModuleSpaceWorkerParams[D]) (err error),
) (err error) {
	if err = validateRunModuleSpaceWorkerArgs[D](spaceID, moduleID, data); err != nil {
		return err
	}
	spaceWorkerParams := NewSpaceWorkerParams(ctx.User(), spaceID)
	if err = spaceWorkerParams.loadSpaceRecord(ctx, tx); err != nil {
		return fmt.Errorf("failed to load space record for authorization: %w", err)
	}
	if err = authorizeSpaceAccess(spaceWorkerParams.Space, spaceWorkerParams.UserID()); err != nil {
		return err
	}
	params := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)
	return runModuleSpaceWorkerReadwriteTx(ctx, tx, params, worker)
}

func validateRunModuleSpaceWorkerArgs[D SpaceModuleDbo](spaceID coretypes.SpaceID, moduleID coretypes.ExtID, data D) error {
	var d any
	if d = data; d == nil {
		panic("data is nil")
	}
	if moduleID == "" {
		panic("moduleID is empty")
	}
	if spaceID == "" {
		return fmt.Errorf("spaceID is empty")
	}
	return nil
}
