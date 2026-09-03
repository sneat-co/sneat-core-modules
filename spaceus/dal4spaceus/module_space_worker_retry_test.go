package dal4spaceus

import (
	"context"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readStoredSpaceUserIDs reads space.userIDs straight from the store, outside
// any transaction — what another client would actually see after the commit.
func readStoredSpaceUserIDs(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) []string {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	return space.Data.UserIDs
}

// addUserToStoredSpace commits an INDEPENDENT transaction that appends userID
// to the stored space document — the concurrent writer in the lost-update
// scenario.
//
// It deliberately starts from context.Background() rather than the worker's
// ctx: dalgo2memory stamps a transaction-in-progress key on the context it
// hands the callback and rejects a nested transaction started from it, which
// is exactly right — this is meant to be a SEPARATE, concurrently committing
// transaction, and a clean context is how you say so.
func addUserToStoredSpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, userID string) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			space := dbo4spaceus.NewSpaceEntry(spaceID)
			if err := tx.Get(ctx, space.Record); err != nil {
				return err
			}
			updates := space.Data.AddUserID(userID)
			if len(updates) == 0 {
				return nil
			}
			space.Record.MarkAsChanged()
			return tx.Update(ctx, space.Key, updates)
		}))
}

// requireNoUpdateFieldPathPrefixOrDuplicate is the structural guard from the
// invitus claim path (facade4invitus.findFieldPathPrefixOrDuplicate) applied to
// the space document's update set.
//
// Firestore refuses an update set holding a field path together with its own
// prefix, or the same path twice, client-side in DocumentRef.Update ->
// checkNoDupOrPrefix, in EITHER order. SpaceUpdates accumulating across retry
// attempts is precisely how the duplicate case arises here, so the assertion
// belongs on the final list.
//
// It is a small local copy rather than a shared helper: promoting one is a
// cross-package decision already flagged in #201, and this file needs three
// lines of it.
func requireNoUpdateFieldPathPrefixOrDuplicate(t *testing.T, updates []update.Update) {
	t.Helper()
	paths := make([]string, 0, len(updates))
	for _, u := range updates {
		if fp := u.FieldPath(); len(fp) > 0 {
			paths = append(paths, strings.Join(fp, "."))
		} else {
			paths = append(paths, u.FieldName())
		}
	}
	for i, a := range paths {
		for j, b := range paths {
			if i == j {
				continue
			}
			require.Falsef(t, a == b && i < j,
				"updates[%d] and updates[%d] both write %q: Firestore refuses duplicate field paths"+
					" in one update set; full set: %v", i, j, a, paths)
			require.Falsef(t, strings.HasPrefix(b, a+"."),
				"updates[%d] %q is a prefix of updates[%d] %q: Firestore refuses a field path and its"+
					" own prefix in one update set; full set: %v", i, a, j, b, paths)
		}
	}
}

// TestRunModuleSpaceWorkerWithUserCtx_RetryDoesNotCommitStaleSpaceUserIDs is
// the regression test for issue #202, driven by a REAL backend retry rather
// than a simulated one.
//
// sneatcoretesting.NewMemoryDB is dalgo2memory's Firestore profile: optimistic
// concurrency with genuine write-conflict detection and bounded auto-retry, so
// the concurrent write below aborts attempt 1 the same way Firestore would.
//
// The scenario is the one in the issue. Stored userIDs are [A, B]; the worker
// adds claimant X; between attempt 1 and attempt 2 an independent transaction
// adds C.
//
//   - BEFORE the fix, SpaceWorkerParams was built once outside the transaction,
//     so attempt 2 inherited spaceRecordLoaded == true (no re-read, in-memory
//     userIDs still [A, B, X]) and inherited attempt 1's queued
//     userIDs = [A, B, X]. The retry committed that, ERASING C.
//   - AFTER the fix, params are per attempt: attempt 2 re-reads [A, B, C] and
//     queues [A, B, C, X].
//
// Because space.userIDs is the fleet's Firestore read gate, erasing C silently
// removes C's access to the entire space subtree.
func TestRunModuleSpaceWorkerWithUserCtx_RetryDoesNotCommitStaleSpaceUserIDs(t *testing.T) {
	const (
		spaceID              = coretypes.SpaceID("space1")
		memberA              = "userA"
		memberB              = "userB"
		concurrentC          = "userC"
		claimantX            = "userX"
		moduleID             = coretypes.ExtID("retry_test_module")
		concurrentWriteAfter = 1 // inject the conflict during attempt 1 only
	)

	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA, memberB})

	ctx := facade.NewContextWithUserID(
		facade.WithSneatDB(context.Background(), db), memberA)

	var (
		attempts            int
		updatesSeenOnEntry  []int
		finalSpaceUpdates   []update.Update
		userIDsSeenByWorker [][]string
	)

	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo),
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			attempts++
			// Captured BEFORE the worker queues anything: a fresh attempt must
			// start with an empty queue.
			updatesSeenOnEntry = append(updatesSeenOnEntry, len(params.SpaceUpdates))

			if err := params.GetRecords(ctx, tx); err != nil {
				return err
			}
			userIDsSeenByWorker = append(userIDsSeenByWorker,
				append([]string(nil), params.Space.Data.UserIDs...))

			if attempts == concurrentWriteAfter {
				// A concurrent client commits while this attempt is in flight.
				// This both changes the stored data and bumps the version the
				// attempt read, so its commit loses and dalgo retries.
				addUserToStoredSpace(t, db, spaceID, concurrentC)
			}

			// The shape of the real consumer, facade4invitus'
			// updateContactusSpaceRecord: add the claimant to space.userIDs.
			if !params.Space.Data.HasUserID(claimantX) {
				updates := params.Space.Data.AddUserID(claimantX)
				params.Space.Record.MarkAsChanged()
				params.SpaceUpdates = append(params.SpaceUpdates, updates...)
			}
			finalSpaceUpdates = append([]update.Update(nil), params.SpaceUpdates...)
			return nil
		})
	require.NoError(t, err)

	require.GreaterOrEqual(t, attempts, 2,
		"the concurrent write must actually have forced a retry, otherwise this test proves nothing")

	stored := readStoredSpaceUserIDs(t, db, spaceID)
	assert.ElementsMatch(t, []string{memberA, memberB, concurrentC, claimantX}, stored,
		"the retry must commit the claimant ON TOP OF the concurrent write, not on top of"+
			" attempt 1's stale snapshot (that would erase %q and with it their read access"+
			" to the whole space subtree)", concurrentC)
	assert.Contains(t, stored, concurrentC, "the concurrent membership write must survive the retry")

	// Every attempt starts from stored state, so no attempt inherits a queue.
	for i, n := range updatesSeenOnEntry {
		assert.Zerof(t, n, "attempt %d started with %d already-queued space updates:"+
			" SpaceUpdates must not accumulate across attempts", i+1, n)
	}

	// And the last attempt re-read the concurrent write rather than reusing the
	// previous attempt's snapshot.
	require.NotEmpty(t, userIDsSeenByWorker)
	assert.Contains(t, userIDsSeenByWorker[len(userIDsSeenByWorker)-1], concurrentC,
		"the final attempt must have re-read the space record transactionally")

	requireNoUpdateFieldPathPrefixOrDuplicate(t, finalSpaceUpdates)
}

// TestRunModuleSpaceWorkerWithUserCtx_SpaceUpdatesDoNotAccumulateAcrossAttempts
// isolates the accumulation half of #202 from the staleness half.
//
// A worker that queues a space update unconditionally on every attempt is the
// worst case: with shared params the queue grows by one per attempt, so the
// committed set contains the same field path several times — which Firestore
// refuses outright (checkNoDupOrPrefix). With per-attempt params the queue is
// always exactly what this attempt put in it.
func TestRunModuleSpaceWorkerWithUserCtx_SpaceUpdatesDoNotAccumulateAcrossAttempts(t *testing.T) {
	const (
		spaceID  = coretypes.SpaceID("space1")
		memberA  = "userA"
		moduleID = coretypes.ExtID("retry_test_module")
	)

	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})

	ctx := facade.NewContextWithUserID(
		facade.WithSneatDB(context.Background(), db), memberA)

	var (
		attempts          int
		queueLenAtCommit  []int
		finalSpaceUpdates []update.Update
	)

	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo),
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			attempts++
			if err := params.GetRecords(ctx, tx); err != nil {
				return err
			}
			if attempts == 1 {
				addUserToStoredSpace(t, db, spaceID, "concurrent")
			}
			// Unconditional: this worker does NOT guard on current state, so
			// only per-attempt params can keep the queue at one entry.
			params.Space.Record.MarkAsChanged()
			params.SpaceUpdates = append(params.SpaceUpdates,
				update.ByFieldName("title", "Retitled"))
			queueLenAtCommit = append(queueLenAtCommit, len(params.SpaceUpdates))
			finalSpaceUpdates = append([]update.Update(nil), params.SpaceUpdates...)
			return nil
		})
	require.NoError(t, err)
	require.GreaterOrEqual(t, attempts, 2, "a retry must actually have happened")

	for i, n := range queueLenAtCommit {
		assert.Equalf(t, 1, n,
			"attempt %d queued %d space updates: with shared params the queue grows by one"+
				" per attempt and the commit carries duplicate field paths", i+1, n)
	}
	requireNoUpdateFieldPathPrefixOrDuplicate(t, finalSpaceUpdates)
}

// TestRunModuleSpaceWorkerWithUserCtx_ReadsSpaceRecordOncePerAttempt guards the
// cost side of the fix. The runner now loads the space record transactionally
// up front so a worker that never calls GetRecords still sees populated
// Space.Data (as it did from the pre-transaction snapshot before). That read
// must be REUSED, not added to: GetRecords drops an explicitly-passed
// Space.Record once it has already been read in this attempt.
func TestRunModuleSpaceWorkerWithUserCtx_ReadsSpaceRecordOncePerAttempt(t *testing.T) {
	const (
		spaceID  = coretypes.SpaceID("space1")
		memberA  = "userA"
		moduleID = coretypes.ExtID("retry_test_module")
	)

	for name, getRecords := range map[string]func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error{
		"worker never calls GetRecords": func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return nil
		},
		"worker calls GetRecords implicitly": func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return params.GetRecords(ctx, tx)
		},
		"worker passes Space.Record explicitly": func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return params.GetRecords(ctx, tx, params.Space.Record)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})
			counting := &spaceReadCountingDB{DB: db}

			ctx := facade.NewContextWithUserID(
				facade.WithSneatDB(context.Background(), counting), memberA)

			var populated bool
			err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo),
				func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
					if err := getRecords(ctx, tx, params); err != nil {
						return err
					}
					// The contract preserved from the pre-transaction snapshot:
					// Space.Data is populated whether or not the worker reads it.
					populated = params.Space.Data.Type != "" &&
						len(params.Space.Data.UserIDs) > 0
					return nil
				})
			require.NoError(t, err)
			assert.True(t, populated,
				"Space.Data must be populated for the worker even when it never calls GetRecords")
			assert.Equal(t, 1, counting.txSpaceReads,
				"the space document must be read exactly once per attempt inside the transaction")
		})
	}
}

// spaceReadCountingDB counts transactional reads: both the number of space
// DOCUMENTS read and the number of read CALLS (round trips) issued.
//
// Both numbers matter and they are not the same. Documents-per-attempt was
// already one before this change; the number of read ROUND TRIPS is what an
// earlier revision of it silently doubled, because each GetMulti is its own
// serialized RPC inside a Firestore transaction. txReadCalls exists so that
// regression is pinned rather than argued about.
type spaceReadCountingDB struct {
	dal.DB
	txSpaceReads int
	txReadCalls  int
}

func (d *spaceReadCountingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &spaceReadCountingRWTx{ReadwriteTransaction: tx, db: d})
	}, options...)
}

type spaceReadCountingRWTx struct {
	dal.ReadwriteTransaction
	db *spaceReadCountingDB
}

func (c *spaceReadCountingRWTx) Get(ctx context.Context, rec dalrecord.Record) error {
	c.db.txReadCalls++
	if rec.Key().Collection() == dbo4spaceus.SpacesCollection {
		c.db.txSpaceReads++
	}
	return c.ReadwriteTransaction.Get(ctx, rec)
}

func (c *spaceReadCountingRWTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	c.db.txReadCalls++
	for _, rec := range records {
		if rec.Key().Collection() == dbo4spaceus.SpacesCollection {
			c.db.txSpaceReads++
		}
	}
	return c.ReadwriteTransaction.GetMulti(ctx, records)
}

// TestRunModuleSpaceWorkerWithUserCtx_OneReadRoundTripPerAttempt pins the read
// COST of the per-attempt transactional load, which is a different measurement
// from "how many documents are read".
//
// Documents per attempt were already one each. What matters here is the number
// of read CALLS: in Firestore every GetMulti is its own serialized read RPC
// inside the transaction, so issuing the space read and the module read
// separately would add a round trip to every module space worker in the fleet
// AND lengthen the transaction's read window — raising the conflict probability
// on exactly the hot space document this machinery protects.
//
// An earlier revision of this change did precisely that (measured: 2 calls on
// the branch vs 1 on main, same fixture). loadSpaceAndModuleRecords batches
// both documents into one GetMulti, and GetRecords reuses it, so the common
// shapes stay at ONE. This test is what stops that regressing again.
func TestRunModuleSpaceWorkerWithUserCtx_OneReadRoundTripPerAttempt(t *testing.T) {
	const (
		spaceID  = coretypes.SpaceID("space1")
		memberA  = "userA"
		moduleID = coretypes.ExtID("retry_test_module")
	)

	for name, worker := range map[string]func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error{
		"worker never calls GetRecords": func(facade.ContextWithUser, dal.ReadwriteTransaction, *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return nil
		},
		"worker calls GetRecords implicitly": func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return params.GetRecords(ctx, tx)
		},
		"worker passes Space.Record explicitly": func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return params.GetRecords(ctx, tx, params.Space.Record)
		},
		"worker passes the module record explicitly": func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			return params.GetRecords(ctx, tx, params.SpaceModuleEntry.Record)
		},
	} {
		t.Run(name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})
			counting := &spaceReadCountingDB{DB: db}

			ctx := facade.NewContextWithUserID(
				facade.WithSneatDB(context.Background(), counting), memberA)

			require.NoError(t, RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo), worker))

			assert.Equal(t, 1, counting.txReadCalls,
				"expected exactly ONE in-transaction read round trip per attempt;"+
					" the space and module documents must be batched into a single GetMulti")
			assert.Equal(t, 1, counting.txSpaceReads,
				"and the space document must still be read exactly once")
		})
	}
}

// TestRunModuleSpaceWorkerWithUserCtx_ModuleRecordLoadedUpFront covers the
// consequence of batching: the module record is now read even by a worker that
// never asks for it, so it arrives carrying a not-found error for a space whose
// module document has never been written.
//
// That must remain harmless — applySpaceModuleUpdates tolerates IsNotFound —
// otherwise batching would have traded a round trip for a broken first write.
func TestRunModuleSpaceWorkerWithUserCtx_ModuleRecordLoadedUpFront(t *testing.T) {
	const (
		spaceID  = coretypes.SpaceID("space1")
		memberA  = "userA"
		moduleID = coretypes.ExtID("retry_test_module")
	)
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), memberA)

	var (
		moduleRecordErr    error
		moduleRecordExists bool
		moduleRecordSeen   bool
	)
	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo),
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			// No GetRecords call at all: the record must already be loaded.
			moduleRecordSeen = true
			moduleRecordErr = params.SpaceModuleEntry.Record.Error()
			moduleRecordExists = params.SpaceModuleEntry.Record.Exists()
			params.SpaceModuleEntry.Data.Touched = true
			params.AddSpaceModuleUpdates(update.ByFieldName("touched", true))
			return nil
		})
	require.NoError(t, err, "an absent module record must not fail the worker or the write")
	require.True(t, moduleRecordSeen, "the worker did not run")
	// dalgo2memory reports an absent document as Exists()==false with a NIL
	// error, so that — not IsNotFound — is the contract the batched load has to
	// leave intact for a worker that never calls GetRecords.
	assert.False(t, moduleRecordExists,
		"a module document that has never been written must arrive as not-existing")
	assert.NoError(t, moduleRecordErr,
		"an absent module record must not carry an error that would trip applySpaceModuleUpdates")

	// And the write landed despite the record having been read as not-found.
	stored := dalrecord.NewRecordWithData(
		dalrecord.NewKeyWithParentAndID(dbo4spaceus.NewSpaceKey(spaceID), dbo4spaceus.SpaceModulesCollection, moduleID),
		new(authzTestSpaceDbo))
	require.NoError(t, db.Get(context.Background(), stored), "module record was not persisted")
}

// TestGetRecords_ForeignSpaceRecordIsStillFetched pins the shape that makes the
// already-read drop safe, and that a plausible "simplification" would break.
//
// withoutRecord compares by RECORD IDENTITY, not by key. trackus'
// share_tracker.go passes GetRecords a SpaceEntry for a DIFFERENT space
// (`targetSpace`), and that read must still be issued. Switching the comparison
// to keys would keep every existing test green while silently handing that
// worker an unpopulated foreign space record — so this test exists to fail if
// anyone does.
func TestGetRecords_ForeignSpaceRecordIsStillFetched(t *testing.T) {
	const (
		spaceID      = coretypes.SpaceID("space1")
		otherSpaceID = coretypes.SpaceID("space2")
		memberA      = "userA"
		moduleID     = coretypes.ExtID("retry_test_module")
	)
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})
	seedAuthzTestSpace(t, db, otherSpaceID, coretypes.SpaceTypeFamily, []string{memberA})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), memberA)

	var foreign dbo4spaceus.SpaceEntry
	err := RunModuleSpaceWorkerWithUserCtx(ctx, spaceID, moduleID, new(authzTestSpaceDbo),
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			foreign = dbo4spaceus.NewSpaceEntry(otherSpaceID)
			return params.GetRecords(ctx, tx, foreign.Record)
		})
	require.NoError(t, err)

	require.NotNil(t, foreign.Data)
	assert.Equal(t, "Test space", foreign.Data.Title,
		"the foreign space record was dropped instead of being fetched:"+
			" the already-read drop must compare by record identity, not by key")
	assert.True(t, foreign.Record.Exists(), "foreign space record should have been loaded")
}

// TestRunReadonlyModuleSpaceWorker_RetryStartsFromStoredState covers the
// read-only runner, which this change also moved to per-attempt params and
// which had no test of its own at all.
//
// Same hazard as the read-write runner: params built once outside the
// transaction carry attempt 1's spaceRecordLoaded flag into attempt 2, so the
// retry never re-reads and the worker answers from a stale snapshot. A
// read-only worker returning stale data is quieter than a lost write, but it is
// the same defect.
func TestRunReadonlyModuleSpaceWorker_RetryStartsFromStoredState(t *testing.T) {
	const (
		spaceID     = coretypes.SpaceID("space1")
		memberA     = "userA"
		concurrentC = "userC"
		moduleID    = coretypes.ExtID("retry_test_module")
	)
	db := sneatcoretesting.NewMemoryDB()
	seedAuthzTestSpace(t, db, spaceID, coretypes.SpaceTypeFamily, []string{memberA})
	ctx := facade.WithSneatDB(context.Background(), db)
	userCtx := facade.NewUserContext(memberA)

	var (
		attempts  int
		seenPerTx [][]string
	)
	err := RunReadonlyModuleSpaceWorker(ctx, userCtx,
		dto4spaceus.SpaceRequest{SpaceID: spaceID}, moduleID, new(authzTestSpaceDbo),
		func(ctx context.Context, tx dal.ReadTransaction, params *ModuleSpaceWorkerParams[*authzTestSpaceDbo]) error {
			attempts++
			if err := params.GetRecords(ctx, tx); err != nil {
				return err
			}
			seenPerTx = append(seenPerTx, append([]string(nil), params.Space.Data.UserIDs...))
			if attempts == 1 {
				// A concurrent client commits mid-attempt, forcing a retry.
				addUserToStoredSpace(t, db, spaceID, concurrentC)
			}
			// A read-only worker still has to mark the transaction as writing
			// nothing; returning nil is enough.
			return nil
		})
	require.NoError(t, err)
	require.GreaterOrEqual(t, attempts, 2, "the concurrent write must have forced a retry")

	require.NotEmpty(t, seenPerTx)
	assert.Contains(t, seenPerTx[len(seenPerTx)-1], concurrentC,
		"the final attempt must have re-read the space record rather than reusing"+
			" the previous attempt's snapshot")
}
