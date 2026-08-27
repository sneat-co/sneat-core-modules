package dal4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// authzTestSpaceDbo is a minimal, always-valid SpaceModuleDbo used to drive
// RunModuleSpaceWorkerTx in these tests without depending on a real
// extension's DBO.
type authzTestSpaceDbo struct {
	Touched bool
}

func (*authzTestSpaceDbo) Validate() error { return nil }

// seedAuthzTestSpace inserts a valid space record with the given type and
// member list directly (bypassing any facade), the way production data would
// already exist before RunModuleSpaceWorkerTx runs.
func seedAuthzTestSpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, spaceType coretypes.SpaceType, userIDs []string) {
	t.Helper()
	now := time.Now()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = spaceType
	dbo.Title = "Test space" // required for types (e.g. system) not exempted by SpaceBrief.Validate
	dbo.Status = dbmodels.StatusActive
	dbo.UserIDs = userIDs
	dbo.CreatedBy = "seed"
	dbo.CreatedAt = now
	dbo.UpdatedBy = "seed"
	dbo.UpdatedAt = now
	dbo.Version = 1
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, dbo)
	require.NoError(t, space.Data.Validate())
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, space.Record)
	}))
}

// runAuthzWorkerTx opens one real transaction against db and runs
// RunModuleSpaceWorkerTx as its very first operation — the same shape as the
// one confirmed live production caller, sneat-bots'
// createContactAndDebtusContact (dtb_transfer/new_contact_cmd.go), which
// starts its own transaction and immediately delegates to
// dal4spaceus.RunModuleSpaceWorkerTx.
func runAuthzWorkerTx(
	ctx facade.ContextWithUser,
	db dal.DB,
	spaceID coretypes.SpaceID,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error,
) error {
	return db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
		return RunModuleSpaceWorkerTx(ctxWithUser, tx, spaceID, "authz_test_module", new(authzTestSpaceDbo), worker)
	})
}

// noopAuthzWorker never touches params.GetRecords — this is the exact shape
// of the regression: a worker that never reads the space record must still
// be authorized by RunModuleSpaceWorkerTx itself.
func noopAuthzWorker(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
	return nil
}

// TestRunModuleSpaceWorkerTx_RejectsNonMemberWithoutGetRecords is the
// regression test motivating this change: before the fix, RunModuleSpaceWorkerTx
// ran the worker unconditionally when the worker never called
// params.GetRecords, so a non-member could act on a space it does not belong
// to. FAILS before the fix (worker runs, err is nil), PASSES after.
func TestRunModuleSpaceWorkerTx_RejectsNonMemberWithoutGetRecords(t *testing.T) {
	const spaceID coretypes.SpaceID = "space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1"})

	ctx := facade.NewContextWithUserID(context.Background(), "intruder")
	err := runAuthzWorkerTx(ctx, db, spaceID, noopAuthzWorker)

	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

// TestRunModuleSpaceWorkerTx_AllowsMemberWithoutGetRecords proves the fix does
// not reject legitimate callers: a member of the space is allowed to run a
// worker that never calls GetRecords.
func TestRunModuleSpaceWorkerTx_AllowsMemberWithoutGetRecords(t *testing.T) {
	const spaceID coretypes.SpaceID = "space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1"})

	ctx := facade.NewContextWithUserID(context.Background(), "member1")
	var ran bool
	err := runAuthzWorkerTx(ctx, db, spaceID, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
		ran = true
		return nil
	})

	require.NoError(t, err)
	require.True(t, ran, "worker should have run for a member")
}

// TestRunModuleSpaceWorkerTx_SystemSpaceAllowsNonMember proves the fix mirrors
// (and does not tighten) the system-space rule: membership is not required
// for a system space, only authentication.
func TestRunModuleSpaceWorkerTx_SystemSpaceAllowsNonMember(t *testing.T) {
	const spaceID coretypes.SpaceID = "system_space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeSystem, nil)

	ctx := facade.NewContextWithUserID(context.Background(), "any_authenticated_user")
	var ran bool
	err := runAuthzWorkerTx(ctx, db, spaceID, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
		ran = true
		return nil
	})

	require.NoError(t, err)
	require.True(t, ran, "worker should have run for any authenticated user on a system space")
}

// TestRunModuleSpaceWorkerTx_RejectsUnauthenticatedOnSystemSpace proves an
// empty userID is still rejected for a system space, matching
// RunModuleSpaceWorkerWithUserCtx's existing rule.
func TestRunModuleSpaceWorkerTx_RejectsUnauthenticatedOnSystemSpace(t *testing.T) {
	const spaceID coretypes.SpaceID = "system_space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeSystem, nil)

	// facade.NewContextWithUserID panics on an empty userID by design (it
	// signals a caller bug), so an anonymous context here is built directly
	// with a nil UserContext — SpaceWorkerParams.UserID() treats that as "".
	ctx := facade.NewContextWithUser(context.Background(), nil)
	err := runAuthzWorkerTx(ctx, db, spaceID, noopAuthzWorker)

	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

// TestRunModuleSpaceWorkerTx_NoReadAfterWriteError guards against trading the
// authorization gap for a read-after-write bug: RunModuleSpaceWorkerTx now
// reads the space record transactionally before the worker runs. This test
// runs RunModuleSpaceWorkerTx as the first operation of a real transaction
// (the same shape as its one confirmed live caller,
// sneat-bots/.../new_contact_cmd.go's createContactAndDebtusContact), has the
// worker call params.GetRecords again (as real workers do) and then queue a
// write, and asserts the transaction commits cleanly against dalgo2memory's
// Firestore profile — which enforces strict read-before-write ordering and
// would fail the transaction if our new read happened after any write, or if
// the worker's own read happened after a write queued by another step.
func TestRunModuleSpaceWorkerTx_NoReadAfterWriteError(t *testing.T) {
	const spaceID coretypes.SpaceID = "space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1"})

	ctx := facade.NewContextWithUserID(context.Background(), "member1")
	err := runAuthzWorkerTx(ctx, db, spaceID, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
		// Mirrors real workers (e.g. debtus' createContactAndDebtusContact),
		// which call GetRecords before queuing any write.
		if err := params.GetRecords(ctx, tx); err != nil {
			return err
		}
		params.SpaceModuleEntry.Data.Touched = true
		params.AddSpaceModuleUpdates(update.ByFieldName("touched", true))
		return nil
	})

	require.NoError(t, err)
}

// TestRunModuleSpaceWorkerTx_GetRecordsReusesAuthorizationRead asserts the
// double-read-avoidance decision made for this change: a worker calling
// params.GetRecords(ctx, tx) with no extra records after RunModuleSpaceWorkerTx
// already authorized (and thereby loaded) the space record must not issue a
// second GetMulti call for that same document.
func TestRunModuleSpaceWorkerTx_GetRecordsReusesAuthorizationRead(t *testing.T) {
	const spaceID coretypes.SpaceID = "space1"
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{"member1"})

	ctx := facade.NewContextWithUserID(context.Background(), "member1")
	err := db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
		counting := &spaceReadCountingTx{ReadwriteTransaction: tx}
		err := RunModuleSpaceWorkerTx(ctxWithUser, counting, spaceID, "authz_test_module", new(authzTestSpaceDbo), func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			// No extra records: a plain params.GetRecords(ctx, tx) call is the
			// common real-worker pattern.
			return params.GetRecords(ctx, tx)
		})
		if err != nil {
			return err
		}
		require.Equal(t, 1, counting.spaceReads, "space record must be read exactly once across the authorization check and the worker's GetRecords call")
		return nil
	})
	require.NoError(t, err)
}

// spaceReadCountingTx wraps a dal.ReadwriteTransaction and counts how many
// GetMulti calls include the "spaces" collection, so tests can assert the
// space record is not fetched twice within one transaction.
type spaceReadCountingTx struct {
	dal.ReadwriteTransaction
	spaceReads int
}

func (c *spaceReadCountingTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, rec := range records {
		if rec.Key().Collection() == dbo4spaceus.SpacesCollection {
			c.spaceReads++
		}
	}
	return c.ReadwriteTransaction.GetMulti(ctx, records)
}
