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
	"github.com/sneat-co/sneat-go-core/monitoring"
)

// ModuleSpaceWorkerParams passes data to a space worker
type ModuleSpaceWorkerParams[D SpaceModuleDbo] struct {
	*SpaceWorkerParams
	SpaceModuleEntry   dalrecord.DataWithID[coretypes.ExtID, D]
	SpaceModuleUpdates []update.Update

	// spaceModuleRecordLoaded marks that SpaceModuleEntry.Record has already
	// been read transactionally in THIS attempt, by loadSpaceAndModuleRecords.
	// GetRecords consults it so the module document is fetched once per
	// attempt, exactly as spaceRecordLoaded does for the space document.
	spaceModuleRecordLoaded bool
}

// loadSpaceAndModuleRecords reads the space document and this module's document
// in ONE GetMulti, before the worker runs.
//
// One call, not two, is the point. Reading them separately costs a second
// serialized read RPC inside the transaction and lengthens the read window,
// which raises the conflict probability on exactly the hot space document this
// machinery exists to protect. Batching keeps the common worker shape at ONE
// in-transaction read round trip — the same as before per-attempt params
// existed, and one fewer than loading the space record on its own.
//
// Both records are then marked as loaded so GetRecords reuses this read instead
// of issuing its own.
func (v *ModuleSpaceWorkerParams[D]) loadSpaceAndModuleRecords(ctx context.Context, tx dal.MultiGetter) error {
	records := make([]dalrecord.Record, 0, 2)
	if !v.spaceRecordLoaded {
		records = append(records, v.Space.Record)
	}
	if !v.spaceModuleRecordLoaded {
		records = append(records, v.SpaceModuleEntry.Record)
	}
	if len(records) == 0 {
		return nil
	}
	if err := tx.GetMulti(ctx, records); err != nil {
		return fmt.Errorf("failed to load space and space module records: %w", err)
	}
	v.spaceRecordLoaded = true
	v.spaceModuleRecordLoaded = true

	// A record already persisted in the DB is a fact: refusing to read it does
	// not fix the data, it only turns an unrelated read into an outage. Report
	// the anomaly and keep going; writes stay strictly validated in
	// applySpaceUpdates / applySpaceModuleUpdates.
	//
	// The MODULE record is deliberately not validated here: it legitimately does
	// not exist yet for a space whose module has never been written, and
	// applySpaceModuleUpdates already tolerates that (it checks IsNotFound).
	if validateErr := v.Space.Data.Validate(); validateErr != nil {
		monitoring.CaptureError(ctx, fmt.Errorf("space record loaded from DB is not valid (key=%v): %w", v.Space.Key, validateErr))
	}
	return nil
}

func (v *ModuleSpaceWorkerParams[D]) AddSpaceModuleUpdates(updates ...update.Update) {
	if len(updates) > 0 {
		v.SpaceModuleUpdates = append(v.SpaceModuleUpdates, updates...)
		v.SpaceModuleEntry.Record.MarkAsChanged()
	}
}

func (v *ModuleSpaceWorkerParams[D]) GetRecords(ctx context.Context, tx dal.ReadSession, records ...dalrecord.Record) error {
	if v.spaceModuleRecordLoaded {
		// Already read transactionally in this attempt by
		// loadSpaceAndModuleRecords. Within one transaction a second read
		// resolves against the same snapshot, so it would return identical data
		// for the price of another document read. Drop it whether the caller
		// passed it explicitly or not.
		records = withoutRecord(records, v.SpaceModuleEntry.Record)
	} else {
		records = append(records, v.SpaceModuleEntry.Record)
	}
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
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		// Per ATTEMPT, not per call: see the comment in
		// RunModuleSpaceWorkerWithUserCtx. A retried transaction whose params
		// were built once outside the transaction keeps attempt 1's
		// spaceRecordLoaded flag, so attempt 2 never re-reads and the worker
		// runs on stale data.
		spaceWorkerParams := NewSpaceWorkerParams(userCtx, request.SpaceID)
		params := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)
		return runModuleSpaceWorkerReadonlyTx(ctx, tx, params, worker)
	})
}

// RunModuleSpaceWorkerWithUserCtx opens a read-write transaction and runs
// worker inside it.
//
// # Everything the worker mutates is built PER TRANSACTION ATTEMPT
//
// The transaction can run its callback more than once: dalgo retries a
// read-write transaction that loses a write conflict, which on a hot space
// document is routine rather than exotic. Anything the worker mutates must
// therefore be created inside the callback, so every attempt starts from
// stored state.
//
// This used to build SpaceWorkerParams ONCE, outside the transaction, and hand
// the same pointer to every attempt (issue #202). Two things then leaked
// across attempts:
//
//   - SpaceUpdates accumulated, so attempt 1's queued update was still in the
//     list when attempt 2 committed;
//   - spaceRecordLoaded stayed true, so GetRecords skipped the transactional
//     re-read and attempt 2 ran against attempt 1's snapshot of the space
//     document.
//
// Together those commit a stale space.userIDs and erase a concurrent
// membership write: stored [A,B], claimant X, another transaction adds C
// between the attempts, and the retry commits [A,B,X] rather than [A,B,C,X].
// Since space.userIDs is the Firestore read gate, C silently loses access to
// the whole space subtree. That is exactly what the transactional read in
// GetRecords exists to prevent, and the retry was quietly opting out of it.
//
// The space record is loaded transactionally up front, once per attempt, for
// two reasons: it re-establishes fresh state where the pre-transaction
// snapshot used to be relied upon (a worker that never calls GetRecords still
// sees populated Space.Data, as it did before), and it makes the staleness
// impossible rather than merely unlikely.
//
// # Read cost: ONE in-transaction round trip per attempt
//
// That up-front load batches the space document and this module's document
// into a SINGLE GetMulti (loadSpaceAndModuleRecords), and GetRecords then
// reuses both. So the common worker shape does ONE in-transaction read round
// trip per attempt — the same count as before this change, not two.
//
// The distinction matters and is easy to get wrong: counting DOCUMENTS read
// per attempt was already one-each, but an earlier revision of this change
// issued them as two separate GetMulti calls. In Firestore each is its own
// serialized read RPC, so that would have added a round trip to every module
// space worker in the fleet AND lengthened the transaction's read window —
// raising conflict probability on precisely the hot space document this
// machinery protects.
//
// The pre-transaction read below is deliberately kept, and deliberately uses
// its OWN params: it is a cheap early rejection for a caller who is not a
// member at all, not a substitute for the transactional read. The same access
// rule is applied again to the transactional read, on every attempt, before the
// worker runs, so a worker need not call GetRecords only to check membership.
//
// KNOWN REMAINING GAP: `data` is the caller's pointer, evaluated once, and
// NewSpaceModuleWorkerParams rewraps that same pointer every attempt. So the
// module DBO's in-memory mutations from attempt 1 do survive into attempt 2,
// and the module record's re-read does not necessarily clear them (a Firestore
// getter only sets fields present in the stored document, so a field written
// with `omitempty` and absent from the document keeps its stale in-memory
// value). Closing that requires `data D` to become a factory, which is a
// breaking signature change for 65+ call sites across the fleet, so it is
// deliberately NOT done here.
//
// The mitigation module facades must apply meanwhile is to derive queued writes
// from state rather than from a mutation's change-indicator return value — see
// facade4invitus.appendSpaceModuleUserID. Be precise about what that buys:
// it prevents a write from being DROPPED on a retry, it does NOT guarantee the
// state it derives from is FRESH. A state-derived write over a stale in-memory
// DBO still commits the stale value — the #202 shape, one level down. It is
// narrow in practice (the omitempty trap only bites while the field is absent
// from the stored document, and a concurrent writer that sets it makes the
// re-read overwrite), but freshness for the module DBO genuinely waits on the
// factory-signature wave.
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

	userCtx := ctx.User()

	// Early rejection only. These params are thrown away on purpose: reusing
	// them for the transaction is what let a pre-transaction snapshot stand in
	// for a transactional read across a retry.
	authParams := NewSpaceWorkerParams(userCtx, spaceID)
	// A caller without a user ID (nil, empty or blank) is refused before any
	// read, whatever the Space (#416). The exception is
	// facade.SpaceAccessAuthorizedByCaller, whose user ID is deliberately
	// empty because the caller already authorised the operation by its own
	// proof (an invite's ID + PIN, a maintenance job): it is not anonymous, and
	// authorizeSpaceAccess below applies the same rule to it as before #416.
	callerAuthorized := facade.IsSpaceAccessAuthorizedByCaller(userCtx)
	if !callerAuthorized {
		if err = refuseAnonymous(authParams.UserID()); err != nil {
			return err
		}
	}

	var db dal.DB
	if db, err = facade.GetSneatDB(ctx); err != nil {
		return fmt.Errorf("failed to get sneat db: %w", err)
	}

	// A missing Space is not an error here: it has no UserIDs, so
	// authorizeSpaceAccess gives the caller ErrNotSpaceMember, the same answer
	// as a Space they are not in. The answer must not reveal whether a Space
	// exists (#416).
	if err = db.Get(ctx, authParams.Space.Record); err != nil {
		if !dalrecord.IsNotFound(err) {
			return fmt.Errorf("failed to get space record outside of transaction: %w", err)
		}
		// authorizeSpaceAccess skips the membership rule for the
		// caller-authorised opt-out (its user ID is empty), so it would let
		// the worker run against a Space that does not exist. Refuse it here
		// with the same answer as a missing Space gets for a signed-in caller.
		if callerAuthorized {
			return ErrNotSpaceMember
		}
	}
	if err = authorizeSpaceAccess(authParams.Space, authParams.UserID()); err != nil {
		return err
	}

	err = facade.RunReadwriteTransactionWithDB(ctx, db, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		// PER ATTEMPT. Fresh params means a fresh SpaceUpdates slice, a fresh
		// SpaceDbo, and spaceRecordLoaded == false.
		spaceWorkerParams := NewSpaceWorkerParams(userCtx, spaceID)
		moduleWorkerParams := NewSpaceModuleWorkerParams(moduleID, spaceWorkerParams, data)

		// ONE read round trip for both documents. Building the module params
		// here rather than inside txSpaceWorker is what makes that possible.
		if err = moduleWorkerParams.loadSpaceAndModuleRecords(ctx, tx); err != nil {
			return fmt.Errorf("failed to load space records transactionally: %w", err)
		}
		// Repeat the early checks on this attempt's transactional read, so a
		// member removed, or a Space deleted or turned into a system Space,
		// after the pre-transaction read (or between attempts) is judged by
		// what this transaction sees. It costs no extra read. (The record was
		// just fetched, so Exists cannot panic.)
		if callerAuthorized && !spaceWorkerParams.Space.Record.Exists() {
			return ErrNotSpaceMember
		}
		if err = authorizeSpaceAccess(spaceWorkerParams.Space, spaceWorkerParams.UserID()); err != nil {
			return err
		}
		txSpaceWorker := func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, _ *SpaceWorkerParams) (err error) {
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
