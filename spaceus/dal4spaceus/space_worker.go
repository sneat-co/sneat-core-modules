package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/monitoring"
)

type spaceWorker = func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) (err error)

func NewSpaceWorkerParams(userCtx facade.UserContext, spaceID coretypes.SpaceID) *SpaceWorkerParams {
	return &SpaceWorkerParams{
		UserCtx: userCtx,
		Space:   dbo4spaceus.NewSpaceEntry(spaceID),
		Started: time.Now(),
	}
}

// SpaceWorkerParams passes data to a space worker
type SpaceWorkerParams struct {
	UserCtx facade.UserContext // TODO: consider removing this field in favor of using facade.ContextWithUser
	Started time.Time
	//
	Space         dbo4spaceus.SpaceEntry
	SpaceUpdates  []update.Update
	RecordUpdates []dalrecord.Updates

	// spaceRecordLoaded marks that Space.Record has already been read
	// transactionally by loadSpaceRecord (e.g. via RunModuleSpaceWorkerTx's
	// upfront authorization check). GetRecords consults it to avoid paying for
	// a second read of the same document within one transaction. It is
	// deliberately NOT set by any pre-transaction (non-tx) load, since that
	// snapshot cannot substitute for a transactional read — see the comment
	// on GetRecords below.
	//
	// Its scope is ONE TRANSACTION ATTEMPT, not one request. A SpaceWorkerParams
	// that outlives an attempt carries this flag into the retry, and the retry
	// then skips the re-read and runs on the previous attempt's snapshot — with
	// SpaceUpdates still holding what that stale snapshot computed. That was
	// issue #202; every runner in this package now builds its params inside the
	// transaction callback so an attempt cannot inherit either field.
	spaceRecordLoaded bool
}

func (v SpaceWorkerParams) UserID() string {
	if v.UserCtx == nil {
		return ""
	}
	return v.UserCtx.GetUserID()
}

func (v SpaceWorkerParams) hasSpaceRecord(records []dalrecord.Record) bool {
	for _, rec := range records {
		if rec == v.Space.Record {
			return true
		}
	}
	return false
}

// withoutRecord returns records with target removed. It allocates a new slice
// rather than filtering in place: the backing array belongs to the caller of
// GetRecords.
//
// The comparison is deliberately by RECORD IDENTITY, not by key. A caller may
// legitimately pass a DIFFERENT space's record — trackus' share_tracker.go does
// exactly that, handing GetRecords a `targetSpace` entry for another space —
// and that read must still be issued. Comparing keys instead would silently
// drop it and hand the worker an unpopulated foreign space record.
func withoutRecord(records []dalrecord.Record, target dalrecord.Record) []dalrecord.Record {
	filtered := make([]dalrecord.Record, 0, len(records))
	for _, rec := range records {
		if rec != target {
			filtered = append(filtered, rec)
		}
	}
	return filtered
}

// loadSpaceRecord fetches Space.Record transactionally, unless it has already
// been loaded transactionally earlier in this same SpaceWorkerParams (see
// spaceRecordLoaded). It is used both by GetRecords and by the upfront
// authorization check in RunModuleSpaceWorkerTx, so that check and a worker's
// subsequent GetRecords call share one read of the space document instead of
// paying for it twice in the same transaction.
func (v *SpaceWorkerParams) loadSpaceRecord(ctx context.Context, tx dal.MultiGetter) error {
	if v.spaceRecordLoaded {
		return nil
	}
	if err := tx.GetMulti(ctx, []dalrecord.Record{v.Space.Record}); err != nil {
		return fmt.Errorf("failed to load space record: %w", err)
	}
	v.spaceRecordLoaded = true
	// A record already persisted in the DB is a fact: refusing to read it does
	// not fix the data, it only turns an unrelated read into an outage (see
	// the set_user_country 500 this guards against). Report the anomaly to
	// monitoring and keep going. Validation stays strict for WRITES — see
	// applySpaceUpdates below, which still hard-fails.
	if validateErr := v.Space.Data.Validate(); validateErr != nil {
		monitoring.CaptureError(ctx, fmt.Errorf("space record loaded from DB is not valid (key=%v): %w", v.Space.Key, validateErr))
	}
	return nil
}

// authorizeSpaceAccess enforces the space-membership rule against an
// already-loaded Space.Record: a system space only requires an authenticated
// user (any authenticated user may act on it; per-record authorization is
// delegated to the owning extension), while any other space requires the
// acting user to be listed in space.Data.UserIDs. An anonymous (empty)
// userID is rejected only for a system space — a non-system space with an
// empty userID is NOT rejected here; that mirrors the pre-existing behaviour
// of this check (see RunModuleSpaceWorkerWithUserCtx's history) and is not
// tightened by this function.
func authorizeSpaceAccess(space dbo4spaceus.SpaceEntry, userID string) error {
	if space.Data.Type == coretypes.SpaceTypeSystem {
		if userID == "" {
			return fmt.Errorf("%w: authentication is required to write to a system space", facade.ErrUnauthorized)
		}
		return nil
	}
	if userID != "" && !slices.Contains(space.Data.UserIDs, userID) {
		return ErrNotSpaceMember
	}
	return nil
}

// refuseAnonymous refuses a caller without a user ID (empty or blank). Every
// caller (AuthorizeSpaceAccess, RunModuleSpaceWorkerWithUserCtx) calls it
// before its first read. RunModuleSpaceWorkerWithUserCtx alone exempts
// facade.SpaceAccessAuthorizedByCaller; every other runner refuses it.
func refuseAnonymous(userID string) error {
	if strings.TrimSpace(userID) == "" {
		return fmt.Errorf("%w: authentication is required", facade.ErrUnauthorized)
	}
	return nil
}

// AuthorizeSpaceAccess loads Space.Record transactionally (once per attempt,
// see loadSpaceRecord) and applies the same membership rule that
// RunModuleSpaceWorkerTx and RunSpaceItemWorker apply up front. A worker
// started by RunSpaceWorkerWithUserContext that reads any record other than
// the Space must call this first: GetRecords only checks membership AFTER it
// has read every record passed to it, and answers a missing Space differently
// from a Space the caller is not a member of. Here a missing Space has no
// UserIDs, so a non-member gets one fixed answer whether the Space exists or
// not.
//
// Unlike authorizeSpaceAccess, it refuses a caller without a user ID (empty
// or blank) first, before any read, whatever the Space type.
//
// It has no nil or zero-value guards on purpose: every caller gets its params
// from NewSpaceWorkerParams inside the transaction callback (RunSpaceWorkerTx)
// and passes that transaction, so no real caller can hand it a nil receiver,
// a nil transaction or an unset Space record.
func (v *SpaceWorkerParams) AuthorizeSpaceAccess(ctx context.Context, tx dal.ReadTransaction) error {
	if err := refuseAnonymous(v.UserID()); err != nil {
		return err
	}
	if err := v.loadSpaceRecord(ctx, tx); err != nil {
		return err
	}
	return authorizeSpaceAccess(v.Space, v.UserID())
}

// GetRecords loads records from DB. If userID is passed, it will check for user permissions
func (v *SpaceWorkerParams) GetRecords(ctx context.Context, tx dal.MultiGetter, records ...dalrecord.Record) (err error) {
	userID := v.UserID()

	explicitSpaceRecord := v.hasSpaceRecord(records)

	// A caller that passes Space.Record explicitly after it has already been
	// read transactionally in this attempt gets the read it already has: within
	// one transaction both reads resolve against the same snapshot, so the
	// second one costs a document read and returns identical data. Dropping it
	// keeps "exactly one space read per attempt" true for every call shape now
	// that the runners load the space record up front.
	if explicitSpaceRecord && v.spaceRecordLoaded {
		records = withoutRecord(records, v.Space.Record)
		explicitSpaceRecord = false
	}

	fetchSpaceRecord := !explicitSpaceRecord && !v.spaceRecordLoaded

	// Always load the root space transactionally. Access-neutral flows such as
	// invite claims and policy-authorised self-joins still mutate space.userIDs;
	// relying on the worker's pre-transaction snapshot would make concurrent
	// membership changes overwrite one another. If it was already loaded
	// transactionally earlier in this same params (see loadSpaceRecord), reuse
	// that read instead of fetching the same document again.
	if fetchSpaceRecord {
		records = append(records, v.Space.Record)
	}

	if len(records) > 0 {
		if err = tx.GetMulti(ctx, records); err != nil {
			return fmt.Errorf("failed in SpaceWorkerParams.GetMulti(len(records)=%d): %w", len(records), err)
		}
	}

	// When the drop above fired, this block is skipped on purpose: the up-front
	// loadSpaceRecord that set spaceRecordLoaded already ran Validate and
	// reported any anomaly to monitoring, so re-running it here would only
	// duplicate the report.
	if explicitSpaceRecord || fetchSpaceRecord {
		v.spaceRecordLoaded = true
		// A record already persisted in the DB is a fact: refusing to read it does
		// not fix the data, it only turns an unrelated read into an outage (see
		// the set_user_country 500 this guards against). Report the anomaly to
		// monitoring and keep going. Validation stays strict for WRITES — see
		// applySpaceUpdates below, which still hard-fails.
		if validateErr := v.Space.Data.Validate(); validateErr != nil {
			monitoring.CaptureError(ctx, fmt.Errorf("space record loaded from DB is not valid (key=%v): %w", v.Space.Key, validateErr))
		}
	}

	if userID != "" {
		if !v.Space.Record.Exists() {
			return errors.New("space record does not exist")
		}
		// System spaces are not gated by membership: any authenticated user may
		// access records (per-record authorization is delegated to the owning
		// extension), and reads are public.
		if v.Space.Data.Type != coretypes.SpaceTypeSystem && !slices.Contains(v.Space.Data.UserIDs, userID) {
			return fmt.Errorf("%w: space record has no current userID in UserIDs field: %s", facade.ErrUnauthorized, userID)
		}
	}
	return nil
}

// RunSpaceWorkerWithUserContext executes a space worker
var RunSpaceWorkerWithUserContext = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker spaceWorker) (err error) {
	if strings.TrimSpace(string(spaceID)) == "" {
		return fmt.Errorf("required parameter `spaceID` of RunSpaceWorkerWithUserContext() is an empty string")
	}
	return runSpaceWorker(ctx, spaceID, worker)
}

// RunSpaceWorkerWithoutUserContext executes a space worker without user context
//var RunSpaceWorkerWithoutUserContext = func(ctx context.Context, spaceID coretypes.SpaceID, worker spaceWorker) (err error) {
//	if strings.TrimSpace(string(spaceID)) == "" {
//		return fmt.Errorf("required parameter `spaceID` of RunSpaceWorkerWithoutUserContext() is an empty string")
//	}
//	return runSpaceWorker(ctx, nil, spaceID, worker)
//}

var runSpaceWorker = func(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, worker spaceWorker) (err error) {
	if strings.TrimSpace(string(spaceID)) == "" {
		return fmt.Errorf("required parameter `spaceID` of runSpaceWorker() is an empty string")
	}
	userCtx := ctx.User()
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		ctxWithUser := facade.NewContextWithUser(ctx, userCtx)
		return RunSpaceWorkerTx(ctxWithUser, tx, spaceID, worker)
	})
}

func RunSpaceWorkerTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, worker spaceWorker) (err error) {
	userCtx := ctx.User()
	params := NewSpaceWorkerParams(userCtx, spaceID)
	return runSpaceWorkerTx(ctx, tx, params, nil, worker)
}

func runSpaceWorkerTx(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	params *SpaceWorkerParams,
	beforeWorker func(ctx context.Context) error,
	worker spaceWorker,
) (err error) {
	if beforeWorker != nil {
		if err = beforeWorker(ctx); err != nil {
			return fmt.Errorf("failed to run beforeWorker: %w", err)
		}
	}
	if err = worker(ctx, tx, params); err != nil {
		return fmt.Errorf("failed to execute space worker: %w", err)
	}
	for i, rec := range params.RecordUpdates {
		if rec.Record == nil {
			panic(fmt.Sprintf("worker %v returned params.RecordUpdates[%d] == nil", worker, i))
		}
	}
	if err = applySpaceUpdates(ctx, tx, params); err != nil {
		return fmt.Errorf("space worker failed to apply space record updates: %w", err)
	}
	if err = applyRecordUpdates(ctx, tx, params.RecordUpdates); err != nil {
		return fmt.Errorf("space worker failed to apply record updates: %w", err)
	}
	return
}

func applyRecordUpdates(ctx context.Context, tx dal.ReadwriteTransaction, recordUpdates []dalrecord.Updates) error {
	for i, rec := range recordUpdates {
		if rec.Record == nil {
			panic(fmt.Sprintf("recordUpdates[%d] == nil", i))
		}
		key := rec.Record.Key()
		if err := tx.Update(ctx, key, rec.Updates); err != nil {
			updateFieldNames := make([]string, len(rec.Updates))
			for _, u := range rec.Updates {
				fieldName := u.FieldName()
				if fieldName == "" {
					fieldName = strings.Join(u.FieldPath(), ".")
				}
				updateFieldNames = append(updateFieldNames, fieldName)
			}
			return fmt.Errorf(
				"failed to apply record updates (key=%s, updateFieldNames: %s): %w",
				key, strings.Join(updateFieldNames, ","), err)
		}
	}
	return nil
}

func applySpaceUpdates(ctx context.Context, tx dal.ReadwriteTransaction, params *SpaceWorkerParams) (err error) {
	if len(params.SpaceUpdates) == 0 && !params.Space.Record.HasChanged() {
		return
	}
	if spaceRecErr := params.Space.Record.Error(); spaceRecErr != nil {
		return fmt.Errorf("an attempt to update a space record with an error: %w", spaceRecErr)
	}
	if !params.Space.Record.HasChanged() {
		return fmt.Errorf("space record should be marked as changed before applying updates")
	}
	if err = params.Space.Data.Validate(); err != nil {
		return fmt.Errorf("space record is not valid before applying %d space updates: %w", len(params.SpaceUpdates), err)
	}
	if !params.Space.Record.Exists() {
		return tx.Insert(ctx, params.Space.Record)
	} else if len(params.SpaceUpdates) == 0 {
		return tx.Set(ctx, params.Space.Record)
	} else if err = TxUpdateSpace(ctx, tx, params.Started, params.Space, params.SpaceUpdates); err != nil {
		return fmt.Errorf("failed to update space record: %w", err)
	}
	return
}

func applySpaceModuleUpdates[D SpaceModuleDbo](
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	params *ModuleSpaceWorkerParams[D],
) (err error) {
	if len(params.SpaceModuleUpdates) == 0 && !params.SpaceModuleEntry.Record.HasChanged() {
		return nil
	}
	if err = params.SpaceModuleEntry.Record.Error(); err != nil && !dalrecord.IsNotFound(err) {
		return fmt.Errorf("an attempt to update a space module record that has an error: %w", err)
	}
	if !params.SpaceModuleEntry.Record.HasChanged() {
		return fmt.Errorf("space module record should be marked as changed before applying updates")
	}
	if err = params.SpaceModuleEntry.Data.Validate(); err != nil {
		return fmt.Errorf("space module record is not valid before applying space module updates: %w", err)
	}

	if params.SpaceModuleEntry.Record.Exists() {
		if len(params.SpaceModuleUpdates) == 0 {
			if err = tx.Set(ctx, params.SpaceModuleEntry.Record); err != nil {
				return fmt.Errorf("failed to set space module record: %w", err)
			}
		} else if err = txUpdateSpaceModule(ctx, tx, params.Started, params.SpaceModuleEntry, params.SpaceModuleUpdates); err != nil {
			return fmt.Errorf("failed to update space module record: %w", err)
		}
	} else if err = tx.Insert(ctx, params.SpaceModuleEntry.Record); err != nil {
		return fmt.Errorf("failed to insert space module record: %w", err)
	}
	return
}

// CreateSpaceItem creates a space item
func CreateSpaceItem[D SpaceModuleDbo](
	ctx facade.ContextWithUser,
	spaceRequest dto4spaceus.SpaceRequest,
	moduleID coretypes.ExtID,
	data D,
	worker func(
		ctx facade.ContextWithUser,
		tx dal.ReadwriteTransaction,
		spaceWorkerParams *ModuleSpaceWorkerParams[D],
	) (err error),
) (err error) {
	if worker == nil {
		panic("worker is nil")
	}
	if err = spaceRequest.Validate(); err != nil {
		return err
	}
	err = RunModuleSpaceWorkerWithUserCtx(ctx, spaceRequest.SpaceID, moduleID, data,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[D]) (err error) {
			if err = worker(ctx, tx, params); err != nil {
				return fmt.Errorf("failed to execute space worker passed to CreateSpaceItem: %w", err)
			}
			if err = params.Space.Data.Validate(); err != nil {
				return fmt.Errorf("space record is not valid after performing worker: %w", err)
			}
			return
		})
	if err != nil {
		return fmt.Errorf("failed to create a space item: %w", err)
	}
	return nil
}
