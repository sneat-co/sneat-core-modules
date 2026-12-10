package facade4spaceus

import (
	"context"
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

func TestBackfillMemberSpaceBriefs_DryRunWritesNothing(t *testing.T) {
	db := backfillFixture(t)

	result, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{DryRun: true})
	require.NoError(t, err)

	assert.Equal(t, 3, result.Scanned)
	assert.Equal(t, 2, result.Candidates, "the family space has no modules or parent")
	assert.ElementsMatch(t, []string{"venue", "devs"}, result.UpdatedSpaceIDs)
	assert.Equal(t, 2, result.UpdatedBriefs, "u1 twice; u2 is already in step")
	assert.Empty(t, loadBrief(t, db, "u1", "venue").Modules)
}

func TestBackfillMemberSpaceBriefs_SyncsAndIsIdempotent(t *testing.T) {
	db := backfillFixture(t)

	result, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.UpdatedBriefs)
	assert.Equal(t, []string{"gametable"}, loadBrief(t, db, "u1", "venue").Modules)
	assert.Equal(t, "venue", loadBrief(t, db, "u1", "devs").ParentSpaceID)

	again, err := BackfillMemberSpaceBriefs(context.Background(), db, BackfillOptions{})
	require.NoError(t, err)
	assert.Zero(t, again.UpdatedBriefs)
	assert.Empty(t, again.UpdatedSpaceIDs)
}

func stubSpaceRecords(t *testing.T, records []dalrecord.Record, err error) {
	t.Helper()
	previous := readAllSpaceRecords
	readAllSpaceRecords = func(context.Context, dal.DB) ([]dalrecord.Record, error) { return records, err }
	t.Cleanup(func() { readAllSpaceRecords = previous })
}

func TestBackfillMemberSpaceBriefs_ReportsListFailure(t *testing.T) {
	stubSpaceRecords(t, nil, errInjected)
	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
}

func TestBackfillMemberSpaceBriefs_SkipsUnusableRecords(t *testing.T) {
	withModules := &dbo4spaceus.SpaceDbo{}
	withModules.Modules = []string{"gametable"}
	stubSpaceRecords(t, []dalrecord.Record{
		dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, "x"), &dbo4userus.UserDbo{}).SetError(nil),
		dalrecord.NewRecordWithData(dalrecord.NewIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, nil), withModules).SetError(nil),
	}, nil)

	result, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, result.Scanned)
	assert.Zero(t, result.Candidates)
}

func TestBackfillMemberSpaceBriefs_ReportsSpaceGoneBeforeSync(t *testing.T) {
	withModules := &dbo4spaceus.SpaceDbo{}
	withModules.Modules = []string{"gametable"}
	stubSpaceRecords(t, []dalrecord.Record{
		dalrecord.NewRecordWithData(dalrecord.NewKeyWithID(dbo4spaceus.SpacesCollection, "gone"), withModules).SetError(nil),
	}, nil)

	_, err := BackfillMemberSpaceBriefs(context.Background(), sneatcoretesting.NewMemoryDB(), BackfillOptions{})
	require.ErrorContains(t, err, "space gone")
}

func TestBackfillMemberSpaceBriefs_ReportsMemberReadFailure(t *testing.T) {
	db := backfillFixture(t)
	_, err := BackfillMemberSpaceBriefs(context.Background(), failUsersReadDB{DB: db}, BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
}

func TestBackfillMemberSpaceBriefs_ReportsWriteFailure(t *testing.T) {
	db := backfillFixture(t)
	_, err := BackfillMemberSpaceBriefs(context.Background(), &faultyDeleteDB{DB: db, failUpdate: true}, BackfillOptions{})
	require.ErrorIs(t, err, errInjected)
}

func TestAllSpaceRecords_ReadsKeysAndData(t *testing.T) {
	db := backfillFixture(t)
	records, err := allSpaceRecords(context.Background(), db)
	require.NoError(t, err)
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		id, _ := rec.Key().ID.(string)
		ids = append(ids, id)
		require.IsType(t, &dbo4spaceus.SpaceDbo{}, rec.Data())
	}
	assert.ElementsMatch(t, []string{"venue", "devs", "home"}, ids)
}
