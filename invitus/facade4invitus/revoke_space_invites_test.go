package facade4invitus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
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
	"github.com/strongo/strongoapp/with"
)

const revokeSpaceID coretypes.SpaceID = "revokespace"

const (
	revokeOwnerID  = "owner-user"
	revokeMemberID = "member-user"
)

func revokeTestSpace(userIDs ...string) dbo4spaceus.SpaceEntry {
	now := time.Now()
	space := dbo4spaceus.NewSpaceEntry(revokeSpaceID)
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Title = "Revoke test"
	space.Data.Status = dbmodels.StatusActive
	space.Data.UserIDs = userIDs
	space.Data.CreatedBy = userIDs[0]
	space.Data.CreatedAt = now
	space.Data.UpdatedBy = userIDs[0]
	space.Data.UpdatedAt = now
	space.Data.Version = 1
	return space
}

func revokeTestUser(userID string, space dbo4spaceus.SpaceEntry, roles ...string) dbo4userus.UserEntry {
	data := new(dbo4userus.UserDbo)
	data.Type = briefs4contactus.ContactTypePerson
	data.Status = dbmodels.StatusActive
	data.Names = &person.NameFields{FirstName: "First" + userID, LastName: "Last"}
	data.Gender = "unknown"
	data.AgeGroup = "unknown"
	data.CountryID = with.UnknownCountryID
	data.CreatedAt = time.Now()
	data.CreatedBy = userID
	data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    space.Data.SpaceBrief,
		UserContactID: userID + "-contact",
		Roles:         roles,
	})
	return dbo4userus.NewUserEntryWithDbo(userID, data)
}

func revokeTestInvite(id string, spaceID coretypes.SpaceID, status dbo4invitus.InviteStatus) InviteEntry {
	dbo := &dbo4invitus.InviteDbo{
		Status:     status,
		Pin:        "1234",
		SpaceID:    spaceID,
		FromUserID: revokeOwnerID,
		Roles:      []string{"contributor"},
		Address:    "mass@example.com",
	}
	dbo.Type = dbo4invitus.InviteTypeMass
	dbo.Channel = "email"
	dbo.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
		UserID: revokeOwnerID, ContactID: "owner-contact", Title: "Owner",
	}}
	dbo.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	dbo.CreatedAt = time.Now()
	return NewInviteEntryWithDbo(id, dbo)
}

type revokeFixture struct {
	db  dal.DB
	ctx facade.ContextWithUser
}

// newRevokeFixture stores a group Space with an owner and an ordinary member,
// and one invite per known status (plus a pending invite of another Space).
func newRevokeFixture(t *testing.T, actorID string, extra ...dalrecord.Record) revokeFixture {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := revokeTestSpace(revokeOwnerID, revokeMemberID)
	records := []dalrecord.Record{
		space.Record,
		revokeTestUser(revokeOwnerID, space, const4contactus.SpaceMemberRoleOwner).Record,
		revokeTestUser(revokeMemberID, space, const4contactus.SpaceMemberRoleMember).Record,
		revokeTestInvite("pending", revokeSpaceID, dbo4invitus.InviteStatusPending).Record,
		revokeTestInvite("sending", revokeSpaceID, dbo4invitus.InviteStatusSending).Record,
		revokeTestInvite("sent", revokeSpaceID, dbo4invitus.InviteStatusSent).Record,
		revokeTestInvite("accepted", revokeSpaceID, dbo4invitus.InviteStatusAccepted).Record,
		revokeTestInvite("declined", revokeSpaceID, dbo4invitus.InviteStatusDeclined).Record,
		revokeTestInvite("expired", revokeSpaceID, dbo4invitus.InviteStatusExpired).Record,
		revokeTestInvite("revoked", revokeSpaceID, dbo4invitus.InviteStatusRevoked).Record,
		revokeTestInvite("other", "otherspace", dbo4invitus.InviteStatusPending).Record,
	}
	records = append(records, extra...)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, records)
	}))
	return revokeFixture{
		db:  db,
		ctx: facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID),
	}
}

func (f revokeFixture) status(t *testing.T, inviteID string) dbo4invitus.InviteStatus {
	t.Helper()
	invite := NewInviteEntry(inviteID)
	require.NoError(t, f.db.Get(context.Background(), invite.Record))
	return invite.Data.Status
}

func (f revokeFixture) requireStatuses(t *testing.T, expected map[string]dbo4invitus.InviteStatus) {
	t.Helper()
	for id, status := range expected {
		assert.Equal(t, status, f.status(t, id), "invite %s", id)
	}
}

var untouchedInvites = map[string]dbo4invitus.InviteStatus{
	"accepted": dbo4invitus.InviteStatusAccepted,
	"declined": dbo4invitus.InviteStatusDeclined,
	"expired":  dbo4invitus.InviteStatusExpired,
	"revoked":  dbo4invitus.InviteStatusRevoked,
	"other":    dbo4invitus.InviteStatusPending,
}

func spaceRequest() dto4spaceus.SpaceRequest {
	return dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID}
}

func TestRevokeSpaceInvites_AllPendingLike(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID)
	response, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.NoError(t, err)
	assert.Equal(t, RevokeSpaceInvitesResponse{RevokedCount: 3}, response)
	f.requireStatuses(t, map[string]dbo4invitus.InviteStatus{
		"pending": dbo4invitus.InviteStatusRevoked,
		"sending": dbo4invitus.InviteStatusRevoked,
		"sent":    dbo4invitus.InviteStatusRevoked,
	})
	f.requireStatuses(t, untouchedInvites)

	// Idempotent: a second call has nothing left to revoke.
	response, err = RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.NoError(t, err)
	assert.Equal(t, RevokeSpaceInvitesResponse{}, response)
}

// legacyInviteDbo stores an invite exactly as an older version wrote it: its
// status ("active" or empty) is refused by today's InviteDbo.Validate, so the
// fixture bypasses validation the way the old writer did.
type legacyInviteDbo struct {
	dbo4invitus.InviteDbo
}

func (legacyInviteDbo) Validate() error { return nil }

func legacyInvite(id string, status dbo4invitus.InviteStatus) dalrecord.Record {
	invite := revokeTestInvite(id, revokeSpaceID, status)
	return dalrecord.NewRecordWithData(invite.Key, &legacyInviteDbo{InviteDbo: *invite.Data})
}

func TestRevokeSpaceInvites_LegacyLiveStatuses(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID, legacyInvite("legacy-active", "active"), legacyInvite("legacy-empty", ""))
	port := NewSpaceInvites()
	has, err := port.HasPendingSpaceInvitesInSession(f.ctx, f.db, revokeSpaceID)
	require.NoError(t, err)
	assert.True(t, has)

	response, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "legacy-empty"})
	require.NoError(t, err)
	assert.Equal(t, 1, response.RevokedCount)

	response, err = RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.NoError(t, err)
	assert.Equal(t, 4, response.RevokedCount, "pending, sending, sent and legacy active")
	f.requireStatuses(t, map[string]dbo4invitus.InviteStatus{
		"legacy-active": dbo4invitus.InviteStatusRevoked,
		"legacy-empty":  dbo4invitus.InviteStatusRevoked,
	})
	has, err = port.HasPendingSpaceInvitesInSession(f.ctx, f.db, revokeSpaceID)
	require.NoError(t, err)
	assert.False(t, has)
}

func TestRevokeSpaceInvites_StampsRevokedTime(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID)
	before := time.Now()
	_, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "pending"})
	require.NoError(t, err)
	invite := NewInviteEntry("pending")
	require.NoError(t, f.db.Get(context.Background(), invite.Record))
	assert.False(t, invite.Data.Revoked.Before(before), "revoked time must be set by the revoke")
}

func TestRevokeSpaceInvites_SingleInvite(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID)
	response, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "sent"})
	require.NoError(t, err)
	assert.Equal(t, 1, response.RevokedCount)
	f.requireStatuses(t, map[string]dbo4invitus.InviteStatus{
		"sent":    dbo4invitus.InviteStatusRevoked,
		"pending": dbo4invitus.InviteStatusPending,
		"sending": dbo4invitus.InviteStatusSending,
	})

	for id := range untouchedInvites {
		if id == "other" {
			continue
		}
		response, err = RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: id})
		require.NoError(t, err, id)
		assert.Equal(t, 0, response.RevokedCount, id)
	}
	f.requireStatuses(t, untouchedInvites)
}

func TestRevokeSpaceInvites_SingleInviteRefusals(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID)
	_, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "missing"})
	require.ErrorIs(t, err, facade.ErrBadRequest)

	_, err = RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "other"})
	require.ErrorIs(t, err, facade.ErrBadRequest)
	assert.Equal(t, dbo4invitus.InviteStatusPending, f.status(t, "other"))
}

func TestRevokeSpaceInvites_Authority(t *testing.T) {
	for _, tc := range []struct {
		name    string
		actorID string
		target  coretypes.SpaceID
		wantErr error
	}{
		{name: "ordinary_member", actorID: revokeMemberID, target: revokeSpaceID, wantErr: facade.ErrForbidden},
		{name: "non_member_without_user_record", actorID: "stranger", target: revokeSpaceID, wantErr: facade.ErrForbidden},
		// N6: a missing Space answers exactly like a Space the caller does not own.
		{name: "missing_space", actorID: revokeOwnerID, target: "nospace", wantErr: dal4spaceus.ErrNotSpaceOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRevokeFixture(t, tc.actorID)
			_, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: tc.target}})
			require.ErrorIs(t, err, tc.wantErr)
			assert.Equal(t, dbo4invitus.InviteStatusPending, f.status(t, "pending"))
		})
	}
}

func TestRevokeSpaceInvites_OwnerWithoutBrief(t *testing.T) {
	// The actor is in Space.UserIDs but their user record has no brief for it.
	space := revokeTestSpace(revokeOwnerID, revokeMemberID)
	strayUser := revokeTestUser("stray", dbo4spaceus.NewSpaceEntryWithDbo("elsewhere", space.Data), const4contactus.SpaceMemberRoleOwner)
	db := sneatcoretesting.NewMemoryDB()
	space.Data.UserIDs = append(space.Data.UserIDs, "stray")
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []dalrecord.Record{space.Record, strayUser.Record})
	}))
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "stray")
	_, err := RevokeSpaceInvites(ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.ErrorIs(t, err, facade.ErrForbidden)
}

func TestRevokeSpaceInvitesRequest_Validate(t *testing.T) {
	require.Error(t, RevokeSpaceInvitesRequest{}.Validate())
	require.Error(t, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: " x"}.Validate())
	require.NoError(t, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "x"}.Validate())

	f := newRevokeFixture(t, revokeOwnerID)
	_, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{})
	require.Error(t, err)
}

func TestRevokeSpaceInvites_NoDBInContext(t *testing.T) {
	noDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errInjected
	})
	ctx := facade.NewContextWithUserID(noDB, revokeOwnerID)
	_, err := RevokeSpaceInvites(ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.Error(t, err)
	_, err = NewSpaceInvites().RevokePendingSpaceInvites(ctx, revokeSpaceID)
	require.Error(t, err)
}

func manyPendingInvites(n int) []dalrecord.Record {
	records := make([]dalrecord.Record, n)
	for i := range n {
		records[i] = revokeTestInvite(fmt.Sprintf("bulk%03d", i), revokeSpaceID, dbo4invitus.InviteStatusPending).Record
	}
	return records
}

func TestRevokeSpaceInvites_BoundedBatch(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID, manyPendingInvites(MaxInvitesRevokedPerTransaction)...)
	// 100 bulk + 3 fixture pending-like invites.
	response, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.NoError(t, err)
	assert.Equal(t, RevokeSpaceInvitesResponse{RevokedCount: MaxInvitesRevokedPerTransaction, HasMore: true}, response)

	response, err = RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest()})
	require.NoError(t, err)
	assert.Equal(t, RevokeSpaceInvitesResponse{RevokedCount: 3}, response)
}

func TestSpaceInvites_RevokePendingSpaceInvites(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID, manyPendingInvites(MaxInvitesRevokedPerTransaction)...)
	port := NewSpaceInvites()

	has, err := port.HasPendingSpaceInvitesInSession(f.ctx, f.db, revokeSpaceID)
	require.NoError(t, err)
	assert.True(t, has)

	revoked, err := port.RevokePendingSpaceInvites(f.ctx, revokeSpaceID)
	require.NoError(t, err)
	assert.Equal(t, MaxInvitesRevokedPerTransaction+3, revoked)
	f.requireStatuses(t, untouchedInvites)

	has, err = port.HasPendingSpaceInvitesInSession(f.ctx, f.db, revokeSpaceID)
	require.NoError(t, err)
	assert.False(t, has)
}

func TestSpaceInvites_RevokePendingSpaceInvites_BoundExhausted(t *testing.T) {
	previous := maxRevokeBatches
	maxRevokeBatches = 1
	t.Cleanup(func() { maxRevokeBatches = previous })

	f := newRevokeFixture(t, revokeOwnerID, manyPendingInvites(MaxInvitesRevokedPerTransaction)...)
	revoked, err := NewSpaceInvites().RevokePendingSpaceInvites(f.ctx, revokeSpaceID)
	require.ErrorIs(t, err, ErrTooManyPendingInvites)
	assert.Equal(t, MaxInvitesRevokedPerTransaction, revoked)
}

func TestSpaceInvites_RevokePendingSpaceInvites_Forbidden(t *testing.T) {
	f := newRevokeFixture(t, revokeMemberID)
	revoked, err := NewSpaceInvites().RevokePendingSpaceInvites(f.ctx, revokeSpaceID)
	require.ErrorIs(t, err, facade.ErrForbidden)
	assert.Zero(t, revoked)
}

// faultyDB injects failures into the read-write transactions it runs.
type faultyDB struct {
	dal.DB
	failGet    bool
	failMulti  bool
	failQuery  bool
	failNext   bool
	failUpdate int // fail the N-th Update (1-based); 0 = never
}

func (db *faultyDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &faultyTx{ReadwriteTransaction: tx, db: db})
	}, options...)
}

type faultyTx struct {
	dal.ReadwriteTransaction
	db      *faultyDB
	updates int
}

var errInjected = errors.New("injected fault")

func (tx *faultyTx) Get(ctx context.Context, record dalrecord.Record) error {
	if tx.db.failGet {
		return errInjected
	}
	return tx.ReadwriteTransaction.Get(ctx, record)
}

func (tx *faultyTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if tx.db.failMulti {
		return errInjected
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *faultyTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if tx.db.failQuery {
		return nil, errInjected
	}
	reader, err := tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
	if err == nil && tx.db.failNext {
		reader = failingReader{RecordsReader: reader}
	}
	return reader, err
}

type failingReader struct{ dal.RecordsReader }

func (failingReader) Next() (dalrecord.Record, error) { return nil, errInjected }

func (tx *faultyTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.updates++
	if tx.db.failUpdate == tx.updates {
		return errInjected
	}
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func TestRevokeSpaceInvites_TransactionFaultsRollBack(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fault    faultyDB
		inviteID string
	}{
		{name: "space_read", fault: faultyDB{failMulti: true}},
		{name: "invite_read", fault: faultyDB{failGet: true}, inviteID: "pending"},
		{name: "invite_query", fault: faultyDB{failQuery: true}},
		{name: "invite_next", fault: faultyDB{failNext: true}},
		{name: "second_update", fault: faultyDB{failUpdate: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRevokeFixture(t, revokeOwnerID)
			fault := tc.fault
			fault.DB = f.db
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), &fault), revokeOwnerID)
			_, err := RevokeSpaceInvites(ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: tc.inviteID})
			require.ErrorIs(t, err, errInjected)
			// Nothing committed: the first update of the batch was rolled back too.
			f.requireStatuses(t, map[string]dbo4invitus.InviteStatus{
				"pending": dbo4invitus.InviteStatusPending,
				"sending": dbo4invitus.InviteStatusSending,
				"sent":    dbo4invitus.InviteStatusSent,
			})
		})
	}
}

// readsBeforeWritesDB enforces Firestore's transaction rule that the memory
// DAL does not: once a transaction has written, any further read fails.
type readsBeforeWritesDB struct {
	dal.DB
}

var errReadAfterWrite = errors.New("read after write in a transaction")

func (db readsBeforeWritesDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &readsBeforeWritesTx{ReadwriteTransaction: tx})
	}, options...)
}

type readsBeforeWritesTx struct {
	dal.ReadwriteTransaction
	wrote bool
}

func (tx *readsBeforeWritesTx) Get(ctx context.Context, record dalrecord.Record) error {
	if tx.wrote {
		return errReadAfterWrite
	}
	return tx.ReadwriteTransaction.Get(ctx, record)
}

func (tx *readsBeforeWritesTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if tx.wrote {
		return errReadAfterWrite
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *readsBeforeWritesTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if tx.wrote {
		return nil, errReadAfterWrite
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (tx *readsBeforeWritesTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func TestRevokeSpaceInvites_AllReadsBeforeWrites(t *testing.T) {
	f := newRevokeFixture(t, revokeOwnerID, manyPendingInvites(MaxInvitesRevokedPerTransaction)...)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), readsBeforeWritesDB{DB: f.db}), revokeOwnerID)

	response, err := RevokeSpaceInvites(ctx, RevokeSpaceInvitesRequest{SpaceRequest: spaceRequest(), InviteID: "sent"})
	require.NoError(t, err)
	assert.Equal(t, 1, response.RevokedCount)

	revoked, err := NewSpaceInvites().RevokePendingSpaceInvites(ctx, revokeSpaceID)
	require.NoError(t, err)
	assert.Equal(t, MaxInvitesRevokedPerTransaction+2, revoked)

	// The guard itself works: a read after a write is refused.
	err = f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		guarded := &readsBeforeWritesTx{ReadwriteTransaction: tx, wrote: true}
		require.ErrorIs(t, guarded.Get(ctx, NewInviteEntry("pending").Record), errReadAfterWrite)
		require.ErrorIs(t, guarded.GetMulti(ctx, nil), errReadAfterWrite)
		_, qErr := guarded.ExecuteQueryToRecordsReader(ctx, nil)
		require.ErrorIs(t, qErr, errReadAfterWrite)
		return nil
	})
	require.NoError(t, err)
}
