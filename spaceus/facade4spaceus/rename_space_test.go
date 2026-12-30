package facade4spaceus

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const (
	renameSpaceID = coretypes.SpaceID("rename_space")
	renameActorID = "actor1"
	renameOtherID = "member1"
	renameOldName = "Old name"
	renameNewName = "New name"
)

// newRenameFixture stores a Space with an actor of the given role and an
// ordinary member, on a database that enforces Firestore's transaction rules.
func newRenameFixture(t *testing.T, role string, change func(space *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo)) *firestoreContractDB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(renameSpaceID, renameOldName, renameActorID, renameOtherID)
	space.Data.UpdatedBy = renameOtherID
	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	space.Data.LifecycleEpoch = epoch
	actor := newUserForRename(renameActorID, space, role)
	if change != nil {
		change(space.Data, actor.Data)
	}
	insertRenameFixtures(t, db, space.Record, actor.Record,
		newUserForRename(renameOtherID, space, const4contactus.SpaceMemberRoleMember).Record)
	return newFirestoreContractDB(db)
}

func renameRequest(title string) dto4spaceus.UpdateSpaceTitleRequest {
	return dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: renameSpaceID},
		Title:        title,
	}
}

func requireSpaceTitle(t *testing.T, db dal.DB, want string) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(renameSpaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.Equal(t, want, space.Data.Title)
	for _, userID := range []string{renameActorID, renameOtherID} {
		require.Equal(t, want, briefTitle(t, db, userID), "brief of %s", userID)
	}
}

func briefTitle(t *testing.T, db dal.DB, userID string) string {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.Get(context.Background(), user.Record))
	brief := user.Data.GetUserSpaceInfoByID(renameSpaceID)
	require.NotNil(t, brief, "brief of %s", userID)
	return brief.Title
}

func TestRenameSpace_OwnerAndAdminRenameItForEveryMember(t *testing.T) {
	for _, role := range []string{const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleAdmin} {
		for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypeGroup, coretypes.SpaceTypeCompany} {
			t.Run(role+"/"+string(spaceType), func(t *testing.T) {
				db := newRenameFixture(t, role, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
					space.Type = spaceType
				})
				before := dbo4spaceus.NewSpaceEntry(renameSpaceID)
				require.NoError(t, db.Get(context.Background(), before.Record))
				require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)))
				requireSpaceTitle(t, db, renameNewName)
				require.Equal(t, []int{3}, db.rwTxWrites, "the Space and two briefs")
				after := dbo4spaceus.NewSpaceEntry(renameSpaceID)
				require.NoError(t, db.Get(context.Background(), after.Record))
				require.NotEqual(t, renameActorID, before.Data.UpdatedBy)
				require.Equal(t, renameActorID, after.Data.UpdatedBy)
				require.True(t, after.Data.UpdatedAt.After(before.Data.UpdatedAt), "updatedAt must be stored")
				require.Equal(t, before.Data.Version+1, after.Data.Version)
				require.NotEmpty(t, before.Data.LifecycleEpoch)
				require.Equal(t, before.Data.LifecycleEpoch, after.Data.LifecycleEpoch)
			})
		}
	}
}

func TestRenameSpace_RefusalsChangeNothing(t *testing.T) {
	const owner = const4contactus.SpaceMemberRoleOwner
	for _, tt := range []struct {
		name   string
		role   string
		userID string
		change func(space *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo)
		want   error
	}{
		{name: "ordinary_member", role: owner, userID: renameOtherID, want: dal4spaceus.ErrNotSpaceManager},
		{name: "contributor", role: const4contactus.SpaceMemberRoleContributor, want: dal4spaceus.ErrNotSpaceManager},
		{name: "outsider", role: owner, userID: "outsider", want: dal4spaceus.ErrNotSpaceManager},
		{name: "space_not_in_the_users_record", role: owner, want: dal4spaceus.ErrNotSpaceManager,
			change: func(_ *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo) {
				actor.Spaces, actor.SpaceIDs = nil, nil
			}},
		{name: "archived_user", role: owner, want: dal4spaceus.ErrNotSpaceManager,
			change: func(_ *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo) {
				actor.Status = dbmodels.StatusArchived
			}},
		{name: "personal", role: owner, want: ErrRenamePersonalSpace,
			change: func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
				space.Type = coretypes.SpaceTypePersonal
			}},
		{name: "legacy_private", role: owner, want: ErrRenamePersonalSpace,
			change: func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) { space.Type = "private" }},
		{name: "archived", role: owner, want: ErrRenameNotActiveSpace,
			change: func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
				space.Status = dbmodels.StatusArchived
			}},
		{name: "archived_seen_by_a_member", role: owner, userID: renameOtherID, want: dal4spaceus.ErrNotSpaceManager,
			change: func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
				space.Status = dbmodels.StatusArchived
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := newRenameFixture(t, tt.role, tt.change)
			userID := tt.userID
			if userID == "" {
				userID = renameActorID
			}
			err := RenameSpace(archiveCtx(db, userID), renameRequest(renameNewName))
			require.Same(t, tt.want, err, "the refusal must come back unwrapped: its text is shown to people")
			require.Empty(t, db.rwTxWrites, "a refused call must not write")
			space := dbo4spaceus.NewSpaceEntry(renameSpaceID)
			require.NoError(t, db.Get(context.Background(), space.Record))
			require.Equal(t, renameOldName, space.Data.Title)
		})
	}
}

func TestRenameSpace_MissingSpaceIsRefusedLikeAnyOther(t *testing.T) {
	db := newFirestoreContractDB(sneatcoretesting.NewMemoryDB())
	err := RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName))
	require.Same(t, dal4spaceus.ErrNotSpaceManager, err)
}

func TestRenameSpace_TitleLength(t *testing.T) {
	longest := strings.Repeat("ж", MaxSpaceTitleLength) // counted in characters, not bytes
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
	owner := archiveCtx(db, renameActorID)
	require.Same(t, ErrRenameTitleTooLong, RenameSpace(owner, renameRequest(longest+"ж")))
	requireSpaceTitle(t, db, renameOldName)
	require.NoError(t, RenameSpace(owner, renameRequest(longest)))
	requireSpaceTitle(t, db, longest)
}

func TestRenameSpace_InvalidRequest(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
	require.Error(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(" ")))
	requireSpaceTitle(t, db, renameOldName)
}

func TestRenameSpace_SameTitleWritesNothing(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
	require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameOldName)))
	require.Equal(t, []int{0}, db.rwTxWrites)
}

// A copy of the title that was left behind is put right by saving it again.
func TestRenameSpace_SameTitleRepairsAStaleBrief(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, func(_ *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo) {
		actor.Spaces[string(renameSpaceID)].Title = "Older name"
	})
	require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameOldName)))
	require.Equal(t, []int{1}, db.rwTxWrites, "the stale brief only")
	requireSpaceTitle(t, db, renameOldName)
}

// One transaction writes every member's brief, so a Space with more members
// than that allows is refused in plain words instead of failing on commit.
func TestRenameSpace_MemberLimitCountsEachMemberOnce(t *testing.T) {
	withMembers := func(count int) *firestoreContractDB {
		return newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
			for i := len(space.UserIDs); i < count; i++ {
				space.UserIDs = append(space.UserIDs, fmt.Sprintf("user%d", i))
			}
			space.UserIDs = append(space.UserIDs, renameOtherID, renameActorID)
		})
	}
	db := withMembers(maxInlineBriefSyncMembers + 1)
	require.Same(t, ErrRenameTooManyMembers, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)))
	requireSpaceTitle(t, db, renameOldName)

	db = withMembers(maxInlineBriefSyncMembers)
	require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)))
	requireSpaceTitle(t, db, renameNewName)
}

// A listed member without a user record, or without a brief of the Space, has
// no copy of the title to change.
func TestRenameSpace_SkipsMembersWithoutABrief(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
		space.UserIDs = append(space.UserIDs, "no_record", "no_brief")
	})
	otherSpace := newSpaceForRename("other_space", "Other", "no_brief")
	insertRenameFixtures(t, db, newUserForRename("no_brief", otherSpace, const4contactus.SpaceMemberRoleOwner).Record)
	db.rwTxWrites = nil
	require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)))
	require.Equal(t, []int{3}, db.rwTxWrites, "the Space and two briefs")
	requireSpaceTitle(t, db, renameNewName)
}

// spaceMemberIDs skips a malformed ID, so a manager with one could rename the
// Space but not their own copy of its title.
func TestRenameSpace_RefusesAManagerWithAMalformedID(t *testing.T) {
	const paddedID = " padded"
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(renameSpaceID, renameOldName, paddedID)
	insertRenameFixtures(t, db, space.Record, newUserForRename(paddedID, space, const4contactus.SpaceMemberRoleOwner).Record)
	contract := newFirestoreContractDB(db)
	require.Same(t, dal4spaceus.ErrNotSpaceManager, RenameSpace(archiveCtx(contract, paddedID), renameRequest(renameNewName)))
	require.Empty(t, contract.reads, "refused before any read")
	require.Empty(t, contract.rwTxWrites)
}

func TestRenameSpace_RetryAfterAnotherRename(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
	other := dbo4spaceus.NewSpaceEntry(renameSpaceID)
	retrying := &evictBeforeRetryDB{DB: db, evict: func() {
		require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest("Another name")))
		require.NoError(t, db.Get(context.Background(), other.Record))
	}}
	require.NoError(t, RenameSpace(archiveCtx(retrying, renameActorID), renameRequest(renameNewName)))
	requireSpaceTitle(t, db, renameNewName)
	last := dbo4spaceus.NewSpaceEntry(renameSpaceID)
	require.NoError(t, db.Get(context.Background(), last.Record))
	require.Equal(t, other.Data.Version+1, last.Data.Version)
	require.False(t, last.Data.UpdatedAt.Before(other.Data.UpdatedAt), "updatedAt must not go back")
}

// Creating a Space compares the title of a repeated call with the current one,
// so the call that created a titled Space no longer finds it after a rename.
func TestCreateSpace_RepeatedAfterARenameIsRefused(t *testing.T) {
	ctx := setupRegisterSpace(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: renameOldName, RequestID: "create-1"}
	created, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.NoError(t, RenameSpace(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: created.Space.ID},
		Title:        renameNewName,
	}))
	_, err = CreateSpace(ctx, request)
	require.ErrorIs(t, err, ErrCreateSpaceRequestIDReused)
	request.Title = renameNewName
	repeated, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.Equal(t, created.Space.ID, repeated.Space.ID)
}

// Without a title, a family Space is found by its type, not by the requestID.
func TestCreateSpace_UntitledFamilyIsFoundAfterARename(t *testing.T) {
	ctx := setupRegisterSpace(t)
	request := dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily, RequestID: "create-1"}
	created, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.NoError(t, RenameSpace(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: created.Space.ID},
		Title:        renameNewName,
	}))
	repeated, err := CreateSpace(ctx, request)
	require.NoError(t, err)
	require.Equal(t, created.Space.ID, repeated.Space.ID)
	require.Equal(t, renameNewName, repeated.Space.Data.Title)
}

// Sportius renames a club through UpdateSpaceTitle and lets a contributor do
// it. The stricter rules of RenameSpace must not reach it.
func TestUpdateSpaceTitle_StillAcceptsAContributorAndAnArchivedSpace(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleContributor, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
		space.Status = dbmodels.StatusArchived
	})
	_, err := UpdateSpaceTitle(archiveCtx(db, renameActorID), renameRequest(renameNewName))
	require.NoError(t, err)
	requireSpaceTitle(t, db, renameNewName)
}

func TestRenameSpace_FailuresChangeNothing(t *testing.T) {
	for name, fault := range map[string]archiveFaultTx{
		"space_and_actor": {failGetMulti: 1},
		"other_members":   {failGetMulti: 2},
		"space_update":    {failUpdate: 1},
		"brief_update":    {failUpdate: 2},
	} {
		t.Run(name, func(t *testing.T) {
			db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
			faulty := lifecycleFaultDB{DB: db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				fault.ReadwriteTransaction, fault.getMulti, fault.updates = tx, new(int), new(int)
				return fault
			}}
			require.ErrorIs(t, RenameSpace(archiveCtx(faulty, renameActorID), renameRequest(renameNewName)), errArchiveFault)
			requireSpaceTitle(t, db, renameOldName)
		})
	}
}

// Whoever may not rename the Space must not cost a read per member.
func TestRenameSpace_RefusesBeforeReadingTheOtherMembers(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleContributor, nil)
	var reads []string
	recording := titleReadRecordingDB{DB: db, reads: &reads}
	require.Same(t, dal4spaceus.ErrNotSpaceManager, RenameSpace(archiveCtx(recording, renameActorID), renameRequest(renameNewName)))
	require.Equal(t, []string{
		dbo4spaceus.NewSpaceKey(renameSpaceID).String(),
		dbo4userus.NewUserKey(renameActorID).String(),
	}, reads)
}
