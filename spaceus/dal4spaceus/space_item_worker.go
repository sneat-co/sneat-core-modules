package dal4spaceus

import (
	"context"
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/coretypes"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// SpaceItemDbo is an interface for space item DB data object. Examples: ContactDbo, ListDbo, etc.
type SpaceItemDbo = interface {
	Validate() error
}

// SpaceItemRequest DTO

// SliceIndexes DTO
type SliceIndexes struct {
	Start int
	End   int
}

// Brief is an interface for a brief of a DB data object
type Brief = interface {
	Validate()
}

// BriefsAdapter is an interface for a briefs adapter
type BriefsAdapter[ModuleDbo SpaceModuleDbo] interface {
	DeleteBrief(space ModuleDbo, id string) ([]update.Update, error)
	GetBriefsCount(space ModuleDbo) int
}

type mapBriefsAdapter[ModuleDbo SpaceModuleDbo] struct {
	getBriefsCount func(space ModuleDbo) int
	deleteBrief    func(space ModuleDbo, id string) ([]update.Update, error)
}

func (v mapBriefsAdapter[ModuleDbo]) DeleteBrief(spaceModuleDbo ModuleDbo, id string) ([]update.Update, error) {
	return v.deleteBrief(spaceModuleDbo, id)
}

func (v mapBriefsAdapter[ModuleDbo]) GetBriefsCount(spaceModuleDbo ModuleDbo) int {
	return v.getBriefsCount(spaceModuleDbo)
}

func NewMapBriefsAdapter[ModuleDbo SpaceModuleDbo](
	getBriefsCount func(spaceModuleDbo ModuleDbo) int,
	deleteBrief func(spaceModuleDbo ModuleDbo, id string) ([]update.Update, error),
) BriefsAdapter[ModuleDbo] {
	return mapBriefsAdapter[ModuleDbo]{
		getBriefsCount: getBriefsCount,
		deleteBrief:    deleteBrief,
	}
}

// SpaceItemWorkerParams defines params for space item worker
type SpaceItemWorkerParams[ModuleDbo SpaceModuleDbo, ItemDbo SpaceItemDbo] struct {
	*ModuleSpaceWorkerParams[ModuleDbo]
	SpaceItem        dalrecord.DataWithID[string, ItemDbo]
	SpaceItemUpdates []update.Update
}

func (v *SpaceItemWorkerParams[SpaceModuleDbo, SpaceItemDbo]) GetRecords(ctx context.Context, tx dal.ReadSession, records ...dalrecord.Record) error {
	records = append(records, v.SpaceItem.Record)
	return v.ModuleSpaceWorkerParams.GetRecords(ctx, tx, records...)
}

// RunSpaceItemWorker runs space item worker
func RunSpaceItemWorker[ModuleDbo SpaceModuleDbo, ItemDbo SpaceItemDbo](
	ctx facade.ContextWithUser,
	request dto4spaceus.SpaceItemRequest,
	moduleID coretypes.ExtID,
	spaceModuleDbo ModuleDbo,
	spaceItemCollection string,
	spaceItemDbo ItemDbo,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceItemWorkerParams[ModuleDbo, ItemDbo]) (err error),
) (err error) {
	return RunModuleSpaceWorkerWithUserCtx(ctx, request.SpaceID, moduleID, spaceModuleDbo,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, moduleSpaceWorkerParams *ModuleSpaceWorkerParams[ModuleDbo]) (err error) {
			spaceItemKey := dalrecord.NewKeyWithParentAndID(moduleSpaceWorkerParams.SpaceModuleEntry.Key, spaceItemCollection, request.ID)
			params := SpaceItemWorkerParams[ModuleDbo, ItemDbo]{
				ModuleSpaceWorkerParams: moduleSpaceWorkerParams,
				SpaceItem:               dalrecord.NewDataWithID(request.ID, spaceItemKey, spaceItemDbo),
			}
			if err = worker(ctx, tx, &params); err != nil {
				return err
			}
			if len(params.SpaceItemUpdates) > 0 {
				if err = tx.Update(ctx, spaceItemKey, params.SpaceItemUpdates); err != nil {
					return fmt.Errorf("failed to update space item record: %w", err)
				}
			}
			return nil
		},
	)
}

// DeleteSpaceItem deletes space item
func DeleteSpaceItem[ModuleDbo SpaceModuleDbo, ItemDbo SpaceItemDbo](
	ctx facade.ContextWithUser,
	request dto4spaceus.SpaceItemRequest,
	moduleID coretypes.ExtID,
	moduleData ModuleDbo,
	spaceItemCollection string,
	spaceItemDbo ItemDbo,
	briefsAdapter BriefsAdapter[ModuleDbo],
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceItemWorkerParams[ModuleDbo, ItemDbo]) (err error),
) (err error) {
	err = RunSpaceItemWorker(ctx, request, moduleID, moduleData, spaceItemCollection, spaceItemDbo,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceItemWorkerParams *SpaceItemWorkerParams[ModuleDbo, ItemDbo]) (err error) {
			return deleteSpaceItemTxWorker[ModuleDbo](ctx, tx, spaceItemWorkerParams, briefsAdapter, worker)
		},
	)
	return AsSpaceMemberRefusal(err)
}

func deleteSpaceItemTxWorker[ModuleDbo SpaceModuleDbo, ItemDbo SpaceItemDbo](
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *SpaceItemWorkerParams[ModuleDbo, ItemDbo],
	briefsAdapter BriefsAdapter[ModuleDbo],
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *SpaceItemWorkerParams[ModuleDbo, ItemDbo]) error,
) (err error) {
	if worker == nil {
		// No owning extension authorizes this delete, and a system Space admits
		// any signed-in user, so only a real member may delete.
		if err = params.RequireSpaceMember(ctx, tx); err != nil {
			return err
		}
	}
	// The runner loads the Space and the module entry together in this
	// transaction (GetMulti, which marks a missing document not-found without
	// returning an error). The two tx.Get calls this replaced returned a
	// not-found error for a missing document in production too (the
	// dalgo2firestore single Get surfaces the Firestore NotFound status), so the
	// refusals below keep the behaviour of the code they replaced. The runner
	// itself now refuses a missing Space (ErrNotSpaceMember) before this
	// function runs, so the missing-Space refusal here is a second line only.
	// Record.Error() and Exists() are only meaningful once a record was loaded
	// (Exists panics otherwise). DeleteSpaceItem is the only caller of this
	// function and always goes through that load, so the guard below cannot fire
	// for it; it turns a future misuse into an error instead of a panic.
	if !params.spaceRecordLoaded || !params.spaceModuleRecordLoaded {
		return errors.New("space and module records must be loaded in the transaction before deleting a space item")
	}
	if err = params.Space.Record.Error(); err != nil {
		return
	}
	if !params.Space.Record.Exists() {
		return dal.NewErrNotFoundByKey(params.Space.Key, dalrecord.ErrRecordNotFound)
	}
	if err = tx.Get(ctx, params.SpaceItem.Record); err != nil && !dalrecord.IsNotFound(err) {
		return err
	}
	if err = params.SpaceModuleEntry.Record.Error(); err != nil {
		return
	}
	if !params.SpaceModuleEntry.Record.Exists() {
		return dal.NewErrNotFoundByKey(params.SpaceModuleEntry.Key, dalrecord.ErrRecordNotFound)
	}
	if worker != nil {
		if err = worker(ctx, tx, params); err != nil {
			return fmt.Errorf("failed to execute spaceItemWorker: %w", err)
		}
	}
	//if err = decrementCounter(&params); err != nil {
	//	return err
	//}
	if len(params.SpaceUpdates) > 0 {
		if err = TxUpdateSpace(ctx, tx, params.Started, params.Space, params.SpaceUpdates); err != nil {
			return fmt.Errorf("failed to update space record: %w", err)
		}
	}
	var spaceModuleUpdates []update.Update
	if spaceModuleUpdates, err = deleteBrief[ModuleDbo](params.SpaceModuleEntry, params.SpaceItem.ID, briefsAdapter, params.SpaceModuleUpdates); err != nil {
		return err
	} else {
		params.AddSpaceModuleUpdates(spaceModuleUpdates...)
	}

	if params.SpaceItem.Record.Exists() {
		if err = tx.Delete(ctx, params.SpaceItem.Key); err != nil {
			return fmt.Errorf("failed to delete space item record by key=%v: %w", params.SpaceItem.Key, err)
		}
	}
	return err
}

func deleteBrief[D SpaceModuleDbo](spaceModuleEntry dalrecord.DataWithID[coretypes.ExtID, D], itemID string, adapter BriefsAdapter[D], updates []update.Update) ([]update.Update, error) {
	if adapter == nil {
		return updates, nil
	}
	return adapter.DeleteBrief(spaceModuleEntry.Data, itemID)
}
