package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const directoryModuleID = coretypes.ExtID("competios")

type directorySpace struct {
	entry dbo4spaceus.SpaceEntry
	role  string
}

func TestCurrentManagedSpaceDirectory_ListsFreshEligibleSpacesInStableOrder(t *testing.T) {
	const actorID = "directory-organiser"
	db := sneatcoretesting.NewMemoryDB()
	spaces := []directorySpace{
		newDirectorySpace(t, db, "club_z", coretypes.SpaceTypeClub, dbmodels.StatusActive, "Zeta club", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner),
		newDirectorySpace(t, db, "group_a", coretypes.SpaceTypeGroup, dbmodels.StatusActive, "Alpha group", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleAdmin),
		newDirectorySpace(t, db, "group_b", coretypes.SpaceTypeGroup, dbmodels.StatusActive, "Alpha group", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner),
		newDirectorySpace(t, db, "disabled", coretypes.SpaceTypeGroup, dbmodels.StatusActive, "Disabled", []string{actorID}, nil, const4contactus.SpaceMemberRoleOwner),
		newDirectorySpace(t, db, "archived", coretypes.SpaceTypeGroup, dbmodels.StatusArchived, "Archived", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner),
		newDirectorySpace(t, db, "system", coretypes.SpaceTypeSystem, dbmodels.StatusActive, "System", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner),
	}
	insertDirectoryUser(t, db, actorID, spaces)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(
		ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleAdmin, const4contactus.SpaceMemberRoleOwner},
	)
	require.NoError(t, err)
	require.Equal(t, []contract4spaceus.ManagedSpace{
		{SpaceID: "group_a", Title: "Alpha group", SpaceType: coretypes.SpaceTypeGroup},
		{SpaceID: "group_b", Title: "Alpha group", SpaceType: coretypes.SpaceTypeGroup},
		{SpaceID: "club_z", Title: "Zeta club", SpaceType: coretypes.SpaceTypeClub},
	}, got)

	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	require.JSONEq(t, `[
		{"spaceID":"group_a","title":"Alpha group","spaceType":"group"},
		{"spaceID":"group_b","title":"Alpha group","spaceType":"group"},
		{"spaceID":"club_z","title":"Zeta club","spaceType":"club"}
	]`, string(encoded))
	require.NotContains(t, string(encoded), "userContactID")
	require.NotContains(t, string(encoded), "modules")
	require.NotContains(t, string(encoded), "roles")
}

func TestCurrentManagedSpaceDirectory_RevalidatesEveryCandidate(t *testing.T) {
	const actorID = "directory-organiser"
	tests := []struct {
		name      string
		spaceType coretypes.SpaceType
		status    dbmodels.Status
		members   []string
		modules   []string
		role      string
		want      int
	}{
		{name: "removed_member", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusActive, members: []string{"other"}, modules: []string{string(directoryModuleID)}, role: const4contactus.SpaceMemberRoleOwner},
		{name: "role_changed", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusActive, members: []string{actorID}, modules: []string{string(directoryModuleID)}, role: const4contactus.SpaceMemberRoleMember},
		{name: "module_disabled", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusActive, members: []string{actorID}, role: const4contactus.SpaceMemberRoleOwner},
		{name: "archived", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusArchived, members: []string{actorID}, modules: []string{string(directoryModuleID)}, role: const4contactus.SpaceMemberRoleOwner},
		{name: "draft", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusDraft, members: []string{actorID}, modules: []string{string(directoryModuleID)}, role: const4contactus.SpaceMemberRoleOwner},
		{name: "system", spaceType: coretypes.SpaceTypeSystem, status: dbmodels.StatusActive, members: []string{actorID}, modules: []string{string(directoryModuleID)}, role: const4contactus.SpaceMemberRoleOwner},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			space := newDirectorySpace(t, db, coretypes.SpaceID("space_"+tt.name), tt.spaceType, tt.status, "Candidate", tt.members, tt.modules, tt.role)
			insertDirectoryUser(t, db, actorID, []directorySpace{space})
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner})
			require.NoError(t, err)
			require.Len(t, got, tt.want)
		})
	}
}

func TestCurrentManagedSpaceDirectory_IncludesEveryLegitimateOrdinarySpaceType(t *testing.T) {
	const actorID = "directory-organiser"
	for _, spaceType := range []coretypes.SpaceType{
		coretypes.SpaceTypeFamily,
		coretypes.SpaceTypeGroup,
		coretypes.SpaceTypeCompany,
		coretypes.SpaceTypeSpace,
		coretypes.SpaceTypeClub,
	} {
		t.Run(string(spaceType), func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			space := newDirectorySpace(t, db, coretypes.SpaceID("ordinary_"+spaceType), spaceType, dbmodels.StatusActive, "Ordinary", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner)
			insertDirectoryUser(t, db, actorID, []directorySpace{space})
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner})
			require.NoError(t, err)
			require.Equal(t, []contract4spaceus.ManagedSpace{{SpaceID: space.entry.ID, Title: "Ordinary", SpaceType: spaceType}}, got)
		})
	}
}

func TestCurrentManagedSpaceDirectory_MatchesCurrentSpaceAuthorityOrdinaryTypePolicy(t *testing.T) {
	const actorID = "directory-organiser"
	for _, spaceType := range []coretypes.SpaceType{
		coretypes.SpaceTypePersonal,
		coretypes.SpaceTypeFamily,
		coretypes.SpaceTypeGroup,
		coretypes.SpaceTypeCompany,
		coretypes.SpaceTypeSpace,
		coretypes.SpaceTypeClub,
		coretypes.SpaceTypeSystem,
		coretypes.SpaceTypeSpot,
	} {
		t.Run(string(spaceType), func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			space := newDirectorySpace(t, db, coretypes.SpaceID("policy_"+spaceType), spaceType, dbmodels.StatusActive, "Policy candidate", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner)
			insertDirectoryUser(t, db, actorID, []directorySpace{space})
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner})
			require.NoError(t, err)
			if validateOrdinarySpace(space.entry.Data) == nil {
				require.Len(t, got, 1)
			} else {
				require.Empty(t, got)
			}
		})
	}
}

func TestCurrentManagedSpaceDirectory_FailsClosedForMissingOrCorruptCandidates(t *testing.T) {
	const actorID = "directory-organiser"
	for _, tt := range []struct {
		name   string
		mutate func(t *testing.T, db dal.DB, spaceID coretypes.SpaceID)
	}{
		{name: "stale_user_brief", mutate: func(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) {
			// The Space record is deliberately absent.
		}},
		{name: "corrupt_space", mutate: func(t *testing.T, db dal.DB, spaceID coretypes.SpaceID) {
			require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("status", "corrupt")})
			}))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			good := newDirectorySpace(t, db, "good_"+coretypes.SpaceID(tt.name), coretypes.SpaceTypeGroup, dbmodels.StatusActive, "Would otherwise be listed", []string{actorID}, []string{string(directoryModuleID)}, const4contactus.SpaceMemberRoleOwner)
			spaceID := coretypes.SpaceID("broken_" + tt.name)
			space := directorySpace{entry: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{actorID})), role: const4contactus.SpaceMemberRoleOwner}
			space.entry.Data.Type = coretypes.SpaceTypeGroup
			space.entry.Data.Status = dbmodels.StatusActive
			space.entry.Data.Title = "Broken candidate"
			space.entry.Data.Modules = []string{string(directoryModuleID)}
			if tt.name != "stale_user_brief" {
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Insert(ctx, space.entry.Record)
				}))
			}
			insertDirectoryUser(t, db, actorID, []directorySpace{good, space})
			tt.mutate(t, db, spaceID)
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner})
			require.ErrorIs(t, err, facade.ErrUnauthorized)
			require.Nil(t, got)
		})
	}
}

func TestCurrentManagedSpaceDirectory_FailsClosedForInvalidRequestsAndUnavailableStorage(t *testing.T) {
	directory := NewCurrentManagedSpaceDirectory()
	ctx := facade.NewContextWithUserID(context.Background(), "directory-organiser")
	for _, tt := range []struct {
		name   string
		ctx    facade.ContextWithUser
		module coretypes.ExtID
		roles  []string
		want   error
	}{
		{name: "unauthenticated", ctx: facade.NewContextWithUser(facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()), nil), module: directoryModuleID, roles: []string{const4contactus.SpaceMemberRoleOwner}, want: facade.ErrUnauthenticated},
		{name: "invalid_module", ctx: ctx, module: "not allowed", roles: []string{const4contactus.SpaceMemberRoleOwner}, want: facade.ErrUnauthorized},
		{name: "missing_roles", ctx: ctx, module: directoryModuleID, want: facade.ErrUnauthorized},
		{name: "unknown_role", ctx: ctx, module: directoryModuleID, roles: []string{"organiser"}, want: facade.ErrUnauthorized},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := directory.ListActiveOrdinarySpacesForRoles(tt.ctx, tt.module, tt.roles)
			if tt.want != nil {
				require.ErrorIs(t, err, tt.want)
			} else {
				require.Error(t, err)
			}
			require.Nil(t, got)
		})
	}
}

func TestCurrentManagedSpaceDirectory_FailsClosedForStorageOutage(t *testing.T) {
	ctrl := gomock.NewController(t)
	backend := mock_dal.NewMockBackend(ctrl)
	backend.EXPECT().Adapter().Return(dal.NewAdapter("test", "memory")).AnyTimes()
	boom := errors.New("storage outage")
	backend.EXPECT().Get(gomock.Any(), gomock.Any()).Return(boom).Times(1)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dal.NewDB(backend)), "directory-organiser")

	got, err := NewCurrentManagedSpaceDirectory().ListActiveOrdinarySpacesForRoles(ctx, directoryModuleID, []string{const4contactus.SpaceMemberRoleOwner})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	require.Nil(t, got)
}

func newDirectorySpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, spaceType coretypes.SpaceType, status dbmodels.Status, title string, members, modules []string, role string) directorySpace {
	t.Helper()
	entry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo(members))
	entry.Data.Type = spaceType
	entry.Data.Status = status
	entry.Data.Title = title
	entry.Data.Modules = modules
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}))
	return directorySpace{entry: entry, role: role}
}

func insertDirectoryUser(t *testing.T, db dal.DB, actorID string, spaces []directorySpace) {
	t.Helper()
	require.NotEmpty(t, spaces)
	user := newUserForRename(actorID, spaces[0].entry, spaces[0].role)
	for _, space := range spaces[1:] {
		user.Data.SetSpaceBrief(space.entry.ID, &dbo4userus.UserSpaceBrief{
			SpaceBrief:    space.entry.Data.SpaceBrief,
			UserContactID: actorID + "-contact-" + string(space.entry.ID),
			Roles:         []string{space.role},
		})
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}))
}
