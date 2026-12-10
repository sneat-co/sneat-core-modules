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

func TestBackfillMemberSpaceBriefs_SyncsLargeSpacesInChunks(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	members := make([]string, 0, maxInlineBriefSyncMembers+1)
	for i := range maxInlineBriefSyncMembers + 1 {
		id := fmt.Sprintf("m%03d", i)
		members = append(members, id)
		insertBriefUser(t, db, id, map[string]*dbo4userus.UserSpaceBrief{"big": companyBrief(nil, "")})
	}
	insertSpaceDbo(t, db, "big", coretypes.SpaceTypeCompany, []string{"gametable"}, "", members...)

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

func withModules1() *dbo4spaceus.SpaceDbo {
	space := &dbo4spaceus.SpaceDbo{}
	space.Modules = []string{"gametable"}
	return space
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
		page := make([]dalrecord.Record, backfillPageSize)
		for i := range page {
			page[i] = spaceRecord(fmt.Sprintf("s%03d", i), &dbo4spaceus.SpaceDbo{})
		}
		return page, nil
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
			page[i] = spaceRecord("", &dbo4spaceus.SpaceDbo{})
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
		}, nil
	})

	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{Apply: true})
	require.NoError(t, err)
	assert.Equal(t, 3, result.Scanned)
	assert.Equal(t, 2, result.Candidates)
	assert.Equal(t, []string{"Not A Space ID!"}, result.InvalidSpaceIDs)
	assert.Equal(t, 1, result.Vanished, "a space deleted since the scan is skipped, not fatal")
}

func TestBackfillMemberSpaceBriefs_ReportsSpaceReadFailure(t *testing.T) {
	db := backfillFixture(t)
	_, err := BackfillMemberSpaceBriefs(context.Background(), failSpaceReadDB{DB: db}, BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
}

func TestBackfillMemberSpaceBriefs_ReportsMemberReadFailure(t *testing.T) {
	db := backfillFixture(t)
	_, err := BackfillMemberSpaceBriefs(context.Background(), failUsersReadDB{DB: db}, BackfillOptions{Apply: true})
	require.ErrorIs(t, err, errInjected)
}

func TestBackfillMemberSpaceBriefs_ReportsWriteFailure(t *testing.T) {
	db := backfillFixture(t)
	_, err := BackfillMemberSpaceBriefs(context.Background(), &faultyDeleteDB{DB: db, failUpdate: true}, BackfillOptions{Apply: true})
	require.ErrorIs(t, err, errInjected)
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
	for _, rec := range append(first, rest...) {
		id, _ := rec.Key().ID.(string)
		ids = append(ids, id)
		require.IsType(t, &dbo4spaceus.SpaceDbo{}, rec.Data())
	}
	assert.Equal(t, []string{"devs", "empty", "home", "venue"}, ids, "in document-ID order")
}

func TestBackfillMemberSpaceBriefs_StopsWhenThePageCursorDoesNotAdvance(t *testing.T) {
	// An adapter that ignores StartAfter returns the same full page again.
	stubSpacePages(t, func(string) ([]dalrecord.Record, error) {
		page := make([]dalrecord.Record, backfillPageSize)
		for i := range page {
			page[i] = spaceRecord(fmt.Sprintf("s%03d", i), &dbo4spaceus.SpaceDbo{})
		}
		return page, nil
	})
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorContains(t, err, "did not advance")
}
