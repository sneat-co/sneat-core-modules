package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func insertSpaceDbo(t *testing.T, db dal.DB, id string, spaceType coretypes.SpaceType, modules []string, parentID string, userIDs ...string) {
	t.Helper()
	seedSpace(t, db, id, id+" title", spaceType, parentID, userIDs)
	if len(modules) == 0 {
		return
	}
	space := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(id))
	require.NoError(t, db.Get(context.Background(), space.Record))
	space.Data.Modules = modules
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, space.Record)
		}))
}

func backfillFixture(t *testing.T) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	insertSpaceDbo(t, db, "venue", coretypes.SpaceTypeCompany, []string{"gametable"}, "", "u1", "u2")
	insertSpaceDbo(t, db, "devs", coretypes.SpaceTypeTeam, nil, "venue", "u1")
	insertSpaceDbo(t, db, "home", coretypes.SpaceTypeFamily, nil, "", "u1")
	insertSpaceDbo(t, db, "empty", coretypes.SpaceTypeCompany, []string{"gametable"}, "")
	insertBriefUser(t, db, "u1", map[string]*dbo4userus.UserSpaceBrief{
		"venue": companyBrief(nil, ""),
		"devs":  companyBrief(nil, ""),
		"home":  companyBrief(nil, ""),
	})
	insertBriefUser(t, db, "u2", map[string]*dbo4userus.UserSpaceBrief{
		"venue": companyBrief([]string{"gametable"}, ""),
	})
	return db
}

func TestBackfillMemberSpaceBriefs_ZeroOptionsIsADryRun(t *testing.T) {
	db := backfillFixture(t)
	contract := newFirestoreContractDB(db)

	result, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{})
	require.NoError(t, err)
	assert.Empty(t, contract.rwTxWrites, "a dry run opens no read-write transaction")

	assert.Equal(t, 4, result.Scanned)
	assert.Equal(t, 3, result.Candidates, "the family space has no modules or parent")
	assert.ElementsMatch(t, []string{"venue", "devs"}, result.UpdatedSpaceIDs)
	assert.Equal(t, 2, result.UpdatedBriefs, "u1 twice; u2 is already in step")
	assert.Empty(t, loadBrief(t, db, "u1", "venue").Modules, "nothing is written")
}

func TestBackfillMemberSpaceBriefs_ApplySyncsAndIsIdempotent(t *testing.T) {
	db := backfillFixture(t)
	contract := newFirestoreContractDB(db)

	result, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Equal(t, 2, result.UpdatedBriefs)
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, "u1", "venue").Modules)
	assert.Equal(t, "venue", loadBrief(t, db, "u1", "devs").ParentSpaceID)
	assertUserValid(t, db, "u1")

	again, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Zero(t, again.UpdatedBriefs)
	assert.Empty(t, again.UpdatedSpaceIDs)
}

// bigSpaceFixture stores space "big" with one member more than a transaction
// syncs, each holding a stale brief of it.
func bigSpaceFixture(t *testing.T, db dal.DB) (members []string) {
	t.Helper()
	members = make([]string, 0, maxInlineBriefSyncMembers+1)
	for i := range maxInlineBriefSyncMembers + 1 {
		id := fmt.Sprintf("m%03d", i)
		members = append(members, id)
		insertBriefUser(t, db, id, map[string]*dbo4userus.UserSpaceBrief{"big": companyBrief(nil, "")})
	}
	insertSpaceDbo(t, db, "big", coretypes.SpaceTypeCompany, []string{"gametable"}, "", members...)
	return members
}

// afterTxDB counts read-write transactions: it runs after (if set) once the
// first one has committed, and fails the one numbered fail (from 1).
type afterTxDB struct {
	dal.DB
	n     int
	fail  int
	after func()
}

func (db *afterTxDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	db.n++
	if db.n == db.fail {
		return errInjected
	}
	if err := db.DB.RunReadwriteTransaction(ctx, f, options...); err != nil {
		return err
	}
	if db.n == 1 && db.after != nil {
		db.after()
	}
	return nil
}

func TestBackfillMemberSpaceBriefs_AMemberLeavingBetweenChunksSkipsNoOne(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	members := bigSpaceFixture(t, db)
	contract := newFirestoreContractDB(db)
	leave := func() {
		// The first member, synced in the first chunk, leaves the space: a
		// numeric offset into the new list would now skip the last member.
		space := dbo4spaceus.NewSpaceEntry("big")
		require.NoError(t, db.Get(context.Background(), space.Record))
		space.Data.UserIDs = space.Data.UserIDs[1:]
		require.NoError(t, db.RunReadwriteTransaction(context.Background(),
			func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(ctx, space.Record)
			}))
	}

	result, err := BackfillMemberSpaceBriefs(context.Background(), &afterTxDB{DB: contract, after: leave}, BackfillOptions{Apply: true})
	require.NoError(t, err)

	assert.Equal(t, []int{maxInlineBriefSyncMembers, 1}, contract.rwTxWrites)
	assert.Equal(t, maxInlineBriefSyncMembers+1, result.UpdatedBriefs)
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, members[len(members)-1], "big").Modules)
}

func TestBackfillMemberSpaceBriefs_SyncsLargeSpacesInChunks(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	members := bigSpaceFixture(t, db)

	contract := newFirestoreContractDB(db)
	result, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{Apply: true})
	require.NoError(t, err)

	assert.Equal(t, []int{maxInlineBriefSyncMembers, 1}, contract.rwTxWrites, "one transaction per chunk of members")
	assert.Equal(t, maxInlineBriefSyncMembers+1, result.UpdatedBriefs)
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, members[len(members)-1], "big").Modules)
}

func stubSpacePages(t *testing.T, pages func(after string) ([]dalrecord.Record, error)) {
	t.Helper()
	previous := readSpacePage
	readSpacePage = func(_ context.Context, _ dal.DB, after string, _ int) ([]dalrecord.Record, error) {
		return pages(after)
	}
	t.Cleanup(func() { readSpacePage = previous })
}

func spaceRecord(id string, data any) dalrecord.Record {
	key := dalrecord.NewIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, nil)
	if id != "" {
		key = dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, id)
	}
	return dalrecord.NewRecordWithData(key, data).SetError(nil)
}

// withModules1 is a scanned space with a module marker and one member.
func withModules1() *spaceScan {
	return &spaceScan{Modules: []string{"gametable"}, UserIDs: []string{"u1"}}
}

// fullPage returns a full page of scanned spaces with IDs prefix000, prefix001…
func fullPage(prefix string) []dalrecord.Record {
	page := make([]dalrecord.Record, backfillPageSize)
	for i := range page {
		page[i] = spaceRecord(fmt.Sprintf("%s%03d", prefix, i), &spaceScan{})
	}
	return page
}

func TestBackfillMemberSpaceBriefs_ReportsListFailure(t *testing.T) {
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) { return nil, errInjected })
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
}

func TestBackfillMemberSpaceBriefs_ReadsPageAfterPage(t *testing.T) {
	var asked []string
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		asked = append(asked, after)
		if after != "" {
			return nil, nil
		}
		return fullPage("s"), nil
	})

	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, backfillPageSize, result.Scanned)
	assert.Equal(t, []string{"", fmt.Sprintf("s%03d", backfillPageSize-1)}, asked)
}

func TestBackfillMemberSpaceBriefs_StopsOnAPageEndingWithoutAnID(t *testing.T) {
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) {
		page := make([]dalrecord.Record, backfillPageSize)
		for i := range page {
			page[i] = spaceRecord("", &spaceScan{})
		}
		return page, nil
	})
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorContains(t, err, "no string ID")
}

func TestBackfillMemberSpaceBriefs_SkipsUnusableRecords(t *testing.T) {
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) {
		return []dalrecord.Record{
			spaceRecord("x", &dbo4userus.UserDbo{}),
			spaceRecord("Not A Space ID!", withModules1()),
			spaceRecord("gone", withModules1()),
			// No members: skipped without a transaction, which would
			// otherwise report it vanished too.
			spaceRecord("lonely", &spaceScan{Modules: []string{"gametable"}}),
		}, nil
	})

	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Equal(t, 4, result.Scanned)
	assert.Equal(t, 3, result.Candidates)
	assert.Equal(t, []string{"Not A Space ID!"}, result.InvalidSpaceIDs)
	assert.Equal(t, 1, result.Vanished, "a space deleted since the scan is skipped, not fatal")
	assert.Empty(t, result.FailedSpaces)
	assert.Equal(t, "lonely", result.LastSpaceID)
}

// assertFailedSpaces checks the run went on past every failing space and
// recorded each one with the injected error.
func assertFailedSpaces(t *testing.T, result BackfillResult, err error, spaceIDs ...string) {
	t.Helper()
	require.NoError(t, err, "a space that fails to sync does not stop the run")
	assert.Equal(t, 4, result.Scanned)
	require.Len(t, result.FailedSpaces, len(spaceIDs))
	for _, id := range spaceIDs {
		assert.Contains(t, result.FailedSpaces[id], errInjected.Error(), id)
	}
	assert.Empty(t, result.UpdatedSpaceIDs)
	assert.Equal(t, "venue", result.LastSpaceID)
}

func TestBackfillMemberSpaceBriefs_RecordsSpaceReadFailure(t *testing.T) {
	db := backfillFixture(t)
	result, err := BackfillMemberSpaceBriefs(context.Background(), failSpaceReadDB{DB: db}, BackfillOptions{})
	assertFailedSpaces(t, result, err, "devs", "venue")
}

func TestBackfillMemberSpaceBriefs_RecordsMemberReadFailure(t *testing.T) {
	db := backfillFixture(t)
	result, err := BackfillMemberSpaceBriefs(context.Background(), failUsersReadDB{DB: db}, BackfillOptions{Apply: true})
	assertFailedSpaces(t, result, err, "devs", "venue")
}

func TestBackfillMemberSpaceBriefs_RecordsWriteFailure(t *testing.T) {
	db := backfillFixture(t)
	result, err := BackfillMemberSpaceBriefs(context.Background(), &faultyDeleteDB{DB: db, failUpdate: true}, BackfillOptions{Apply: true})
	assertFailedSpaces(t, result, err, "devs", "venue")
}

func TestBackfillMemberSpaceBriefs_CountsChunksCommittedBeforeAFailure(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	members := bigSpaceFixture(t, db)
	// The second chunk's transaction fails; the first one's writes stand.
	result, err := BackfillMemberSpaceBriefs(context.Background(), &afterTxDB{DB: db, fail: 2}, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Contains(t, result.FailedSpaces["big"], errInjected.Error())
	assert.Equal(t, []string{"big"}, result.UpdatedSpaceIDs)
	assert.Equal(t, maxInlineBriefSyncMembers, result.UpdatedBriefs)
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, members[0], "big").Modules)
	assert.Empty(t, loadBrief(t, db, members[len(members)-1], "big").Modules)
}

// failSpaceReadDB fails the read-only transaction's read of a space.
type failSpaceReadDB struct{ dal.DB }

func (db failSpaceReadDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, failSpaceReadTx{ReadTransaction: tx})
	}, options...)
}

type failSpaceReadTx struct{ dal.ReadTransaction }

func (failSpaceReadTx) Get(context.Context, dalrecord.Record) error { return errInjected }

func TestSpacePage_ReadsKeysAndDataInPages(t *testing.T) {
	db := backfillFixture(t)
	first, err := spacePage(context.Background(), db, "", 2)
	require.NoError(t, err)
	require.Len(t, first, 2)
	last, _ := first[1].Key().ID.(string)
	rest, err := spacePage(context.Background(), db, last, 10)
	require.NoError(t, err)

	var ids []string
	scanned := map[string]*spaceScan{}
	for _, rec := range append(first, rest...) {
		id, _ := rec.Key().ID.(string)
		ids = append(ids, id)
		require.IsType(t, &spaceScan{}, rec.Data())
		scanned[id] = rec.Data().(*spaceScan)
	}
	assert.Equal(t, []string{"devs", "empty", "home", "venue"}, ids, "in document-ID order")
	// The scan decodes the three fields it needs, and only those.
	assert.Equal(t, &spaceScan{Modules: []any{"gametable"}, UserIDs: []any{"u1", "u2"}}, scanned["venue"])
	assert.Equal(t, &spaceScan{ParentSpaceID: "venue", UserIDs: []any{"u1"}}, scanned["devs"])
	assert.Equal(t, &spaceScan{Modules: []any{"gametable"}}, scanned["empty"])
}

func TestBackfillMemberSpaceBriefs_StopsWhenThePageCursorDoesNotAdvance(t *testing.T) {
	// An adapter that ignores StartAfter returns the same full page again.
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) {
		return fullPage("s"), nil
	})
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorContains(t, err, "did not advance")
}

func TestBackfillMemberSpaceBriefs_StopsWhenPageEndsCycle(t *testing.T) {
	// Page ends a, b, a: the cursor moved each time but would loop forever.
	pages := map[string]string{"": "a", "a299": "b", "b299": "a"}
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		return fullPage(pages[after]), nil
	})
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorContains(t, err, `did not advance (last "a299")`)
}

func TestBackfillMemberSpaceBriefs_FollowsFirestoreOrderNotStringOrder(t *testing.T) {
	// Firestore sorts Datastore-style __id<n>__ IDs numerically, so a page
	// end is not always greater than the cursor in Go string order.
	var asked []string
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		asked = append(asked, after)
		// Firestore's own order: __id9__, __id10__, then string IDs. In Go
		// string order each page end is LESS than the cursor before it, so a
		// "page end must grow" guard would stop this scan.
		ends := map[string]string{"": "__id9__", "__id9__": "__id10__", "__id10__": "A"}
		end, ok := ends[after]
		if !ok {
			return nil, nil
		}
		page := fullPage("p" + end)
		page[len(page)-1] = spaceRecord(end, &spaceScan{})
		return page, nil
	})
	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"", "__id9__", "__id10__", "A"}, asked)
	assert.Equal(t, 3*backfillPageSize, result.Scanned)
}

func TestBackfillMemberSpaceBriefs_StartAfterIsTheFirstCursorAndCountsAsSeen(t *testing.T) {
	var asked []string
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		asked = append(asked, after)
		if after == "resume_here" {
			// A page that ends where it started would loop: refused.
			page := fullPage("s")
			page[len(page)-1] = spaceRecord("resume_here", &spaceScan{})
			return page, nil
		}
		return nil, nil
	})
	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{StartAfter: "resume_here"})
	require.ErrorContains(t, err, "did not advance")
	assert.Equal(t, []string{"resume_here"}, asked, "the first page starts after StartAfter")
	assert.Equal(t, "resume_here", result.LastSpaceID)
}

func TestBackfillMemberSpaceBriefs_FirstPageFailureKeepsTheStartAsResumePoint(t *testing.T) {
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) { return nil, errInjected })
	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{StartAfter: "s123"})
	require.ErrorIs(t, err, errInjected)
	assert.Equal(t, "s123", result.LastSpaceID)
}

func TestBackfillMemberSpaceBriefs_PageReadFailureReturnsTheResumePoint(t *testing.T) {
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		if after == "" {
			return fullPage("s"), nil
		}
		return nil, errInjected
	})
	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
	assert.Equal(t, backfillPageSize, result.Scanned, "the result so far is returned")
	assert.Equal(t, fmt.Sprintf("s%03d", backfillPageSize-1), result.LastSpaceID)
}

func TestBackfillMemberSpaceBriefs_SpaceWithOnlyMalformedMemberIDsWritesNothing(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	insertSpaceDbo(t, db, "odd", coretypes.SpaceTypeCompany, []string{"gametable"}, "", "a/b", "..")
	contract := newFirestoreContractDB(db)

	result, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Candidates)
	assert.Empty(t, result.FailedSpaces)
	assert.Zero(t, result.UpdatedBriefs)
	assert.Empty(t, contract.rwTxWrites, "no valid member: no transaction is opened")
	assert.Empty(t, contract.reads, "nothing is read beyond the scan")
}

func TestBackfillMemberSpaceBriefs_MembersGoneSinceTheScanWritesNothing(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	insertSpaceDbo(t, db, "odd", coretypes.SpaceTypeCompany, []string{"gametable"}, "", "a/b")
	// The scan still saw a valid member; the space re-read in the
	// transaction has none left.
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		if after != "" {
			return nil, nil
		}
		return []dalrecord.Record{spaceRecord("odd", withModules1())}, nil
	})
	contract := newFirestoreContractDB(db)

	result, err := BackfillMemberSpaceBriefs(context.Background(), contract, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Empty(t, result.FailedSpaces)
	assert.Zero(t, result.UpdatedBriefs)
	assert.Equal(t, []int{0}, contract.rwTxWrites, "one transaction, no member written")
}

// cancelOnTxDB cancels the run's context inside its first read-write
// transaction and fails it, as an expired deadline would.
type cancelOnTxDB struct {
	dal.DB
	cancel context.CancelFunc
}

func (db cancelOnTxDB) RunReadwriteTransaction(ctx context.Context, _ dal.RWTxWorker, _ ...dal.TransactionOption) error {
	db.cancel()
	return ctx.Err()
}

func TestBackfillMemberSpaceBriefs_CancelledMidSpaceStopsWithAnExactResumePoint(t *testing.T) {
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		return []dalrecord.Record{
			spaceRecord("a", &spaceScan{}),
			spaceRecord("b", withModules1()),
			spaceRecord("c", withModules1()),
		}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result, err := BackfillMemberSpaceBriefs(ctx, cancelOnTxDB{DB: sneatcoretesting.NewMemoryDB(), cancel: cancel}, BackfillOptions{Apply: true})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "a", result.LastSpaceID, "resuming after a re-syncs b")
	assert.Empty(t, result.FailedSpaces, "a cancelled run is not a failed space")
	assert.Equal(t, 2, result.Scanned, "c is never reached")
}

func TestBackfillMemberSpaceBriefs_AlreadyCancelledReadsNoSpace(t *testing.T) {
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		return []dalrecord.Record{spaceRecord("a", withModules1())}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := BackfillMemberSpaceBriefs(ctx, sneatcoretesting.NewMemoryDB(), BackfillOptions{Apply: true, StartAfter: "start"})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "start", result.LastSpaceID)
	assert.Zero(t, result.Scanned)
}

func TestBackfillMemberSpaceBriefs_StartAfterSkipsEarlierSpaces(t *testing.T) {
	db := backfillFixture(t)
	result, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{Apply: true, StartAfter: "devs"})
	require.NoError(t, err)
	assert.Equal(t, []string{"venue"}, result.UpdatedSpaceIDs)
	assert.Empty(t, loadBrief(t, db, "u1", "devs").ParentSpaceID, "devs is at or before StartAfter: untouched")
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, "u1", "venue").Modules)
	assert.Equal(t, "venue", result.LastSpaceID)
}

// cancelAfterTxDB cancels the run's context once its first read-write
// transaction has committed, as a deadline expiring just then would.
type cancelAfterTxDB struct {
	dal.DB
	cancel context.CancelFunc
	txs    int
}

func (db *cancelAfterTxDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	db.txs++
	err := db.DB.RunReadwriteTransaction(ctx, f, options...)
	db.cancel()
	return err
}

func TestBackfillMemberSpaceBriefs_CancelledAfterACommitStopsBeforeTheNextSpace(t *testing.T) {
	db := backfillFixture(t)
	stubSpacePages(t, func(after string) ([]dalrecord.Record, error) {
		return []dalrecord.Record{
			spaceRecord("venue", withModules1()),
			spaceRecord("x", &spaceScan{}), // opens no transaction
		}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	result, err := BackfillMemberSpaceBriefs(ctx, &cancelAfterTxDB{DB: db, cancel: cancel}, BackfillOptions{Apply: true})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, "venue", result.LastSpaceID, "venue committed; x was never handled")
	assert.Equal(t, 1, result.Scanned)
}

func TestBackfillMemberSpaceBriefs_CancelledBetweenChunksStopsTheSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	bigSpaceFixture(t, db)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cancelling := &cancelAfterTxDB{DB: db, cancel: cancel}
	result, err := BackfillMemberSpaceBriefs(ctx, cancelling, BackfillOptions{Apply: true})
	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, cancelling.txs, "no second chunk is started after the cancel")
	assert.Equal(t, maxInlineBriefSyncMembers, result.UpdatedBriefs, "the first chunk committed")
	assert.Empty(t, result.FailedSpaces, "an interruption is not a failed space")
	assert.Empty(t, result.LastSpaceID, "big is synced again on resume")

	resumed, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{Apply: true, StartAfter: result.LastSpaceID})
	require.NoError(t, err)
	assert.Equal(t, 1, resumed.UpdatedBriefs, "the resumed run syncs the member left over")
}

func TestBackfillMemberSpaceBriefs_FieldOfTheWrongTypeFailsOnlyItsSpace(t *testing.T) {
	db := backfillFixture(t)
	// Stored as raw documents, so the real scan decodes them.
	raw := map[string]map[string]any{
		"m": {"modules": map[string]any{"a": true}, "userIDs": []any{"u1"}},
		"p": {"parentSpaceID": 5, "userIDs": []any{"u1"}},
		"u": {"modules": []any{"gametable"}, "userIDs": []any{"u1", 7}},
		// Not a candidate: its odd userIDs are never looked at.
		"n": {"userIDs": "u1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for id, data := range raw {
			if err := tx.Set(ctx, dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, id), data)); err != nil {
				return err
			}
		}
		return nil
	}))

	result, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"m", "p", "u"}, keysOf(result.FailedSpaces))
	assert.ElementsMatch(t, []string{"venue", "devs"}, result.UpdatedSpaceIDs, "well-typed spaces still sync")
	assert.Equal(t, "venue", result.LastSpaceID, "the scan reached the last space")
	assert.Equal(t, 6, result.Candidates, "devs, empty, venue, m, p, u")
}

func keysOf(m map[string]string) (keys []string) {
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
