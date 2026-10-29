package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	delSpaceID    coretypes.SpaceID = "delspace"
	delPersonalID coretypes.SpaceID = "personalspace"
	delOwnerID                      = "owner-1"
	delMemberID                     = "member-1"
	delModuleID   coretypes.ExtID   = "datatug"
)

// fakeCleanup is a participant whose prepared plan deletes its module's ext
// record. It records how it was called.
type fakeCleanupParticipant struct {
	notEmpty      bool
	nilCleanup    bool
	prepareErr    error
	deleteErr     error
	prepared      []contract4spaceus.SpaceDataCleanupRequest
	deletedModule []coretypes.ExtID
}

type fakeCleanup struct {
	participant *fakeCleanupParticipant
	request     contract4spaceus.SpaceDataCleanupRequest
}

func (p *fakeCleanupParticipant) PrepareSpaceDataCleanup(ctx context.Context, tx dal.ReadwriteTransaction, request contract4spaceus.SpaceDataCleanupRequest) (contract4spaceus.SpaceDataCleanup, error) {
	p.prepared = append(p.prepared, request)
	if p.prepareErr != nil {
		return nil, p.prepareErr
	}
	if p.nilCleanup {
		return nil, nil
	}
	return &fakeCleanup{participant: p, request: request}, nil
}

func (c *fakeCleanup) IsEmpty() bool { return !c.participant.notEmpty }

func (c *fakeCleanup) DeleteSpaceData(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if c.participant.deleteErr != nil {
		return c.participant.deleteErr
	}
	c.participant.deletedModule = append(c.participant.deletedModule, c.request.ModuleID)
	return tx.Delete(ctx, dbo4spaceus.NewSpaceModuleKey(c.request.SpaceID, c.request.ModuleID))
}

// withDeleteSpaceRegistry swaps the participant registry and invites reader
// for the duration of a test.
func withDeleteSpaceRegistry(t *testing.T, reader contract4invitus.PendingSpaceInvitesReader, participants map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant) {
	t.Helper()
	spaceDataCleanupParticipants.Lock()
	prevParticipants := spaceDataCleanupParticipants.byModule
	spaceDataCleanupParticipants.byModule = make(map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant)
	spaceDataCleanupParticipants.Unlock()
	pendingSpaceInvites.Lock()
	prevReader := pendingSpaceInvites.reader
	pendingSpaceInvites.reader = reader
	pendingSpaceInvites.Unlock()
	t.Cleanup(func() {
		spaceDataCleanupParticipants.Lock()
		spaceDataCleanupParticipants.byModule = prevParticipants
		spaceDataCleanupParticipants.Unlock()
		pendingSpaceInvites.Lock()
		pendingSpaceInvites.reader = prevReader
		pendingSpaceInvites.Unlock()
	})
	for moduleID, participant := range participants {
		RegisterSpaceDataCleanupParticipant(moduleID, participant)
	}
}

type deleteFixture struct {
	db          dal.DB
	contactus   *fakeCleanupParticipant
	module      *fakeCleanupParticipant
	space       dbo4spaceus.SpaceEntry
	extraWrites []dalrecord.Record
}

type deleteFixtureOption func(f *deleteFixture)

func newDeleteSpaceFixture(t *testing.T, options ...deleteFixtureOption) *deleteFixture {
	t.Helper()
	f := &deleteFixture{
		contactus: new(fakeCleanupParticipant),
		module:    new(fakeCleanupParticipant),
	}
	data := newValidSpaceDbo([]string{delOwnerID})
	data.Type = coretypes.SpaceTypeGroup
	data.Title = "Delete me"
	data.Modules = []string{string(delModuleID)}
	f.space = dbo4spaceus.NewSpaceEntryWithDbo(delSpaceID, data)
	for _, option := range options {
		option(f)
	}
	withDeleteSpaceRegistry(t, facade4invitus.NewSpaceInvites(), map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant{
		const4contactus.ExtensionID: f.contactus,
		delModuleID:                 f.module,
	})

	personal := newValidSpaceDbo([]string{delOwnerID})
	personal.Type = coretypes.SpaceTypePersonal
	personalSpace := dbo4spaceus.NewSpaceEntryWithDbo(delPersonalID, personal)

	owner := newUserForRename(delOwnerID, f.space, const4contactus.SpaceMemberRoleOwner)
	owner.Data.SetSpaceBrief(delPersonalID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    personal.SpaceBrief,
		UserContactID: delOwnerID + "-contact",
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	})
	owner.Data.DefaultSpaceID = string(delSpaceID)

	records := []dalrecord.Record{
		f.space.Record,
		personalSpace.Record,
		owner.Record,
		newExtRecord(delSpaceID, const4contactus.ExtensionID),
		newExtRecord(delSpaceID, delModuleID),
		newReservationRecord(t, delSpaceID, "reservation-1"),
	}
	f.db = sneatcoretesting.NewMemoryDB()
	insertRenameFixtures(t, f.db, append(records, f.extraWrites...)...)
	return f
}

func newExtRecord(spaceID coretypes.SpaceID, moduleID coretypes.ExtID) dalrecord.Record {
	return dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(spaceID, moduleID), &map[string]any{"module": string(moduleID)})
}

func newReservationRecord(t *testing.T, spaceID coretypes.SpaceID, id string) dalrecord.Record {
	t.Helper()
	issued := time.Now().UTC().Truncate(time.Microsecond)
	entry := dbo4spaceus.NewCapabilityReservationEntry(spaceID, id)
	*entry.Data = dbo4spaceus.CapabilityReservationDbo{
		EvidenceID: "e-" + id, GrantID: "g-" + id, CommandDigest: id, BindingDigest: "b-" + id,
		Capability: string(delModuleID), Purpose: "p", Stage: "s", ActorID: delOwnerID,
		IssuedAt: issued, ExpiresAt: issued.Add(2 * time.Minute), TTLNanoseconds: int64(2 * time.Minute), SpaceRevision: 1,
	}
	require.NoError(t, entry.Data.Validate())
	return entry.Record
}

func (f *deleteFixture) ctx(actorID string) facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), f.db), actorID)
}

func (f *deleteFixture) exists(t *testing.T, key *dalrecord.Key) bool {
	t.Helper()
	rec := dalrecord.NewRecordWithData(key, &map[string]any{})
	err := f.db.Get(context.Background(), rec)
	if dalrecord.IsNotFound(err) {
		return false
	}
	require.NoError(t, err)
	return rec.Exists()
}

func (f *deleteFixture) owner(t *testing.T) dbo4userus.UserEntry {
	t.Helper()
	owner := dbo4userus.NewUserEntry(delOwnerID)
	require.NoError(t, f.db.Get(context.Background(), owner.Record))
	return owner
}

// requireUntouched proves a refused or failed deletion committed nothing.
func (f *deleteFixture) requireUntouched(t *testing.T) {
	t.Helper()
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceKey(delSpaceID)), "space record")
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, const4contactus.ExtensionID)), "contactus ext record")
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, delModuleID)), "module ext record")
	assert.True(t, f.exists(t, dbo4spaceus.NewCapabilityReservationEntry(delSpaceID, "reservation-1").Key), "reservation")
	owner := f.owner(t)
	assert.NotNil(t, owner.Data.Spaces[string(delSpaceID)])
	assert.Contains(t, owner.Data.SpaceIDs, string(delSpaceID))
	assert.Equal(t, string(delSpaceID), owner.Data.DefaultSpaceID)
}

func deleteRequest() dto4spaceus.SpaceRequest {
	return dto4spaceus.SpaceRequest{SpaceID: delSpaceID}
}

func TestDeleteSpace_HappyPath(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))

	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceKey(delSpaceID)), "space record deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, const4contactus.ExtensionID)), "contactus ext deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, delModuleID)), "module ext deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewCapabilityReservationEntry(delSpaceID, "reservation-1").Key), "reservation deleted")
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceKey(delPersonalID)), "other spaces stay")

	owner := f.owner(t)
	assert.NotContains(t, owner.Data.Spaces, string(delSpaceID))
	assert.Equal(t, []string{string(delPersonalID)}, owner.Data.SpaceIDs)
	assert.Empty(t, owner.Data.DefaultSpaceID)
	require.NoError(t, owner.Data.Validate())

	want := []contract4spaceus.SpaceDataCleanupRequest{{SpaceID: delSpaceID, ModuleID: const4contactus.ExtensionID, ActorUserID: delOwnerID}}
	assert.Equal(t, want, f.contactus.prepared)
	assert.Equal(t, []coretypes.ExtID{delModuleID}, f.module.deletedModule)
}

func TestDeleteSpace_KeepsOtherDefaultSpaceAndNoReservations(t *testing.T) {
	f := newDeleteSpaceFixture(t, func(f *deleteFixture) { f.space.Data.Modules = nil })
	owner := f.owner(t)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Update(ctx, owner.Key, []update.Update{update.ByFieldName("defaultSpaceRef", string(delPersonalID))}); err != nil {
			return err
		}
		return tx.Delete(ctx, dbo4spaceus.NewCapabilityReservationEntry(delSpaceID, "reservation-1").Key)
	}))
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))
	assert.Equal(t, string(delPersonalID), f.owner(t).Data.DefaultSpaceID)
	assert.Empty(t, f.module.prepared, "a module not in Space.Modules is not asked")
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, delModuleID)))
}

func TestDeleteSpace_Refusals(t *testing.T) {
	member := func(f *deleteFixture) {
		f.space.Data.UserIDs = append(f.space.Data.UserIDs, delMemberID)
		m := newUserForRename(delMemberID, f.space, const4contactus.SpaceMemberRoleOwner)
		f.extraWrites = append(f.extraWrites, m.Record)
	}
	for _, tc := range []struct {
		name    string
		actorID string
		spaceID coretypes.SpaceID
		option  deleteFixtureOption
		want    *DeleteSpaceRefusal
		class   error
	}{
		{name: "space_not_found", spaceID: "nospace", want: ErrDeleteSpaceSpaceNotFound, class: facade.ErrBadRequest},
		{name: "non_member_without_user", actorID: "stranger", want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "member_not_owner", actorID: delMemberID, option: func(f *deleteFixture) {
			f.space.Data.UserIDs = append(f.space.Data.UserIDs, delMemberID)
			f.extraWrites = append(f.extraWrites, newUserForRename(delMemberID, f.space, const4contactus.SpaceMemberRoleMember).Record)
		}, want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "user_without_brief", actorID: delMemberID, option: func(f *deleteFixture) {
			f.space.Data.UserIDs = append(f.space.Data.UserIDs, delMemberID)
			other := dbo4spaceus.NewSpaceEntryWithDbo(delPersonalID, f.space.Data)
			f.extraWrites = append(f.extraWrites, newUserForRename(delMemberID, other, const4contactus.SpaceMemberRoleOwner).Record)
		}, want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "family_space", option: func(f *deleteFixture) { f.space.Data.Type = coretypes.SpaceTypeFamily }, want: ErrDeleteSpaceNotGroup},
		{name: "company_space", option: func(f *deleteFixture) {
			f.space.Data.Type = coretypes.SpaceTypeCompany
		}, want: ErrDeleteSpaceNotGroup},
		{name: "other_users", option: member, want: ErrDeleteSpaceOtherUsers},
		{name: "public_slug", option: func(f *deleteFixture) {
			f.space.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Slug: "my-club"}
		}, want: ErrDeleteSpacePublicSlug},
		{name: "module_without_cleanup", option: func(f *deleteFixture) {
			f.space.Data.Modules = append(f.space.Data.Modules, "unknownmod")
		}, want: ErrDeleteSpaceNoCleanup},
		{name: "child_space", option: func(f *deleteFixture) {
			child := newValidSpaceDbo([]string{delOwnerID})
			child.Type = coretypes.SpaceTypeGroup
			child.ParentSpaceID = string(delSpaceID)
			f.extraWrites = append(f.extraWrites, dbo4spaceus.NewSpaceEntryWithDbo("childspace", child).Record)
		}, want: ErrDeleteSpaceChildSpaces},
		{name: "pending_invite", option: func(f *deleteFixture) {
			f.extraWrites = append(f.extraWrites, pendingInviteRecord("inv1", dbo4invitus.InviteStatusSent))
		}, want: ErrDeleteSpacePendingInvites},
		{name: "contactus_data_remains", option: func(f *deleteFixture) { f.contactus.notEmpty = true }, want: ErrDeleteSpaceModuleData},
		{name: "nil_cleanup", option: func(f *deleteFixture) { f.module.nilCleanup = true }, want: ErrDeleteSpaceModuleData},
		{name: "too_many_reservations", option: func(f *deleteFixture) {
			for i := range MaxCapabilityReservationsDeletedWithSpace {
				f.extraWrites = append(f.extraWrites, newReservationRecord(t, delSpaceID, fmt.Sprintf("bulk-%03d", i)))
			}
		}, want: ErrDeleteSpaceTooManyCoreRecords},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var options []deleteFixtureOption
			if tc.option != nil {
				options = append(options, tc.option)
			}
			f := newDeleteSpaceFixture(t, options...)
			actorID, spaceID := tc.actorID, tc.spaceID
			if actorID == "" {
				actorID = delOwnerID
			}
			if spaceID == "" {
				spaceID = delSpaceID
			}
			err := DeleteSpace(f.ctx(actorID), dto4spaceus.SpaceRequest{SpaceID: spaceID})
			require.ErrorIs(t, err, tc.want)
			class := tc.class
			if class == nil {
				class = facade.ErrBadRequest
			}
			require.ErrorIs(t, err, class)
			var refusal *DeleteSpaceRefusal
			require.ErrorAs(t, err, &refusal)
			assert.Contains(t, err.Error(), tc.want.Code)
			assert.NotEmpty(t, refusal.Detail)
			f.requireUntouched(t)
			assert.Empty(t, f.contactus.deletedModule)
			assert.Empty(t, f.module.deletedModule)
		})
	}
}

func pendingInviteRecord(id string, status dbo4invitus.InviteStatus) dalrecord.Record {
	invite := facade4invitus.NewInviteEntryWithDbo(id, &dbo4invitus.InviteDbo{
		Status: status, Pin: "1234", SpaceID: delSpaceID, FromUserID: delOwnerID, Address: "m@example.com", Roles: []string{"contributor"},
		CreatedAt: time.Now(),
		Created:   dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
	})
	invite.Data.Type = dbo4invitus.InviteTypeMass
	invite.Data.Channel = "email"
	invite.Data.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: delOwnerID, ContactID: "c", Title: "Owner"}}
	return invite.Record
}

func TestDeleteSpace_NonPendingInvitesDoNotBlock(t *testing.T) {
	f := newDeleteSpaceFixture(t, func(f *deleteFixture) {
		f.extraWrites = append(f.extraWrites,
			pendingInviteRecord("accepted", dbo4invitus.InviteStatusAccepted),
			pendingInviteRecord("revoked", dbo4invitus.InviteStatusRevoked))
	})
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))
	assert.True(t, f.exists(t, facade4invitus.NewInviteKey("revoked")), "invite records are kept as audit trail")
}

func TestDeleteSpace_NoInvitesReader(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	pendingSpaceInvites.Lock()
	pendingSpaceInvites.reader = nil
	pendingSpaceInvites.Unlock()
	err := DeleteSpace(f.ctx(delOwnerID), deleteRequest())
	require.ErrorIs(t, err, ErrDeleteSpaceInvitesUnverified)
	f.requireUntouched(t)
}

func TestDeleteSpace_InvalidRequest(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	require.Error(t, DeleteSpace(f.ctx(delOwnerID), dto4spaceus.SpaceRequest{}))
}

type failingInvitesReader struct{}

func (failingInvitesReader) HasPendingSpaceInvitesInSession(context.Context, dal.ReadSession, coretypes.SpaceID) (bool, error) {
	return false, errInjected
}

// faultyDeleteDB injects failures into the read-write transactions it runs.
type faultyDeleteDB struct {
	dal.DB
	failMulti       bool
	failQueryNumber int // fail the N-th query (1-based)
	failUpdate      bool
	failDelete      bool
	failDeleteMulti bool
}

var errInjected = errors.New("injected fault")

func (db *faultyDeleteDB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &faultyDeleteTx{ReadwriteTransaction: tx, db: db})
	}, options...)
}

type faultyDeleteTx struct {
	dal.ReadwriteTransaction
	db      *faultyDeleteDB
	queries int
}

func (tx *faultyDeleteTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if tx.db.failMulti {
		return errInjected
	}
	return tx.ReadwriteTransaction.GetMulti(ctx, records)
}

func (tx *faultyDeleteTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	tx.queries++
	if tx.db.failQueryNumber == tx.queries {
		return nil, errInjected
	}
	return tx.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func (tx *faultyDeleteTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if tx.db.failUpdate {
		return errInjected
	}
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (tx *faultyDeleteTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	if tx.db.failDelete && key.Collection() == dbo4spaceus.SpacesCollection {
		return errInjected
	}
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx *faultyDeleteTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	if tx.db.failDeleteMulti {
		return errInjected
	}
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func TestDeleteSpace_TransactionFaultsRollBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fault  faultyDeleteDB
		option deleteFixtureOption
	}{
		{name: "records_read", fault: faultyDeleteDB{failMulti: true}},
		{name: "child_spaces_query", fault: faultyDeleteDB{failQueryNumber: 1}},
		{name: "invites_query", fault: faultyDeleteDB{failQueryNumber: 2}},
		{name: "reservations_query", fault: faultyDeleteDB{failQueryNumber: 5}},
		{name: "invites_reader"},
		{name: "participant_prepare", option: func(f *deleteFixture) { f.contactus.prepareErr = errInjected }},
		{name: "participant_delete_after_first_write", option: func(f *deleteFixture) { f.module.deleteErr = errInjected }},
		{name: "reservations_delete", fault: faultyDeleteDB{failDeleteMulti: true}},
		{name: "user_update", fault: faultyDeleteDB{failUpdate: true}},
		{name: "space_delete", fault: faultyDeleteDB{failDelete: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var options []deleteFixtureOption
			if tc.option != nil {
				options = append(options, tc.option)
			}
			f := newDeleteSpaceFixture(t, options...)
			if tc.name == "invites_reader" {
				RegisterPendingSpaceInvitesReader(failingInvitesReader{})
			}
			fault := tc.fault
			fault.DB = f.db
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), &fault), delOwnerID)
			err := DeleteSpace(ctx, deleteRequest())
			require.ErrorIs(t, err, errInjected)
			var refusal *DeleteSpaceRefusal
			assert.False(t, errors.As(err, &refusal), "a fault is not a refusal")
			f.requireUntouched(t)
		})
	}
}

func TestDeleteSpaceRefusal(t *testing.T) {
	err := refuseDeleteSpace(ErrDeleteSpaceOtherUsers, "x=%d", 1)
	assert.Equal(t, DeleteSpaceCodeOtherUsers+": x=1", err.Error())
	assert.Equal(t, DeleteSpaceCodeNotOwner, ErrDeleteSpaceNotOwner.Error())
	assert.ErrorIs(t, err, ErrDeleteSpaceOtherUsers)
	assert.NotErrorIs(t, err, ErrDeleteSpaceNotGroup)
	assert.NotErrorIs(t, err, errInjected)
	assert.NotErrorIs(t, err, facade.ErrForbidden)
}

func TestRegisterSpaceDataCleanupParticipantPanics(t *testing.T) {
	assert.Panics(t, func() { RegisterSpaceDataCleanupParticipant("", new(fakeCleanupParticipant)) })
	assert.Panics(t, func() { RegisterSpaceDataCleanupParticipant("m", nil) })
	assert.Panics(t, func() { RegisterPendingSpaceInvitesReader(nil) })
}
