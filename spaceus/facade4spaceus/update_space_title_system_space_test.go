package facade4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func newSystemSpaceForRename(t *testing.T, spaceID coretypes.SpaceID, managerID string) *tzWriteCountingDB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(spaceID, "Old name", managerID)
	space.Data.Type = coretypes.SpaceTypeSystem
	manager := newUserForRename(managerID, space, const4contactus.SpaceMemberRoleOwner)
	insertRenameFixtures(t, db, space.Record, manager.Record)
	return &tzWriteCountingDB{DB: db}
}

// Carbon review F2 round 2 on sneat-co/sneat-core-modules#413: UpdateSpaceTitle
// is not "safe" on GetRecords. A system Space admits any signed-in user there,
// so a non-member read every member's user record and got the loaded Space
// back with the refusal.
func TestUpdateSpaceTitle_SystemSpaceNonMemberIsRefusedWithoutWritesOrData(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_title")
	db := newSystemSpaceForRename(t, spaceID, "manager-1")
	request := dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	}

	outsider := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "title_outsider")
	space, err := UpdateSpaceTitle(outsider, request)
	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Equal(t, dbo4spaceus.SpaceEntry{}, space, "a refused call must not return the Space")
	require.Zero(t, db.writes)
	stored := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), stored.Record))
	require.Equal(t, "Old name", stored.Data.Title)

	member := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "manager-1")
	space, err = UpdateSpaceTitle(member, request)
	require.NoError(t, err)
	require.Equal(t, "New name", space.Data.Title)
	require.NotZero(t, db.writes)
}

// A member evicted between attempts is refused on attempt 2 and must not get
// back the Space attempt 1 loaded and retitled but never committed.
func TestUpdateSpaceTitle_RetryAfterEvictionReturnsZeroSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_title_retry")
	retrying := evictMemberBeforeRetry(t, newSystemSpaceForRename(t, spaceID, "manager-1").DB, spaceID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), retrying), "manager-1")

	space, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)

	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Equal(t, dbo4spaceus.SpaceEntry{}, space, "a refused call must not return attempt 1's Space")
}

type titleReadRecordingDB struct {
	dal.DB
	reads *[]string
}

func (d titleReadRecordingDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, titleReadRecordingTx{ReadwriteTransaction: tx, reads: d.reads})
	}, options...)
}

type titleReadRecordingTx struct {
	dal.ReadwriteTransaction
	reads *[]string
}

func (t titleReadRecordingTx) Get(ctx context.Context, r dalrecord.Record) error {
	*t.reads = append(*t.reads, r.Key().String())
	return t.ReadwriteTransaction.Get(ctx, r)
}

func (t titleReadRecordingTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		*t.reads = append(*t.reads, r.Key().String())
	}
	return t.ReadwriteTransaction.GetMulti(ctx, records)
}

// Carbon/DeepSeek review F3 round 2 on #413: the refusal must come before the
// read of every member's user record, not merely before any write.
func TestUpdateSpaceTitle_SystemSpaceNonMemberReadsOnlyTheSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_title_reads")
	db := newSystemSpaceForRename(t, spaceID, "manager-1")
	var reads []string
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), titleReadRecordingDB{DB: db, reads: &reads}), "title_outsider")

	_, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Equal(t, []string{dbo4spaceus.NewSpaceKey(spaceID).String()}, reads, "an outsider must read only the Space key")
}

// UpdateSpaceTitle runs on RunSpaceMemberWorker, which loads the Space once for
// the membership check; the worker must not read it again.
func TestUpdateSpaceTitle_MemberReadsTheSpaceOnce(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_title_once")
	db := newSystemSpaceForRename(t, spaceID, "manager-1")
	var reads []string
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), titleReadRecordingDB{DB: db, reads: &reads}), "manager-1")

	_, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})

	require.NoError(t, err)
	require.Equal(t, []string{
		dbo4spaceus.NewSpaceKey(spaceID).String(),
		dbo4userus.NewUserKey("manager-1").String(),
	}, reads, "the Space is read once, then the one member's user record")
}
