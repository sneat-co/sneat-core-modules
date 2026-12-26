package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const (
	archiveSpaceID = coretypes.SpaceID("archive_space")
	archiveOwnerID = "owner1"
	archiveOtherID = "member1"
)

// newArchiveFixture stores a Space with an owner and an ordinary member, on a
// database that enforces Firestore's transaction rules.
func newArchiveFixture(t *testing.T, spaceType coretypes.SpaceType, change func(*dbo4spaceus.SpaceDbo)) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newArchiveSpace(t, archiveSpaceID, spaceType)
	if change != nil {
		change(space.Data)
	}
	insertRenameFixtures(t, db, space.Record,
		newUserForRename(archiveOwnerID, space, const4contactus.SpaceMemberRoleOwner).Record,
		newUserForRename(archiveOtherID, space, const4contactus.SpaceMemberRoleMember).Record)
	return newFirestoreContractDB(db)
}

func newArchiveSpace(t *testing.T, id coretypes.SpaceID, spaceType coretypes.SpaceType) dbo4spaceus.SpaceEntry {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntryWithDbo(id, newValidSpaceDbo([]string{archiveOwnerID, archiveOtherID}))
	space.Data.Type = spaceType
	space.Data.Title = "Space " + string(id)
	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	space.Data.LifecycleEpoch = epoch
	return space
}

func archiveCtx(db dal.DB, userID string) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
}

func requireSpaceStatus(t *testing.T, db dal.DB, want dbmodels.Status) dbo4spaceus.SpaceEntry {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(archiveSpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.Equal(t, want, space.Data.Status)
	for _, userID := range []string{archiveOwnerID, archiveOtherID} {
		user := dbo4userus.NewUserEntry(userID)
		require.NoError(t, db.Get(context.Background(), user.Record))
		require.Equal(t, want, user.Data.GetUserSpaceInfoByID(archiveSpaceID).Status, "brief of %s", userID)
	}
	return space
}

var archiveRequest = dto4spaceus.SpaceRequest{SpaceID: archiveSpaceID}

func TestArchiveSpace_ArchivesAndRestoresForEveryMember(t *testing.T) {
	for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypeGroup, coretypes.SpaceTypeCompany} {
		t.Run(string(spaceType), func(t *testing.T) {
			db := newArchiveFixture(t, spaceType, nil)
			owner := archiveCtx(db, archiveOwnerID)

			require.NoError(t, ArchiveSpace(owner, archiveRequest))
			archived := requireSpaceStatus(t, db, dbmodels.StatusArchived)
			require.Equal(t, []string{archiveOwnerID, archiveOtherID}, archived.Data.UserIDs, "members stay members")
			mySpaces, err := GetMySpaces(owner)
			require.NoError(t, err)
			require.Empty(t, mySpaces.Spaces)

			require.NoError(t, ArchiveSpace(owner, archiveRequest))
			require.Equal(t, archived.Data.Version, requireSpaceStatus(t, db, dbmodels.StatusArchived).Data.Version,
				"archiving again changes nothing")

			require.NoError(t, RestoreSpace(owner, archiveRequest))
			requireSpaceStatus(t, db, dbmodels.StatusActive)
			mySpaces, err = GetMySpaces(owner)
			require.NoError(t, err)
			require.Len(t, mySpaces.Spaces, 1)
		})
	}
}

func TestArchiveSpace_BackfillFinishesALargeSpace(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	space := newArchiveSpace(t, archiveSpaceID, coretypes.SpaceTypeGroup)
	records := []dalrecord.Record{space.Record}
	for i := range maxInlineBriefSyncMembers {
		userID := fmt.Sprintf("extra%03d", i)
		space.Data.UserIDs = append(space.Data.UserIDs, userID)
		records = append(records, newUserForRename(userID, space, const4contactus.SpaceMemberRoleMember).Record)
	}
	insertRenameFixtures(t, db, append(records,
		newUserForRename(archiveOwnerID, space, const4contactus.SpaceMemberRoleOwner).Record,
		newUserForRename(archiveOtherID, space, const4contactus.SpaceMemberRoleMember).Record)...)

	require.NoError(t, ArchiveSpace(archiveCtx(newFirestoreContractDB(db), archiveOwnerID), archiveRequest))
	result, err := BackfillMemberSpaceBriefs(context.Background(), newFirestoreContractDB(db), BackfillOptions{Apply: true})
	require.NoError(t, err)
	require.Equal(t, len(space.Data.UserIDs), result.UpdatedBriefs)
	requireSpaceStatus(t, db, dbmodels.StatusArchived)
}

func TestCreateSpace_FamilyAfterArchivingTheOldOne(t *testing.T) {
	registeredBefore := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(registeredBefore) })
	db := newArchiveFixture(t, coretypes.SpaceTypeFamily, nil)
	owner := archiveCtx(db, archiveOwnerID)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily}

	reused, err := CreateSpace(owner, request)
	require.NoError(t, err)
	require.Equal(t, archiveSpaceID, reused.Space.ID)

	require.NoError(t, ArchiveSpace(owner, archiveRequest))
	created, err := CreateSpace(owner, request)
	require.NoError(t, err)
	require.NotEqual(t, archiveSpaceID, created.Space.ID)
	again, err := CreateSpace(owner, request)
	require.NoError(t, err)
	require.Equal(t, created.Space.ID, again.Space.ID)
	requireSpaceStatus(t, db, dbmodels.StatusArchived)
}

func TestArchiveSpace_EnrolsSpaceWithoutLifecycleEpoch(t *testing.T) {
	db := newArchiveFixture(t, coretypes.SpaceTypeFamily, func(space *dbo4spaceus.SpaceDbo) { space.LifecycleEpoch = "" })
	require.NoError(t, ArchiveSpace(archiveCtx(db, archiveOwnerID), archiveRequest))
	space := requireSpaceStatus(t, db, dbmodels.StatusArchived)
	require.NoError(t, dbo4spaceus.ValidateSpaceLifecycleEpoch(space.Data.LifecycleEpoch))
}

func TestArchiveSpace_Refusals(t *testing.T) {
	require.Error(t, ArchiveSpace(facade.NewContextWithUserID(context.Background(), archiveOwnerID), dto4spaceus.SpaceRequest{}),
		"a space ID is required")
	for _, tt := range []struct {
		name      string
		spaceType coretypes.SpaceType
		userID    string
		want      error
	}{
		{name: "personal", spaceType: coretypes.SpaceTypePersonal, userID: archiveOwnerID, want: ErrArchivePersonalSpace},
		{name: "personal_legacy_type", spaceType: "private", userID: archiveOwnerID, want: ErrArchivePersonalSpace},
		{name: "ordinary_member", spaceType: coretypes.SpaceTypeFamily, userID: archiveOtherID, want: dal4spaceus.ErrNotSpaceManager},
		{name: "outsider", spaceType: coretypes.SpaceTypeFamily, userID: "stranger", want: dal4spaceus.ErrNotSpaceManager},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := newArchiveFixture(t, tt.spaceType, nil)
			require.ErrorIs(t, ArchiveSpace(archiveCtx(db, tt.userID), archiveRequest), tt.want)
			requireSpaceStatus(t, db, dbmodels.StatusActive)
		})
	}
}

func TestArchiveSpace_KeepsActiveChildrenUnderActiveParents(t *testing.T) {
	db := newArchiveFixture(t, coretypes.SpaceTypeClub, nil)
	owner := archiveCtx(db, archiveOwnerID)
	child := newArchiveSpace(t, "child_space", coretypes.SpaceTypeTeam)
	child.Data.ParentSpaceID = string(archiveSpaceID)
	insertRenameFixtures(t, db, child.Record)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		user := dbo4userus.NewUserEntry(archiveOwnerID)
		if err := tx.Get(ctx, user.Record); err != nil {
			return err
		}
		return tx.Update(ctx, user.Key, user.Data.SetSpaceBrief(child.ID, &dbo4userus.UserSpaceBrief{
			SpaceBrief: child.Data.SpaceBrief, UserContactID: "c1", Roles: []string{const4contactus.SpaceMemberRoleOwner},
		}))
	}))
	childRequest := dto4spaceus.SpaceRequest{SpaceID: child.ID}

	require.ErrorIs(t, ArchiveSpace(owner, archiveRequest), ErrArchiveHasActiveChild)
	requireSpaceStatus(t, db, dbmodels.StatusActive)

	require.NoError(t, ArchiveSpace(owner, childRequest))
	require.NoError(t, RestoreSpace(owner, childRequest), "the parent is active")
	require.NoError(t, ArchiveSpace(owner, childRequest))
	require.NoError(t, ArchiveSpace(owner, archiveRequest))
	require.ErrorIs(t, RestoreSpace(owner, childRequest), ErrRestoreParentNotActive)
	_, err := CreateChildSpace(owner, dto4spaceus.CreateChildSpaceRequest{SpaceID: archiveSpaceID, Title: "Another", RequestID: "r1"})
	require.ErrorContains(t, err, "not active")
}

func TestArchiveSpace_ParentManagersMayArchiveAChildTheyDoNotBelongTo(t *testing.T) {
	db := newArchiveFixture(t, coretypes.SpaceTypeClub, nil)
	const childOwnerID = "child_owner"
	child := newArchiveSpace(t, "child_space", coretypes.SpaceTypeTeam)
	child.Data.UserIDs = []string{childOwnerID}
	child.Data.ParentSpaceID = string(archiveSpaceID)
	insertRenameFixtures(t, db, child.Record, newUserForRename(childOwnerID, child, const4contactus.SpaceMemberRoleOwner).Record)
	childRequest := dto4spaceus.SpaceRequest{SpaceID: child.ID}
	requireChildBrief := func(want dbmodels.Status) {
		t.Helper()
		user := dbo4userus.NewUserEntry(childOwnerID)
		require.NoError(t, db.Get(context.Background(), user.Record))
		require.Equal(t, want, user.Data.GetUserSpaceInfoByID(child.ID).Status)
	}

	require.ErrorIs(t, ArchiveSpace(archiveCtx(db, archiveOtherID), childRequest), dal4spaceus.ErrNotSpaceManager,
		"an ordinary member of the parent")
	require.ErrorIs(t, ArchiveSpace(archiveCtx(db, childOwnerID), archiveRequest), dal4spaceus.ErrNotSpaceManager,
		"a child's owner has no say over the parent")
	requireChildBrief(dbmodels.StatusActive)

	owner := archiveCtx(db, archiveOwnerID)
	require.NoError(t, ArchiveSpace(owner, childRequest))
	requireChildBrief(dbmodels.StatusArchived)
	require.NoError(t, RestoreSpace(owner, childRequest))
	requireChildBrief(dbmodels.StatusActive)
	require.NoError(t, ArchiveSpace(owner, childRequest))
	require.NoError(t, ArchiveSpace(owner, archiveRequest))
	require.ErrorIs(t, ArchiveSpace(owner, dto4spaceus.SpaceRequest{SpaceID: "missing"}), dal4spaceus.ErrNotSpaceManager)
}

func TestArchiveSpace_MalformedParentIDIsAnError(t *testing.T) {
	db := newArchiveFixture(t, coretypes.SpaceTypeTeam, func(space *dbo4spaceus.SpaceDbo) {
		space.ParentSpaceID = "a/b"
		space.Status = dbmodels.StatusArchived
	})
	require.ErrorIs(t, RestoreSpace(archiveCtx(db, archiveOtherID), archiveRequest), dal4spaceus.ErrNotSpaceManager)
	require.ErrorContains(t, RestoreSpace(archiveCtx(db, archiveOwnerID), archiveRequest), "malformed parent")
	requireSpaceStatus(t, db, dbmodels.StatusArchived)
}

// A creator who no longer manages their team must not hand it to a Space they
// own by replaying the create call.
func TestCreateChildSpace_ReplayByACreatorWhoLostOwnershipDoesNotLink(t *testing.T) {
	registeredBefore := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(registeredBefore) })
	db := newArchiveFixture(t, coretypes.SpaceTypeClub, nil)
	creator := archiveCtx(db, archiveOwnerID)
	team, err := CreateSpace(creator, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeTeam, Title: "Team", RequestID: "r1"})
	require.NoError(t, err)
	setRoles := func(role string) {
		t.Helper()
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4userus.NewUserKey(archiveOwnerID), []update.Update{
				update.ByFieldPath([]string{"spaces", string(team.Space.ID), "roles"}, []string{role}),
			})
		}))
	}
	link := func() error {
		_, err := CreateChildSpace(creator, dto4spaceus.CreateChildSpaceRequest{SpaceID: archiveSpaceID, Title: "Team", RequestID: "r1"})
		return err
	}
	parentID := func() string {
		t.Helper()
		space := dbo4spaceus.NewSpaceEntry(team.Space.ID)
		require.NoError(t, db.Get(context.Background(), space.Record))
		return space.Data.ParentSpaceID
	}

	setRoles(const4contactus.SpaceMemberRoleMember)
	require.ErrorIs(t, link(), dal4spaceus.ErrNotSpaceManager)
	require.Empty(t, parentID())

	setRoles(const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, team.Space.Key, []update.Update{update.ByFieldName("userIDs", []string{archiveOwnerID, archiveOtherID})})
	}))
	creator = archiveCtx(lifecycleFaultDB{DB: db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
		return archiveFaultTx{ReadwriteTransaction: tx, failGetMulti: 3, getMulti: new(int), updates: new(int)}
	}}, archiveOwnerID)
	require.ErrorIs(t, link(), errArchiveFault, "the other members can not be read")
	require.Empty(t, parentID())

	creator = archiveCtx(db, archiveOwnerID)
	require.NoError(t, link(), "an interrupted create is finished by a retry")
	require.Equal(t, string(archiveSpaceID), parentID())
}

// archiveFaultTx fails the nth call of one operation.
type archiveFaultTx struct {
	dal.ReadwriteTransaction
	failGetOf    coretypes.SpaceID
	failQuery    bool
	failGetMulti int
	failUpdate   int
	getMulti     *int
	updates      *int
}

var errArchiveFault = errors.New("simulated failure")

func (f archiveFaultTx) Get(ctx context.Context, r dalrecord.Record) error {
	if f.failGetOf != "" && r.Key().ID == string(f.failGetOf) {
		return errArchiveFault
	}
	return f.ReadwriteTransaction.Get(ctx, r)
}

func (f archiveFaultTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if *f.getMulti++; *f.getMulti == f.failGetMulti {
		return errArchiveFault
	}
	return f.ReadwriteTransaction.GetMulti(ctx, records)
}

func (f archiveFaultTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if f.failQuery {
		return nil, errArchiveFault
	}
	return f.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

func (f archiveFaultTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, p ...dal.Precondition) error {
	if *f.updates++; *f.updates == f.failUpdate {
		return errArchiveFault
	}
	return f.ReadwriteTransaction.Update(ctx, key, updates, p...)
}

func TestArchiveSpace_FailuresChangeNothing(t *testing.T) {
	for _, tt := range []struct {
		name     string
		fault    archiveFaultTx
		archived bool
	}{
		{name: "children_query", fault: archiveFaultTx{failQuery: true}},
		{name: "other_members", fault: archiveFaultTx{failGetMulti: 2}},
		{name: "space_update", fault: archiveFaultTx{failUpdate: 1}},
		{name: "brief_update", fault: archiveFaultTx{failUpdate: 2}},
		{name: "parent_read", fault: archiveFaultTx{failGetOf: "parent"}, archived: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status := dbmodels.StatusActive
			run := ArchiveSpace
			if tt.archived {
				status, run = dbmodels.StatusArchived, RestoreSpace
			}
			db := newArchiveFixture(t, coretypes.SpaceTypeTeam, func(space *dbo4spaceus.SpaceDbo) {
				space.Status = status
				space.ParentSpaceID = "parent"
			})
			faulty := lifecycleFaultDB{DB: db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				tt.fault.ReadwriteTransaction, tt.fault.getMulti, tt.fault.updates = tx, new(int), new(int)
				return tt.fault
			}}
			require.ErrorIs(t, run(archiveCtx(faulty, archiveOwnerID), archiveRequest), errArchiveFault)
			requireSpaceStatus(t, db, status)
		})
	}
}
