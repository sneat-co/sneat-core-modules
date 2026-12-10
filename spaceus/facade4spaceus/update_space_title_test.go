package facade4spaceus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestUpdateSpaceTitlePropagatesToUserBriefs(t *testing.T) {
	const (
		managerID = "manager-1"
		memberID  = "member-1"
	)
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForRename(spaceID, "Old name", managerID, memberID)
	manager := newUserForRename(managerID, space, const4contactus.SpaceMemberRoleOwner)
	member := newUserForRename(memberID, space, const4contactus.SpaceMemberRoleMember)
	insertRenameFixtures(t, db, space.Record, manager.Record, member.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), managerID)
	got, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})
	require.NoError(t, err)
	require.Equal(t, "New name", got.Data.Title)

	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	reloadedManager := dbo4userus.NewUserEntry(managerID)
	reloadedMember := dbo4userus.NewUserEntry(memberID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	require.NoError(t, db.Get(context.Background(), reloadedManager.Record))
	require.NoError(t, db.Get(context.Background(), reloadedMember.Record))
	require.Equal(t, "New name", reloadedSpace.Data.Title)
	require.Equal(t, "New name", reloadedManager.Data.Spaces[string(spaceID)].Title)
	require.Equal(t, "New name", reloadedMember.Data.Spaces[string(spaceID)].Title)
}

func TestUpdateSpaceTitleRejectsOrdinaryMember(t *testing.T) {
	const (
		managerID = "manager-1"
		memberID  = "member-1"
	)
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForRename(spaceID, "Old name", managerID, memberID)
	manager := newUserForRename(managerID, space, const4contactus.SpaceMemberRoleOwner)
	member := newUserForRename(memberID, space, const4contactus.SpaceMemberRoleMember)
	insertRenameFixtures(t, db, space.Record, manager.Record, member.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), memberID)
	_, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "Unauthorised rename",
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, facade.ErrForbidden), "expected forbidden error, got %v", err)

	reloadedSpace := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), reloadedSpace.Record))
	require.Equal(t, "Old name", reloadedSpace.Data.Title)
}

func newSpaceForRename(
	spaceID coretypes.SpaceID,
	title string,
	userIDs ...string,
) dbo4spaceus.SpaceEntry {
	data := newValidSpaceDbo(userIDs)
	data.Type = coretypes.SpaceTypeGroup
	data.Title = title
	return dbo4spaceus.NewSpaceEntryWithDbo(spaceID, data)
}

func newUserForRename(
	userID string,
	space dbo4spaceus.SpaceEntry,
	role string,
) dbo4userus.UserEntry {
	now := time.Now()
	data := new(dbo4userus.UserDbo)
	// A UserDbo must satisfy ContactBase.Validate(): type, status and a name.
	// dalgo v0.64 runs record validation in the framework write pipeline, so
	// an incomplete fixture is now rejected at insert instead of sailing
	// through the in-memory adapter unchecked.
	data.Type = briefs4contactus.ContactTypePerson
	data.Status = dbmodels.StatusActive
	data.Names = &person.NameFields{FirstName: "First" + userID, LastName: "Last"}
	data.Gender = "unknown"
	data.AgeGroup = "unknown"
	data.CountryID = with.UnknownCountryID
	data.CreatedAt = now
	data.CreatedBy = userID
	data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    space.Data.SpaceBrief,
		UserContactID: userID + "-contact",
		Roles:         []string{role},
	})
	return dbo4userus.NewUserEntryWithDbo(userID, data)
}

func insertRenameFixtures(t *testing.T, db dal.DB, records ...record.Record) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.InsertMulti(ctx, records)
		},
	))
}

func TestUpdateSpaceTitle_DuplicateMemberIDsWriteEachBriefOnce(t *testing.T) {
	const (
		managerID = "manager-1"
		memberID  = "member-1"
	)
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForRename(spaceID, "Old name", managerID, memberID, memberID, managerID)
	manager := newUserForRename(managerID, space, const4contactus.SpaceMemberRoleOwner)
	member := newUserForRename(memberID, space, const4contactus.SpaceMemberRoleMember)
	insertRenameFixtures(t, db, space.Record, manager.Record, member.Record)
	contract := newFirestoreContractDB(db)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), contract), managerID)
	_, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})
	require.NoError(t, err, "a user listed twice is written once")
	require.Equal(t, []int{3}, contract.rwTxWrites, "the space and two user records")
	reloaded := dbo4userus.NewUserEntry(memberID)
	require.NoError(t, db.Get(context.Background(), reloaded.Record))
	require.Equal(t, "New name", reloaded.Data.Spaces[string(spaceID)].Title)
}

// legacyMembersDB makes every space record read in a read-write transaction
// list blank and malformed member IDs as well, as a legacy record might:
// SpaceDbo.Validate rejects a blank one, so such a record cannot be seeded.
type legacyMembersDB struct {
	dal.DB
	injected *int
}

func (db legacyMembersDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, legacyMembersTx{ReadwriteTransaction: tx, injected: db.injected})
	}, options...)
}

type legacyMembersTx struct {
	dal.ReadwriteTransaction
	injected *int
}

func (tx legacyMembersTx) GetMulti(ctx context.Context, records []record.Record) error {
	if err := tx.ReadwriteTransaction.GetMulti(ctx, records); err != nil {
		return err
	}
	for _, r := range records {
		if !r.Exists() {
			continue
		}
		if space, ok := r.Data().(*dbo4spaceus.SpaceDbo); ok {
			space.UserIDs = append(space.UserIDs, "", "  ", "a/b")
			*tx.injected++
		}
	}
	return nil
}

func TestUpdateSpaceTitle_SkipsBlankAndMalformedMemberIDs(t *testing.T) {
	const (
		managerID = "manager-1"
		memberID  = "member-1"
	)
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	// The members' briefs still carry the old title; the space has the new
	// one, so only the briefs are written (a space record with a blank
	// member ID could not be written at all).
	stale := newSpaceForRename(spaceID, "Old name", managerID, memberID)
	manager := newUserForRename(managerID, stale, const4contactus.SpaceMemberRoleOwner)
	member := newUserForRename(memberID, stale, const4contactus.SpaceMemberRoleMember)
	space := newSpaceForRename(spaceID, "New name", managerID, memberID)
	insertRenameFixtures(t, db, space.Record, manager.Record, member.Record)
	contract := newFirestoreContractDB(db)
	var injected int

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), legacyMembersDB{DB: contract, injected: &injected}), managerID)
	_, err := UpdateSpaceTitle(ctx, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New name",
	})
	require.NoError(t, err)
	require.Positive(t, injected, "the space record was read with the legacy IDs")
	require.Equal(t, []int{2}, contract.rwTxWrites, "the two members' briefs, nothing for the bad IDs")
	var userReads []string
	for key := range contract.reads {
		if strings.HasPrefix(key, dbo4userus.Kind+"/") {
			userReads = append(userReads, key)
		}
	}
	require.ElementsMatch(t, []string{
		dbo4userus.NewUserKey(managerID).String(),
		dbo4userus.NewUserKey(memberID).String(),
	}, userReads, "no blank or malformed member ID is read")
	reloaded := dbo4userus.NewUserEntry(memberID)
	require.NoError(t, db.Get(context.Background(), reloaded.Record))
	require.Equal(t, "New name", reloaded.Data.Spaces[string(spaceID)].Title)
}
