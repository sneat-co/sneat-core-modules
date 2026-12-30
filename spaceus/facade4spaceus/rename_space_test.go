package facade4spaceus

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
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
func newRenameFixture(t *testing.T, role string, change func(space *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo)) dal.DB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForRename(renameSpaceID, renameOldName, renameActorID, renameOtherID)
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
		user := dbo4userus.NewUserEntry(userID)
		require.NoError(t, db.Get(context.Background(), user.Record))
		if brief := user.Data.GetUserSpaceInfoByID(renameSpaceID); brief != nil {
			require.Equal(t, want, brief.Title, "brief of %s", userID)
		}
	}
}

func TestRenameSpace_OwnerAndAdminRenameItForEveryMember(t *testing.T) {
	for _, role := range []string{const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleAdmin} {
		for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypeGroup, coretypes.SpaceTypeCompany} {
			t.Run(role+"/"+string(spaceType), func(t *testing.T) {
				db := newRenameFixture(t, role, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
					space.Type = spaceType
				})
				require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)))
				requireSpaceTitle(t, db, renameNewName)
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
		{name: "owner_without_a_brief", role: owner, want: dal4spaceus.ErrNotSpaceManager,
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
			require.ErrorIs(t, RenameSpace(archiveCtx(db, userID), renameRequest(renameNewName)), tt.want)
			requireSpaceTitle(t, db, renameOldName)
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
	require.ErrorIs(t, RenameSpace(owner, renameRequest(longest+"ж")), ErrRenameTitleTooLong)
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
	before := dbo4spaceus.NewSpaceEntry(renameSpaceID)
	require.NoError(t, db.Get(context.Background(), before.Record))
	require.NoError(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameOldName)))
	after := dbo4spaceus.NewSpaceEntry(renameSpaceID)
	require.NoError(t, db.Get(context.Background(), after.Record))
	require.Equal(t, before.Data.Version, after.Data.Version)
}

// One transaction writes every member's brief, so a Space with more members
// than that allows is refused in plain words instead of failing on commit.
func TestRenameSpace_TooManyMembers(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, func(space *dbo4spaceus.SpaceDbo, _ *dbo4userus.UserDbo) {
		for i := len(space.UserIDs); i <= maxInlineBriefSyncMembers; i++ {
			space.UserIDs = append(space.UserIDs, fmt.Sprintf("user%d", i))
		}
	})
	require.ErrorIs(t, RenameSpace(archiveCtx(db, renameActorID), renameRequest(renameNewName)), ErrRenameTooManyMembers)
	requireSpaceTitle(t, db, renameOldName)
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

// failOtherMembersReadTx fails the read of the ordinary member's user record.
type failOtherMembersReadTx struct{ dal.ReadwriteTransaction }

func (tx failOtherMembersReadTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		if r.Key().ID == renameOtherID {
			return errInjected
		}
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func TestRenameSpace_FailedReadsChangeNothing(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleOwner, nil)
	for name, faulty := range map[string]dal.DB{
		"actor": failUsersReadDB{DB: db},
		"other members": lifecycleFaultDB{DB: db, wrap: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return failOtherMembersReadTx{ReadwriteTransaction: tx}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorIs(t, RenameSpace(archiveCtx(faulty, renameActorID), renameRequest(renameNewName)), errInjected)
			requireSpaceTitle(t, db, renameOldName)
		})
	}
}

// Whoever may not rename the Space must not cost a read per member.
func TestRenameSpace_RefusesBeforeReadingTheOtherMembers(t *testing.T) {
	db := newRenameFixture(t, const4contactus.SpaceMemberRoleContributor, nil)
	var reads []string
	recording := titleReadRecordingDB{DB: db, reads: &reads}
	require.ErrorIs(t, RenameSpace(archiveCtx(recording, renameActorID), renameRequest(renameNewName)), dal4spaceus.ErrNotSpaceManager)
	require.Equal(t, []string{
		dbo4spaceus.NewSpaceKey(renameSpaceID).String(),
		dbo4userus.NewUserKey(renameActorID).String(),
	}, reads)
}
