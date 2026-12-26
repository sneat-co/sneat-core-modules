package facade4spaceus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

var briefSyncNow = time.Date(2026, time.December, 10, 12, 0, 0, 0, time.UTC)

// insertBriefUser stores a valid user record holding the given space briefs.
func insertBriefUser(t *testing.T, db dal.DB, userID string, briefs map[string]*dbo4userus.UserSpaceBrief) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Brief", LastName: "Holder"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.work", RemoteAddr: "127.0.0.1"},
	}
	for spaceID, brief := range briefs {
		user.Data.SetSpaceBrief(coretypes.SpaceID(spaceID), brief)
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		}))
}

func companyBrief(modules []string, parentSpaceID string) *dbo4userus.UserSpaceBrief {
	brief := &dbo4userus.UserSpaceBrief{UserContactID: "c1", Roles: []string{"member"}}
	brief.Type = coretypes.SpaceTypeCompany
	brief.Title = "Acme"
	brief.Status = dbmodels.StatusActive
	brief.Modules = modules
	brief.ParentSpaceID = parentSpaceID
	return brief
}

func loadBrief(t *testing.T, db dal.DB, userID string, spaceID coretypes.SpaceID) *dbo4userus.UserSpaceBrief {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.Get(context.Background(), user.Record))
	brief := user.Data.GetUserSpaceInfoByID(spaceID)
	require.NotNil(t, brief, "user %s has no brief of %s", userID, spaceID)
	return brief
}

// syncAndApply runs syncMemberBriefs in one transaction, under the Firestore
// transaction contract, and applies its writes.
func syncAndApply(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, space *dbo4spaceus.SpaceDbo) (written int) {
	t.Helper()
	require.NoError(t, newFirestoreContractDB(db).RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			recordUpdates, err := syncMemberBriefs(ctx, tx, spaceID, space, briefSyncNow)
			if err != nil {
				return err
			}
			written = len(recordUpdates)
			for _, ru := range recordUpdates {
				if err := tx.Update(ctx, ru.Record.Key(), ru.Updates); err != nil {
					return err
				}
			}
			return nil
		}))
	return written
}

func TestSyncMemberBriefs_CopiesModulesAndParentOntoExistingBriefsOnly(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const spaceID = coretypes.SpaceID("team1")
	stale := companyBrief(nil, "")
	stale.CountryID = "IE"
	insertBriefUser(t, db, "stale", map[string]*dbo4userus.UserSpaceBrief{"team1": stale})
	current := companyBrief([]string{"gametable"}, "acme")
	current.CountryID = "IE"
	insertBriefUser(t, db, "current", map[string]*dbo4userus.UserSpaceBrief{"team1": current})
	insertBriefUser(t, db, "nobrief", map[string]*dbo4userus.UserSpaceBrief{"other": companyBrief(nil, "")})
	// "ghost" is a member id with no user record.
	space := &dbo4spaceus.SpaceDbo{}
	space.UserIDs = []string{"stale", "current", "nobrief", "ghost"}
	space.Status = dbmodels.StatusActive
	space.Modules = []string{"gametable"}
	space.ParentSpaceID = "acme"
	// SetUserCountry fills a brief's country without touching the space, so
	// the space's unknown country must not overwrite the brief's.
	space.CountryID = "--"

	written := syncAndApply(t, db, spaceID, space)

	assert.Equal(t, 1, written, "only the stale brief needs a write")
	stale = loadBrief(t, db, "stale", spaceID)
	assert.Equal(t, []string{"gametable"}, stale.Modules)
	assert.Equal(t, "acme", stale.ParentSpaceID)
	assert.Equal(t, "IE", stale.CountryID, "countryID is not synced")
	assertUserValid(t, db, "stale")
	assert.Equal(t, "Acme", stale.Title, "the rest of the brief is untouched")
	assert.Equal(t, "IE", loadBrief(t, db, "current", spaceID).CountryID)

	nobrief := dbo4userus.NewUserEntry("nobrief")
	require.NoError(t, db.Get(context.Background(), nobrief.Record))
	assert.Nil(t, nobrief.Data.GetUserSpaceInfoByID(spaceID), "no partial brief is created")
}

func TestSyncMemberBriefs_ClearsFieldsTheSpaceNoLongerHas(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const spaceID = coretypes.SpaceID("acme")
	insertBriefUser(t, db, "u1", map[string]*dbo4userus.UserSpaceBrief{"acme": companyBrief([]string{"gametable"}, "holding")})
	space := &dbo4spaceus.SpaceDbo{}
	space.UserIDs = []string{"u1"}

	require.Equal(t, 1, syncAndApply(t, db, spaceID, space))

	brief := loadBrief(t, db, "u1", spaceID)
	assert.Empty(t, brief.Modules)
	assert.Empty(t, brief.ParentSpaceID)
	assertUserValid(t, db, "u1")
}

// assertUserValid checks the record still passes the validation the user
// worker runs before the user's next write.
func assertUserValid(t *testing.T, db dal.DB, userID string) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.Get(context.Background(), user.Record))
	require.NoError(t, user.Data.Validate())
}

func TestSpaceMemberIDs_DedupesAndSkipsBlankAndMalformedIDs(t *testing.T) {
	ids := []string{"u1", "", "u2", "u1", "  ", "a/b", ".", "..", `a\b`, " u3", "u4\n", "u.5"}
	assert.Equal(t, []string{"u1", "u2", "u.5"}, spaceMemberIDs(context.Background(), "s1", ids),
		"a dot inside an ID is a valid document ID; only . and .. are not")
}

func TestLoadUsers_ReusesRecordsAlreadyRead(t *testing.T) {
	known := dbo4userus.NewUserEntry("u1")
	// failingUsersTx fails any read: the known record must not be read again,
	// and an entry with no record (an actor that was never loaded) is ignored.
	users, err := loadUsers(context.Background(), failingUsersTx{}, []string{"u1"}, dbo4userus.UserEntry{}, known)
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Same(t, known.Data, users[0].Data)
}

func TestSyncMemberBriefsReusing_LeavesLargeSpacesToTheBackfill(t *testing.T) {
	space := &dbo4spaceus.SpaceDbo{}
	for i := range maxInlineBriefSyncMembers + 1 {
		space.UserIDs = append(space.UserIDs, fmt.Sprintf("u%d", i))
	}
	updates, err := syncMemberBriefsReusing(context.Background(), failingUsersTx{}, "big", space, briefSyncNow)
	require.NoError(t, err, "no member is read")
	assert.Empty(t, updates)
}

func TestLoadSpaceUsers_NoMembersReadsNothing(t *testing.T) {
	users, err := loadSpaceUsers(context.Background(), failingUsersTx{}, "s1", &dbo4spaceus.SpaceDbo{})
	require.NoError(t, err)
	assert.Empty(t, users)
}

func TestSyncMemberBriefs_ReportsReadFailure(t *testing.T) {
	space := &dbo4spaceus.SpaceDbo{}
	space.UserIDs = []string{"u1"}
	_, err := syncMemberBriefs(context.Background(), failingUsersTx{}, "s1", space, briefSyncNow)
	require.ErrorIs(t, err, errInjected)
}

// failingUsersTx fails every multi-read; used where nothing else is read.
type failingUsersTx struct{ dal.ReadwriteTransaction }

func (failingUsersTx) GetMulti(context.Context, []dalrecord.Record) error { return errInjected }

// failUsersReadDB fails any multi-read that includes a user record, so the
// space itself still loads and only the members' read fails.
type failUsersReadDB struct{ dal.DB }

func (db failUsersReadDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, failUsersReadTx{ReadwriteTransaction: tx})
	}, options...)
}

type failUsersReadTx struct{ dal.ReadwriteTransaction }

func (tx failUsersReadTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		if r.Key().Collection() == dbo4userus.Kind {
			return errInjected
		}
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func withDB(ctx facade.ContextWithUser, db dal.DB) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), ctx.User().GetUserID())
}

func TestRegisterSpace_CopiesModuleMarkerOntoCreatorBrief(t *testing.T) {
	ctx := setupRegisterSpace(t)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	// Reads must precede writes in a Firestore transaction.
	ctx = withDB(ctx, newFirestoreContractDB(db))

	got, err := RegisterSpace(ctx, venueRegistration())
	require.NoError(t, err)

	brief := loadBrief(t, db, registerTestUserID, got.SpaceID)
	assert.Equal(t, []string{string(gametableExtID)}, brief.Modules)
}

func TestRegisterSpace_FailsWhenMembersCannotBeRead(t *testing.T) {
	ctx := setupRegisterSpace(t)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)

	_, err = RegisterSpace(withDB(ctx, failUsersReadDB{DB: db}), venueRegistration())
	require.ErrorIs(t, err, errInjected)
}

func TestCreateChildSpace_CopiesParentAndModulesOntoCreatorBrief(t *testing.T) {
	ctx := setupCreateChildSpace(t)
	// Two inherited modules: the child's modules field must be written once.
	seedParentModules(t, ctx, "club1", []string{"sneatclub", "games"})
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)

	got, err := CreateChildSpace(withDB(ctx, newFirestoreContractDB(db)), newTeamRequest())
	require.NoError(t, err)

	brief := loadBrief(t, db, childTestUserID, got.Space.ID)
	assert.Equal(t, "club1", brief.ParentSpaceID)
	assert.Equal(t, []string{"sneatclub", "games"}, brief.Modules)
	assertUserValid(t, db, childTestUserID)
}

func TestCreateChildSpace_FailsWhenMembersCannotBeRead(t *testing.T) {
	ctx := setupCreateChildSpace(t)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)

	_, err = CreateChildSpace(withDB(ctx, failUsersReadDB{DB: db}), newTeamRequest())
	require.ErrorIs(t, err, errInjected)
}

func TestCapabilityReserve_CopiesNewMarkerOntoMemberBriefs(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID, "member_2")
	insertBriefUser(t, db, actorID, map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	insertBriefUser(t, db, "member_2", map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	contract := newFirestoreContractDB(db)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), contract), actorID)

	_, err := NewCapabilityAuthority().ReserveRoleCapability(ctx, contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: capabilityRequest(spaceID),
		RequiredRoles:            []string{const4contactus.SpaceMemberRoleMember},
	})
	require.NoError(t, err)

	// Not only the acting user: every member's brief gets the marker.
	assert.Equal(t, []string{"games"}, loadBrief(t, db, actorID, spaceID).Modules)
	assert.Equal(t, []string{"games"}, loadBrief(t, db, "member_2", spaceID).Modules)
	assert.Equal(t, 1, contract.reads[dbo4userus.NewUserKey(actorID).String()], "the actor's record is read once")
	assertUserValid(t, db, "member_2")
}

func TestCapabilityReserve_WithoutRolesCopiesNewMarkerOntoEveryMemberBrief(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID, "member_2", "member_3", "no_brief")
	for _, id := range []string{actorID, "member_2", "member_3"} {
		insertBriefUser(t, db, id, map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	}
	insertBriefUser(t, db, "no_brief", map[string]*dbo4userus.UserSpaceBrief{"other": companyBrief(nil, "")})
	contract := newFirestoreContractDB(db)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), contract), actorID)

	_, err := NewCapabilityAuthority().Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err)

	for _, id := range []string{actorID, "member_2", "member_3"} {
		assert.Equal(t, []string{"games"}, loadBrief(t, db, id, spaceID).Modules, id)
		assertUserValid(t, db, id)
		assert.Equal(t, 1, contract.reads[dbo4userus.NewUserKey(id).String()], "%s is read once", id)
	}
	// The space, the evidence and three of the four members' briefs.
	assert.Equal(t, []int{5}, contract.rwTxWrites)
}

func TestCapabilityReserve_LeavesLargeSpaceBriefsToTheBackfill(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_1")
		actorID = "member_1"
	)
	members := []string{actorID}
	for i := range maxInlineBriefSyncMembers {
		members = append(members, fmt.Sprintf("m%d", i))
	}
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, members...)
	insertBriefUser(t, db, actorID, map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), newFirestoreContractDB(db)), actorID)

	_, err := NewCapabilityAuthority().Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err, "the reservation still succeeds")

	assert.Empty(t, loadBrief(t, db, actorID, spaceID).Modules)
}

func TestPlanRoleCapabilityActivation_ApplySyncsEveryMemberBrief(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("family_plan_briefs")
		actorID = "owner_plan"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeFamily, dbmodels.StatusActive, actorID, "member_2")
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	owner := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, owner.Record)
	}))
	insertBriefUser(t, db, "member_2", map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	contract := newFirestoreContractDB(db)
	ctx := facade.NewContextWithUserID(context.Background(), actorID)

	require.NoError(t, contract.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := NewCapabilityAuthority().PlanRoleCapabilityActivationInTransaction(ctx, tx, contract4spaceus.ReserveRoleCapabilityRequest{
			ReserveCapabilityRequest: capabilityRequest(spaceID),
			RequiredRoles:            []string{const4contactus.SpaceMemberRoleOwner},
		}, briefSyncNow)
		if err != nil {
			return err
		}
		// The owning command still reads after planning: planning wrote nothing.
		if err = tx.Get(txCtx, dbo4spaceus.NewSpaceEntry(spaceID).Record); err != nil {
			return err
		}
		return plan.Apply(txCtx, tx)
	}))

	assert.Contains(t, loadBrief(t, db, actorID, spaceID).Modules, "games")
	assert.Equal(t, []string{"games"}, loadBrief(t, db, "member_2", spaceID).Modules)
	assert.Equal(t, 1, contract.reads[dbo4userus.NewUserKey(actorID).String()], "the actor's record is read once")
}

func TestPlanRoleCapabilityActivation_FailsWhenMembersCannotBeRead(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("family_plan_briefs")
		actorID = "owner_plan"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeFamily, dbmodels.StatusActive, actorID, "member_2")
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	owner := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, owner.Record)
	}))
	ctx := facade.NewContextWithUserID(context.Background(), actorID)

	err := db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		// The actor is read with the space; only member_2's read fails.
		_, err := NewCapabilityAuthority().PlanRoleCapabilityActivationInTransaction(ctx, failSecondUsersReadTx{ReadwriteTransaction: tx}, contract4spaceus.ReserveRoleCapabilityRequest{
			ReserveCapabilityRequest: capabilityRequest(spaceID),
			RequiredRoles:            []string{const4contactus.SpaceMemberRoleOwner},
		}, briefSyncNow)
		return err
	})
	require.ErrorIs(t, err, errInjected)
}

// failSecondUsersReadTx fails a multi-read made of user records only.
type failSecondUsersReadTx struct{ dal.ReadwriteTransaction }

func (tx failSecondUsersReadTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	for _, r := range records {
		if r.Key().Collection() != dbo4userus.Kind {
			return tx.ReadwriteTransaction.GetMulti(ctx, records)
		}
	}
	return errInjected
}

func TestPlanPersonalCapabilityActivation_ApplySyncsOwnerBrief(t *testing.T) {
	db := personalOwnerFixture(t)
	contract := newFirestoreContractDB(db)
	caller := facade.NewContextWithUserID(context.Background(), personalOwnerBuyer)
	before := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), before.Record))

	require.NoError(t, contract.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, tx, personalCapabilityRequest(), before.Data.UpdatedAt.Add(time.Minute))
		if err != nil {
			return err
		}
		// The owning command still reads after planning: planning wrote nothing.
		if err = tx.Get(ctx, dbo4spaceus.NewSpaceEntry(personalOwnerSpace).Record); err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	}))

	assert.Contains(t, loadBrief(t, db, personalOwnerBuyer, personalOwnerSpace).Modules, "datatug")
	assert.Equal(t, 1, contract.reads[dbo4userus.NewUserKey(personalOwnerBuyer).String()], "the owner's record is read once")
}

func TestCapabilityReserve_FailsWhenMembersCannotBeRead(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), failUsersReadDB{DB: db}), actorID)

	_, err := NewCapabilityAuthority().Reserve(ctx, capabilityRequest(spaceID))
	require.ErrorIs(t, err, errInjected)
}

func TestPlanPersonalCapabilityActivation_ApplyReportsSpaceWriteFailure(t *testing.T) {
	db := personalOwnerFixture(t)
	caller := facade.NewContextWithUserID(context.Background(), personalOwnerBuyer)
	before := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), before.Record))

	err := (&faultyDeleteDB{DB: db, failUpdate: true}).RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, tx, personalCapabilityRequest(), before.Data.UpdatedAt.Add(time.Minute))
		if err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	})
	require.ErrorIs(t, err, errInjected)
}
