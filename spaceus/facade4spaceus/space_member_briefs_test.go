package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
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

// syncAndApply runs syncMemberBriefs in one transaction and applies its writes.
func syncAndApply(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, space *dbo4spaceus.SpaceDbo) (written int) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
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
	insertBriefUser(t, db, "stale", map[string]*dbo4userus.UserSpaceBrief{"team1": companyBrief(nil, "")})
	insertBriefUser(t, db, "current", map[string]*dbo4userus.UserSpaceBrief{"team1": companyBrief([]string{"gametable"}, "acme")})
	insertBriefUser(t, db, "nobrief", map[string]*dbo4userus.UserSpaceBrief{"other": companyBrief(nil, "")})
	// "ghost" is a member id with no user record.
	space := &dbo4spaceus.SpaceDbo{}
	space.UserIDs = []string{"stale", "current", "nobrief", "ghost"}
	space.Modules = []string{"gametable"}
	space.ParentSpaceID = "acme"

	written := syncAndApply(t, db, spaceID, space)

	assert.Equal(t, 1, written, "only the stale brief needs a write")
	stale := loadBrief(t, db, "stale", spaceID)
	assert.Equal(t, []string{"gametable"}, stale.Modules)
	assert.Equal(t, "acme", stale.ParentSpaceID)
	assert.Equal(t, "Acme", stale.Title, "the rest of the brief is untouched")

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
}

func TestLoadSpaceUsers_NoMembersReadsNothing(t *testing.T) {
	users, err := loadSpaceUsers(context.Background(), failingUsersTx{}, &dbo4spaceus.SpaceDbo{})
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
	ctx = withDB(ctx, strictReadsBeforeWritesDB{DB: db})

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
	seedParentModules(t, ctx, "club1", []string{"sneatclub"})
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)

	got, err := CreateChildSpace(withDB(ctx, strictReadsBeforeWritesDB{DB: db}), newTeamRequest())
	require.NoError(t, err)

	brief := loadBrief(t, db, childTestUserID, got.Space.ID)
	assert.Equal(t, "club1", brief.ParentSpaceID)
	assert.Equal(t, []string{"sneatclub"}, brief.Modules)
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
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	insertBriefUser(t, db, actorID, map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), strictReadsBeforeWritesDB{DB: db}), actorID)

	_, err := NewCapabilityAuthority().Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err)

	assert.Equal(t, []string{"games"}, loadBrief(t, db, actorID, spaceID).Modules)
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

// strictReadsBeforeWritesDB fails any read made after a write of the same
// transaction, as Firestore does. Unlike readsBeforeWritesDB it also counts
// Set and Insert, which the registration and capability paths use.
type strictReadsBeforeWritesDB struct{ dal.DB }

func (db strictReadsBeforeWritesDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &strictReadsBeforeWritesTx{ReadwriteTransaction: tx})
	}, options...)
}

type strictReadsBeforeWritesTx struct {
	dal.ReadwriteTransaction
	wrote bool
}

func (tx *strictReadsBeforeWritesTx) Get(ctx context.Context, record dalrecord.Record) error {
	if tx.wrote {
		return errReadAfterWrite
	}
	return tx.ReadwriteTransaction.Get(ctx, record)
}

func (tx *strictReadsBeforeWritesTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if tx.wrote {
		return errReadAfterWrite
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *strictReadsBeforeWritesTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if tx.wrote {
		return nil, errReadAfterWrite
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (tx *strictReadsBeforeWritesTx) Set(ctx context.Context, record dalrecord.Record) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.Set(ctx, record)
}

func (tx *strictReadsBeforeWritesTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (tx *strictReadsBeforeWritesTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}
