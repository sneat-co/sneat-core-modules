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
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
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
	// delModuleID stores data in the Space (an ext record) but is NOT listed
	// in Space.Modules: it is discovered from the data.
	delModuleID coretypes.ExtID = "datatug"
)

// fakeCleanupParticipant's prepared plan deletes its module's ext record.
type fakeCleanupParticipant struct {
	notEmpty       bool
	nilCleanup     bool
	readsOnDelete  bool
	prepareErr     error
	deleteErr      error
	prepared       []contract4spaceus.SpaceDataCleanupRequest
	deletedModules []coretypes.ExtID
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
	key := dbo4spaceus.NewSpaceModuleKey(c.request.SpaceID, c.request.ModuleID)
	if c.participant.readsOnDelete { // a misbehaving participant
		if err := tx.Get(ctx, dalrecord.NewRecordWithData(key, &map[string]any{})); err != nil {
			return err
		}
	}
	c.participant.deletedModules = append(c.participant.deletedModules, c.request.ModuleID)
	return tx.Delete(ctx, key)
}

// withDeleteSpaceRegistry replaces the space-data registry for one test.
func withDeleteSpaceRegistry(t *testing.T) {
	t.Helper()
	spaceDataRegistry.Lock()
	prevParticipants, prevRequired := spaceDataRegistry.participants, spaceDataRegistry.required
	prevDeclared, prevReader := spaceDataRegistry.hostDeclared, spaceDataRegistry.invitesReader
	spaceDataRegistry.participants = make(map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant)
	spaceDataRegistry.required = make(map[coretypes.ExtID]bool)
	spaceDataRegistry.hostDeclared = false
	spaceDataRegistry.invitesReader = nil
	spaceDataRegistry.Unlock()
	t.Cleanup(func() {
		spaceDataRegistry.Lock()
		defer spaceDataRegistry.Unlock()
		spaceDataRegistry.participants, spaceDataRegistry.required = prevParticipants, prevRequired
		spaceDataRegistry.hostDeclared, spaceDataRegistry.invitesReader = prevDeclared, prevReader
	})
}

type deleteFixture struct {
	db          dal.DB
	contactus   *fakeCleanupParticipant
	module      *fakeCleanupParticipant
	space       dbo4spaceus.SpaceEntry
	owner       dbo4userus.UserEntry
	extraWrites []dalrecord.Record
	// skipHostDeclaration leaves the host extensions undeclared.
	skipHostDeclaration bool
}

type deleteFixtureOption func(f *deleteFixture)

func newDeleteSpaceFixture(t *testing.T, options ...deleteFixtureOption) *deleteFixture {
	t.Helper()
	withDeleteSpaceRegistry(t)
	f := &deleteFixture{
		contactus: new(fakeCleanupParticipant),
		module:    new(fakeCleanupParticipant),
	}
	data := newValidSpaceDbo([]string{delOwnerID})
	data.Type = coretypes.SpaceTypeGroup
	data.Title = "Delete me"
	f.space = dbo4spaceus.NewSpaceEntryWithDbo(delSpaceID, data)

	personal := newValidSpaceDbo([]string{delOwnerID})
	personal.Type = coretypes.SpaceTypePersonal
	personalSpace := dbo4spaceus.NewSpaceEntryWithDbo(delPersonalID, personal)

	f.owner = newUserForRename(delOwnerID, f.space, const4contactus.SpaceMemberRoleOwner)
	f.owner.Data.SetSpaceBrief(delPersonalID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    personal.SpaceBrief,
		UserContactID: delOwnerID + "-contact",
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	})
	f.owner.Data.DefaultSpaceID = string(delSpaceID)

	for _, option := range options {
		option(f)
	}

	RegisterPendingSpaceInvitesReader(facade4invitus.NewSpaceInvites())
	RegisterSpaceDataCleanupParticipant(const4contactus.ExtensionID, f.contactus)
	RegisterSpaceDataCleanupParticipant(delModuleID, f.module)
	if !f.skipHostDeclaration {
		DeclareHostExtensions(extension.NewExtension(const4contactus.ExtensionID))
	}

	records := []dalrecord.Record{
		f.space.Record,
		personalSpace.Record,
		f.owner.Record,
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

func (f *deleteFixture) reloadOwner(t *testing.T) dbo4userus.UserEntry {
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
	owner := f.reloadOwner(t)
	assert.NotNil(t, owner.Data.Spaces[string(delSpaceID)])
	assert.Contains(t, owner.Data.SpaceIDs, string(delSpaceID))
	assert.Equal(t, string(delSpaceID), owner.Data.DefaultSpaceID)
}

func deleteRequest() dto4spaceus.SpaceRequest {
	return dto4spaceus.SpaceRequest{SpaceID: delSpaceID}
}

func (f *deleteFixture) requireDeleted(t *testing.T) {
	t.Helper()
	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceKey(delSpaceID)), "space record deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, const4contactus.ExtensionID)), "contactus ext deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewSpaceModuleKey(delSpaceID, delModuleID)), "module ext deleted")
	assert.False(t, f.exists(t, dbo4spaceus.NewCapabilityReservationEntry(delSpaceID, "reservation-1").Key), "reservation deleted")
	assert.True(t, f.exists(t, dbo4spaceus.NewSpaceKey(delPersonalID)), "other spaces stay")
	owner := f.reloadOwner(t)
	assert.NotContains(t, owner.Data.Spaces, string(delSpaceID))
	assert.Equal(t, []string{string(delPersonalID)}, owner.Data.SpaceIDs)
	assert.Empty(t, owner.Data.DefaultSpaceID)
	require.NoError(t, owner.Data.Validate())
}

func TestDeleteSpace_HappyPath(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))
	f.requireDeleted(t)

	want := []contract4spaceus.SpaceDataCleanupRequest{{SpaceID: delSpaceID, ModuleID: const4contactus.ExtensionID, ActorUserID: delOwnerID}}
	assert.Equal(t, want, f.contactus.prepared)
	assert.Equal(t, []coretypes.ExtID{delModuleID}, f.module.deletedModules,
		"a module found in spaces/{id}/ext is asked although it is not in Space.Modules")
}

func TestDeleteSpace_GatedWritePolicy(t *testing.T) {
	gate := "test.gated.delete"

	t.Run("gated space without authorizer refuses delete", func(t *testing.T) {
		f := newDeleteSpaceFixture(t)
		space := dbo4spaceus.NewSpaceEntry(delSpaceID)
		require.NoError(t, f.db.Get(context.Background(), space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, space.Record)
		}))

		ctx := facade.NewContextWithUserID(
			facade.WithSneatDB(contract4spaceus.WithOptedInGate(context.Background(), gate, nil), f.db),
			delOwnerID,
		)
		err := DeleteSpace(ctx, deleteRequest())
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
		f.requireUntouched(t)
	})

	t.Run("gated space with authorizer allowing delete succeeds", func(t *testing.T) {
		f := newDeleteSpaceFixture(t)
		space := dbo4spaceus.NewSpaceEntry(delSpaceID)
		require.NoError(t, f.db.Get(context.Background(), space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, space.Record)
		}))

		authorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionDeleteSpace {
				return nil
			}
			return contract4spaceus.ErrGatedWriteDenied
		})

		ctx := facade.NewContextWithUserID(
			facade.WithSneatDB(contract4spaceus.WithOptedInGate(context.Background(), gate, authorizer), f.db),
			delOwnerID,
		)
		require.NoError(t, DeleteSpace(ctx, deleteRequest()))
		f.requireDeleted(t)
	})
}

// readsBeforeWritesDB enforces Firestore's rule the memory DAL does not:
// once a transaction has written, any further read fails.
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

func (tx *readsBeforeWritesTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx *readsBeforeWritesTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	tx.wrote = true
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

func (f *deleteFixture) guardedCtx() facade.ContextWithUser {
	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), readsBeforeWritesDB{DB: f.db}), delOwnerID)
}

func TestDeleteSpace_AllReadsBeforeWrites(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	require.NoError(t, DeleteSpace(f.guardedCtx(), deleteRequest()))
	f.requireDeleted(t)
}

func TestDeleteSpace_ReadsBeforeWritesGuardCatchesParticipant(t *testing.T) {
	f := newDeleteSpaceFixture(t, func(f *deleteFixture) { f.module.readsOnDelete = true })
	err := DeleteSpace(f.guardedCtx(), deleteRequest())
	require.ErrorIs(t, err, errReadAfterWrite)
	f.requireUntouched(t)

	// The guard's query and multi-get paths refuse after a write too.
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		guarded := &readsBeforeWritesTx{ReadwriteTransaction: tx, wrote: true}
		require.ErrorIs(t, guarded.GetMulti(ctx, nil), errReadAfterWrite)
		_, qErr := guarded.ExecuteQueryToRecordsReader(ctx, nil)
		require.ErrorIs(t, qErr, errReadAfterWrite)
		return nil
	}))
}

func TestDeleteSpace_KeepsOtherDefaultSpaceAndNoReservations(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Update(ctx, f.owner.Key, []update.Update{update.ByFieldName("defaultSpaceRef", string(delPersonalID))}); err != nil {
			return err
		}
		return tx.Delete(ctx, dbo4spaceus.NewCapabilityReservationEntry(delSpaceID, "reservation-1").Key)
	}))
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))
	assert.Equal(t, string(delPersonalID), f.reloadOwner(t).Data.DefaultSpaceID)
}

func TestDeleteSpace_Refusals(t *testing.T) {
	addMember := func(role string) deleteFixtureOption {
		return func(f *deleteFixture) {
			f.space.Data.UserIDs = append(f.space.Data.UserIDs, delMemberID)
			f.extraWrites = append(f.extraWrites, newUserForRename(delMemberID, f.space, role).Record)
		}
	}
	for _, tc := range []struct {
		name    string
		actorID string
		spaceID coretypes.SpaceID
		option  deleteFixtureOption
		want    *DeleteSpaceRefusal
		class   error
	}{
		// N6: a missing Space is indistinguishable from a Space the caller does not own.
		{name: "missing_space", spaceID: "nospace", want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "non_member_without_user", actorID: "stranger", want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "member_not_owner", actorID: delMemberID, option: addMember(const4contactus.SpaceMemberRoleMember), want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "merged_owner", option: func(f *deleteFixture) { f.owner.Data.MergedIntoUserID = "survivor" }, want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "inactive_owner", option: func(f *deleteFixture) { f.owner.Data.Status = dbmodels.StatusArchived }, want: ErrDeleteSpaceNotOwner, class: facade.ErrForbidden},
		{name: "family_space", option: func(f *deleteFixture) { f.space.Data.Type = coretypes.SpaceTypeFamily }, want: ErrDeleteSpaceNotGroup},
		{name: "company_space", option: func(f *deleteFixture) { f.space.Data.Type = coretypes.SpaceTypeCompany }, want: ErrDeleteSpaceNotGroup},
		{name: "other_users", option: addMember(const4contactus.SpaceMemberRoleOwner), want: ErrDeleteSpaceOtherUsers},
		{name: "public_slug", option: func(f *deleteFixture) {
			f.space.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Slug: "my-club"}
		}, want: ErrDeleteSpacePublicSlug},
		{name: "host_extensions_undeclared", option: func(f *deleteFixture) { f.skipHostDeclaration = true }, want: ErrDeleteSpaceHostUndeclared},
		{name: "host_module_without_cleanup", option: func(f *deleteFixture) {
			// A module whose data might sit under a phantom ext parent, required
			// by the host before it declares (single-shot) its extensions.
			RequireSpaceDataCleanup("listus")
		}, want: ErrDeleteSpaceNoCleanup},
		{name: "ext_data_of_unregistered_module", option: func(f *deleteFixture) {
			// Data under an ext ID that is neither in Space.Modules nor declared.
			f.extraWrites = append(f.extraWrites, newExtRecord(delSpaceID, "assetus"))
		}, want: ErrDeleteSpaceNoCleanup},
		{name: "listed_module_without_cleanup", option: func(f *deleteFixture) {
			f.space.Data.Modules = []string{"unknownmod"}
		}, want: ErrDeleteSpaceNoCleanup},
		{name: "too_many_ext_records", option: func(f *deleteFixture) {
			for i := range MaxExtRecordsScannedOnSpaceDelete {
				id := coretypes.ExtID(fmt.Sprintf("bulk%03d", i))
				f.extraWrites = append(f.extraWrites, newExtRecord(delSpaceID, id))
			}
		}, want: ErrDeleteSpaceTooManyCoreRecords},
		{name: "child_space", option: func(f *deleteFixture) {
			child := newValidSpaceDbo([]string{delOwnerID})
			child.Type = coretypes.SpaceTypeGroup
			child.ParentSpaceID = string(delSpaceID)
			f.extraWrites = append(f.extraWrites, dbo4spaceus.NewSpaceEntryWithDbo("childspace", child).Record)
		}, want: ErrDeleteSpaceChildSpaces},
		{name: "pending_invite", option: func(f *deleteFixture) {
			f.extraWrites = append(f.extraWrites, inviteRecord("inv1", dbo4invitus.InviteStatusSent))
		}, want: ErrDeleteSpacePendingInvites},
		{name: "legacy_active_invite", option: func(f *deleteFixture) {
			f.extraWrites = append(f.extraWrites, legacyInviteRecord("inv-active", "active"))
		}, want: ErrDeleteSpacePendingInvites},
		{name: "legacy_empty_status_invite", option: func(f *deleteFixture) {
			f.extraWrites = append(f.extraWrites, legacyInviteRecord("inv-empty", ""))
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
			assert.Empty(t, f.contactus.deletedModules)
			assert.Empty(t, f.module.deletedModules)
		})
	}
}

func TestDeleteSpace_NotOwnerDetailIsTheSameForMissingSpace(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	missing := DeleteSpace(f.ctx(delOwnerID), dto4spaceus.SpaceRequest{SpaceID: "nospace"})
	foreign := DeleteSpace(f.ctx("stranger"), deleteRequest())
	require.Error(t, missing)
	assert.Equal(t, missing.Error(), foreign.Error())
}

func inviteRecord(id string, status dbo4invitus.InviteStatus) dalrecord.Record {
	invite := facade4invitus.NewInviteEntryWithDbo(id, inviteDbo(id, status))
	return invite.Record
}

func inviteDbo(id string, status dbo4invitus.InviteStatus) *dbo4invitus.InviteDbo {
	dbo := &dbo4invitus.InviteDbo{
		Status: status, Pin: "1234", SpaceID: delSpaceID, FromUserID: delOwnerID, Address: "m@example.com",
		Roles:     []string{"contributor"},
		CreatedAt: time.Now(),
		Created:   dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
	}
	dbo.Type = dbo4invitus.InviteTypeMass
	dbo.Channel = "email"
	dbo.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: delOwnerID, ContactID: "c", Title: "Owner"}}
	return dbo
}

// legacyInviteDbo stores an invite the way an older version did: today's
// InviteDbo.Validate refuses its "active" or empty status.
type legacyInviteDbo struct {
	dbo4invitus.InviteDbo
}

func (legacyInviteDbo) Validate() error { return nil }

func legacyInviteRecord(id string, status dbo4invitus.InviteStatus) dalrecord.Record {
	return dalrecord.NewRecordWithData(facade4invitus.NewInviteKey(id), &legacyInviteDbo{InviteDbo: *inviteDbo(id, status)})
}

func TestDeleteSpace_NonPendingInvitesDoNotBlock(t *testing.T) {
	f := newDeleteSpaceFixture(t, func(f *deleteFixture) {
		f.extraWrites = append(f.extraWrites,
			inviteRecord("accepted", dbo4invitus.InviteStatusAccepted),
			inviteRecord("revoked", dbo4invitus.InviteStatusRevoked))
	})
	require.NoError(t, DeleteSpace(f.ctx(delOwnerID), deleteRequest()))
	assert.True(t, f.exists(t, facade4invitus.NewInviteKey("revoked")), "invite records are kept as audit trail")
}

func TestDeleteSpace_NoInvitesReader(t *testing.T) {
	f := newDeleteSpaceFixture(t)
	spaceDataRegistry.Lock()
	spaceDataRegistry.invitesReader = nil
	spaceDataRegistry.Unlock()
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
	// Query order: ext scan (1), child spaces (2), one invites query per
	// pending-like status (3-7), capability reservations (8).
	for _, tc := range []struct {
		name          string
		fault         faultyDeleteDB
		option        deleteFixtureOption
		failingReader bool
	}{
		{name: "records_read", fault: faultyDeleteDB{failMulti: true}},
		{name: "ext_scan_query", fault: faultyDeleteDB{failQueryNumber: 1}},
		{name: "child_spaces_query", fault: faultyDeleteDB{failQueryNumber: 2}},
		{name: "invites_query", fault: faultyDeleteDB{failQueryNumber: 3}},
		{name: "reservations_query", fault: faultyDeleteDB{failQueryNumber: 4}},
		{name: "invites_reader", failingReader: true},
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
			if tc.failingReader {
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

func TestSpaceDataRegistryPanics(t *testing.T) {
	withDeleteSpaceRegistry(t)
	assert.Panics(t, func() { RegisterSpaceDataCleanupParticipant("", new(fakeCleanupParticipant)) })
	assert.Panics(t, func() { RegisterSpaceDataCleanupParticipant("m", nil) })
	assert.Panics(t, func() { RegisterPendingSpaceInvitesReader(nil) })
	assert.Panics(t, func() { RequireSpaceDataCleanup("") })
	assert.Panics(t, func() { DeclareHostExtensions(nil) })
	DeclareHostExtensions()
	assert.PanicsWithValue(t, "DeclareHostExtensions: host extensions are already declared", func() {
		DeclareHostExtensions()
	}, "a second declaration must never widen or reopen deletion")
}
