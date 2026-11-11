package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

// fakeContactSession is a minimal ContactSession test double. Only the
// methods exercised by the "personal space does not support invites" early
// return in createOrReuseInviteToContact are meaningfully implemented; the
// rest panic because the tests here never reach them.
type fakeContactSession struct {
	space dbo4spaceus.SpaceEntry
	// contacts is the space module's briefs map. It is the DATA the production
	// lookup reads: facade4invitus resolves a user to a contact by ranging this
	// map itself (contactBriefByUserID), so a double must populate it rather
	// than stub out the lookup.
	contacts map[string]*briefs4contactus.ContactBrief
}

func (f *fakeContactSession) Space() dbo4spaceus.SpaceEntry { return f.space }
func (f *fakeContactSession) GetRecords(_ context.Context, _ dal.ReadSession, _ ...record.Record) error {
	return nil
}
func (f *fakeContactSession) Contacts() map[string]*briefs4contactus.ContactBrief {
	return f.contacts
}

// GetContactBriefByUserID models the REAL interface implementation
// (sneat-ext-contracts/contactus@v0.12.4
// contactusmodels/briefs4contactus/with_contact_briefs.go:57-63): it ranges a
// Go map and returns the first match, so with two briefs bound to one userID
// the answer is map-iteration-random. Production no longer routes authority
// decisions through it -- see contactBriefByUserID -- but the interface still
// carries it, so the double still models it faithfully.
func (f *fakeContactSession) GetContactBriefByUserID(userID string) (string, *briefs4contactus.ContactBrief) {
	for id, brief := range f.contacts {
		if brief != nil && brief.UserID == userID {
			return id, brief
		}
	}
	return "", nil
}
func (f *fakeContactSession) AddContact(string, *briefs4contactus.ContactBrief) {
	panic("not implemented")
}
func (f *fakeContactSession) AddSpaceModuleUserID(string) []update.Update { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleUserIDs() []string                { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleRecordExists() bool               { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleKey() *record.Key                 { panic("not implemented") }
func (f *fakeContactSession) SpaceModuleRecordError() error               { panic("not implemented") }
func (f *fakeContactSession) AppendSpaceModuleUpdates(...update.Update)   { panic("not implemented") }
func (f *fakeContactSession) AppendSpaceUpdates(...update.Update)         { panic("not implemented") }
func (f *fakeContactSession) NewMemberContact(string) MemberContact       { panic("not implemented") }
func (f *fakeContactSession) LoadMemberContact(context.Context, dal.ReadSession, string) (MemberContact, error) {
	panic("not implemented")
}
func (f *fakeContactSession) Contact() MemberContact { panic("not implemented") }
func (f *fakeContactSession) GetContactInviteBriefByChannelAndInviterUserID(dbo4invitus.InviteChannel, string) string {
	panic("not implemented")
}
func (f *fakeContactSession) AppendContactDeleteInviteBrief(string) { panic("not implemented") }
func (f *fakeContactSession) AppendContactAddInviteBrief(string, string, dbo4invitus.InviteChannel, time.Time) {
	panic("not implemented")
}

// fakeContactusAccessWithSpaceType runs RunContactTx against a session whose
// space carries the given (possibly legacy) stored type; the other
// ContactusAccess methods are unused by these tests.
type fakeContactusAccessWithSpaceType struct {
	spaceType coretypes.SpaceType
}

func (f *fakeContactusAccessWithSpaceType) RunSpaceContactsTx(
	facade.ContextWithUser, dto4spaceus.SpaceRequest,
	func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented")
}

func (f *fakeContactusAccessWithSpaceType) RunReadonlySpaceContactsTx(
	context.Context, facade.UserContext, dto4spaceus.SpaceRequest,
	func(context.Context, dal.ReadTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented")
}

func (f *fakeContactusAccessWithSpaceType) RunContactTx(
	ctx facade.ContextWithUser,
	request ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	space := dbo4spaceus.NewSpaceEntryWithDbo(request.SpaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   f.spaceType,
			Status: dbmodels.StatusActive,
		},
	})
	return worker(ctx, nil, &fakeContactSession{space: space})
}

func (f *fakeContactusAccessWithSpaceType) GetSpaceMemberContactBrief(
	context.Context, dal.ReadSession, coretypes.SpaceID, string,
) (*briefs4contactus.ContactBrief, error) {
	panic("not implemented")
}

// A space record stored before the "private" -> "personal" rename (see
// coretypes.CanonicalSpaceType) must be refused invites exactly like a
// modern "personal" space: fixing only the crash in SpaceBrief.Validate would
// leave this raw comparison silently allowing invites into a legacy user's
// personal space.
func TestCreateOrReuseInviteToContact_RefusesLegacyPrivateSpace(t *testing.T) {
	tests := []struct {
		name      string
		spaceType coretypes.SpaceType
	}{
		{name: "legacy_private", spaceType: coretypes.SpaceType("private")},
		{name: "current_personal", spaceType: coretypes.SpaceTypePersonal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := NewService(
				sneatcoretesting.NewMemoryDB(),
				WithContactusAccess(&fakeContactusAccessWithSpaceType{spaceType: tt.spaceType}),
			)

			ctx := facade.NewContextWithUserID(context.Background(), "inviter-1")
			request := InviteContactRequest{
				ContactRequest: ContactRequest{
					SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
					ContactID:    "invitee_1",
				},
				To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
					Channel:   "link",
					ContactID: "invitee_1",
				}},
			}

			_, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
				return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
			})
			require.Error(t, err)
			require.Contains(t, err.Error(), "personal space does not support invites")
		})
	}
}

// fakeRetryingContactSession is a ContactSession double used by the
// retry-latched-closure regression test below. Unlike fakeContactSession
// above -- whose unimplemented methods deliberately panic as an
// "unreached code" guard for the single early-return path it exercises --
// this double fully implements every method the create-new AND the
// reuse-existing branches of createOrReuseInviteToContact touch, because the
// regression test drives both branches across two simulated transaction
// attempts.
type fakeRetryingContactSession struct {
	space    dbo4spaceus.SpaceEntry
	contacts map[string]*briefs4contactus.ContactBrief
	// existingInviteBriefID steers createOrReuseInviteToContact down the
	// create-new branch when empty, or the reuse-existing branch when set to
	// an invite ID a concurrent request has (supposedly) already created.
	existingInviteBriefID string
	// deletedInviteBriefs records the invite briefs the flow revoked, so a
	// test can tell "reused as-is" from "refused and replaced".
	deletedInviteBriefs []string
}

func (f *fakeRetryingContactSession) Space() dbo4spaceus.SpaceEntry { return f.space }

func (f *fakeRetryingContactSession) GetRecords(_ context.Context, _ dal.ReadSession, _ ...record.Record) error {
	return nil
}

func (f *fakeRetryingContactSession) Contacts() map[string]*briefs4contactus.ContactBrief {
	return f.contacts
}

func (f *fakeRetryingContactSession) GetContactBriefByUserID(userID string) (id string, brief *briefs4contactus.ContactBrief) {
	for cid, c := range f.contacts {
		if c.UserID == userID {
			return cid, c
		}
	}
	return "", nil
}

func (f *fakeRetryingContactSession) AddContact(string, *briefs4contactus.ContactBrief) {}
func (f *fakeRetryingContactSession) AddSpaceModuleUserID(string) []update.Update       { return nil }
func (f *fakeRetryingContactSession) SpaceModuleUserIDs() []string                      { return nil }
func (f *fakeRetryingContactSession) SpaceModuleRecordExists() bool                     { return true }
func (f *fakeRetryingContactSession) SpaceModuleKey() *record.Key                       { return nil }
func (f *fakeRetryingContactSession) SpaceModuleRecordError() error                     { return nil }
func (f *fakeRetryingContactSession) AppendSpaceModuleUpdates(...update.Update)         {}
func (f *fakeRetryingContactSession) AppendSpaceUpdates(...update.Update)               {}

func (f *fakeRetryingContactSession) NewMemberContact(string) MemberContact {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

func (f *fakeRetryingContactSession) LoadMemberContact(context.Context, dal.ReadSession, string) (MemberContact, error) {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

func (f *fakeRetryingContactSession) Contact() MemberContact {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

func (f *fakeRetryingContactSession) GetContactInviteBriefByChannelAndInviterUserID(
	dbo4invitus.InviteChannel, string,
) string {
	return f.existingInviteBriefID
}

func (f *fakeRetryingContactSession) AppendContactDeleteInviteBrief(inviteID string) {
	f.deletedInviteBriefs = append(f.deletedInviteBriefs, inviteID)
}

func (f *fakeRetryingContactSession) AppendContactAddInviteBrief(string, string, dbo4invitus.InviteChannel, time.Time) {
}

// fakeRetryingContactusAccess is a ContactusAccess double whose RunContactTx
// invokes the worker closure TWICE within a single call -- reproducing, at
// this interface boundary, what dalgo's transaction auto-retry does several
// layers below it (invitusContactusAccess.RunContactTx -> dal4contactus.
// RunContactWorker -> RunContactusSpaceWorker -> dal4spaceus.
// RunModuleSpaceWorkerWithUserCtx -> facade.RunReadwriteTransactionWithDB ->
// db.RunReadwriteTransaction), none of which reset caller-captured closure
// state between attempts.
//
// Attempt 1 runs against a session with no existing invite brief (create-new
// branch); RunContactTx then simulates the underlying transaction ABORTING ON
// COMMIT despite the worker itself returning nil (contention on the contact /
// space-module / invite records) by re-invoking the SAME worker closure a
// second time, now against a session where a concurrent request has, in the
// meantime, already created a reusable invite (reuse-existing branch).
//
// Contrast fakeContactusAccessWithSpaceType above, which calls worker()
// exactly once and never retries -- precisely why the retry-latched-closure
// bug this test guards against went uncaught by this package's existing
// tests.
type fakeRetryingContactusAccess struct {
	attempt1Tx      dal.ReadwriteTransaction
	attempt2Tx      dal.ReadwriteTransaction
	attempt1Session ContactSession
	attempt2Session ContactSession
	workerCalls     int
}

func (f *fakeRetryingContactusAccess) RunSpaceContactsTx(
	facade.ContextWithUser, dto4spaceus.SpaceRequest,
	func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

func (f *fakeRetryingContactusAccess) RunReadonlySpaceContactsTx(
	context.Context, facade.UserContext, dto4spaceus.SpaceRequest,
	func(context.Context, dal.ReadTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

func (f *fakeRetryingContactusAccess) RunContactTx(
	ctx facade.ContextWithUser,
	_ ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	f.workerCalls++
	if err := worker(ctx, f.attempt1Tx, f.attempt1Session); err != nil {
		return err
	}
	f.workerCalls++
	return worker(ctx, f.attempt2Tx, f.attempt2Session)
}

func (f *fakeRetryingContactusAccess) GetSpaceMemberContactBrief(
	context.Context, dal.ReadSession, coretypes.SpaceID, string,
) (*briefs4contactus.ContactBrief, error) {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt")
}

// TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt is a
// regression test for a retry-latched-closure bug: `created` (in
// createOrReuseInviteToContact) was declared OUTSIDE the RunContactTx worker
// closure, set true only on the create-new branch, and never reset at the
// top of the closure. dalgo retries an aborted read-write transaction by
// re-invoking the SAME closure; when that retry took the reuse-existing
// branch instead, it still inherited created == true from the dead first
// attempt, so an invite notification was sent for an invite this attempt did
// not create.
//
// It must FAIL against the pre-fix code (created leaks true across the
// simulated retry -> the notification IS sent) and PASS once the closure
// resets created = false on entry.
func TestCreateOrReuseInviteToContact_ResetsCreatedFlagPerRetryAttempt(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("space1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
		existingInviteID = "existinginvite1"
	)

	newSpace := func() dbo4spaceus.SpaceEntry {
		return dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeGroup,
				Title:  "Test space",
				Status: dbmodels.StatusActive,
			},
		})
	}
	contacts := map[string]*briefs4contactus.ContactBrief{
		inviterContactID: {Title: "Inviter", WithUserID: dbmodels.WithUserID{UserID: inviterUserID}},
		inviteeContactID: {Title: "Invitee"},
	}

	ctrl := gomock.NewController(t)

	// Attempt 1: create-new branch -> createInviteToContactTx inserts a new
	// invite record.
	attempt1Tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	attempt1Tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)

	// Attempt 2: reuse-existing branch -> GetPersonalInviteByID loads the
	// invite a concurrent request has already created.
	attempt2Tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	attempt2Tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec record.Record) error {
			invite := rec.Data().(*dbo4invitus.InviteDbo)
			invite.Status = dbo4invitus.InviteStatusPending
			invite.MessageID = "email:already-queued"
			rec.SetError(nil)
			return nil
		},
	)

	access := &fakeRetryingContactusAccess{
		attempt1Tx: attempt1Tx,
		attempt2Tx: attempt2Tx,
		attempt1Session: &fakeRetryingContactSession{
			space:    newSpace(),
			contacts: contacts,
			// existingInviteBriefID left empty -> create-new branch.
		},
		attempt2Session: &fakeRetryingContactSession{
			space:                 newSpace(),
			contacts:              contacts,
			existingInviteBriefID: existingInviteID, // -> reuse-existing branch.
		},
	}

	var emailSendCount int
	service := NewService(
		sneatcoretesting.NewMemoryDB(),
		WithContactusAccess(access),
		WithSendInviteEmail(func(context.Context, InviteToSend) (string, error) {
			emailSendCount++
			return "", errors.New("test: the invite notification must not be sent for a retry-reused invite")
		}),
	)

	ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
	request := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ContactID:    inviteeContactID,
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "invitee@example.com",
			ContactID: inviteeContactID,
		}},
		Send: true,
	}

	_, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	})

	require.Equal(t, 2, access.workerCalls,
		"the retrying double must invoke the worker closure for both simulated attempts")
	require.Zero(t, emailSendCount,
		"BUG: an invite notification was sent for an invite this attempt did not create -- "+
			"the 'created' flag leaked across the retried transaction attempt")
	require.NoError(t, err)
}

func TestCreateOrReuseInviteToContact_RetriesReusableInviteWithoutMessageReceipt(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("space1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
		existingInviteID = "existinginvite1"
	)

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeGroup,
			Title:  "Test space",
			Status: dbmodels.StatusActive,
		},
	})
	session := &fakeRetryingContactSession{
		space: space,
		contacts: map[string]*briefs4contactus.ContactBrief{
			inviterContactID: {Title: "Inviter", WithUserID: dbmodels.WithUserID{UserID: inviterUserID}},
			inviteeContactID: {Title: "Invitee"},
		},
		existingInviteBriefID: existingInviteID,
	}

	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	loadCount := 0
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec record.Record) error {
			loadCount++
			invite := rec.Data().(*dbo4invitus.InviteDbo)
			invite.Status = dbo4invitus.InviteStatusPending
			invite.Channel = "email"
			invite.Address = "invitee@example.com"
			invite.ToSpaceContactID = string(spaceID) + ":" + inviteeContactID
			if loadCount == 1 {
				invite.MessageID = ""
			} else {
				invite.MessageID = "email:generated-id"
			}
			rec.SetError(nil)
			return nil
		},
	).Times(2)

	ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
	db := sneatcoretesting.NewMemoryDB()
	storedInvite := record.NewRecordWithData(NewInviteKey(existingInviteID), map[string]any{"messageID": ""})
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, storedInvite)
	}); err != nil {
		t.Fatalf("seed persisted invite: %v", err)
	}
	var sentInvite InviteToSend
	sendCount := 0
	service := NewService(
		db,
		WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}),
		WithSendInviteEmail(func(_ context.Context, invite InviteToSend) (string, error) {
			sendCount++
			sentInvite = invite
			return "email:generated-id", nil
		}),
	)
	request := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ContactID:    inviteeContactID,
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "invitee@example.com",
			ContactID: inviteeContactID,
		}},
		Send: true,
	}

	response, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	})
	require.NoError(t, err)
	require.Equal(t, existingInviteID, response.Invite.ID)
	require.Equal(t, existingInviteID, sentInvite.InviteID)
	require.Equal(t, "email:generated-id", response.Invite.Data.MessageID)

	response, err = service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
	})
	require.NoError(t, err)
	require.Equal(t, existingInviteID, response.Invite.ID)
	require.Equal(t, 1, sendCount, "a persisted message receipt must suppress repeated enqueue")
}

func TestCreateOrReuseInviteToContact_ReceiptPersistenceFailureKeepsRetryAtLeastOnce(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("space1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
		existingInviteID = "existinginvite1"
	)

	session := &fakeRetryingContactSession{
		space: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeGroup,
				Title:  "Test space",
				Status: dbmodels.StatusActive,
			},
		}),
		contacts: map[string]*briefs4contactus.ContactBrief{
			inviterContactID: {Title: "Inviter", WithUserID: dbmodels.WithUserID{UserID: inviterUserID}},
			inviteeContactID: {Title: "Invitee"},
		},
		existingInviteBriefID: existingInviteID,
	}

	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, rec record.Record) error {
			invite := rec.Data().(*dbo4invitus.InviteDbo)
			invite.Status = dbo4invitus.InviteStatusPending
			invite.Channel = "email"
			invite.Address = "invitee@example.com"
			invite.ToSpaceContactID = string(spaceID) + ":" + inviteeContactID
			invite.MessageID = ""
			rec.SetError(nil)
			return nil
		},
	).Times(2)

	sendCount := 0
	service := NewService(
		sneatcoretesting.NewMemoryDB(), // No invite is seeded, so receipt persistence fails.
		WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}),
		WithSendInviteEmail(func(context.Context, InviteToSend) (string, error) {
			sendCount++
			return "email:ambiguous-enqueue", nil
		}),
	)
	ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
	request := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ContactID:    inviteeContactID,
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "invitee@example.com",
			ContactID: inviteeContactID,
		}},
		Send: true,
	}

	for attempt := 1; attempt <= 2; attempt++ {
		response, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
			return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
		})
		require.ErrorContains(t, err, "failed to persist invite messageID")
		require.Equal(t, existingInviteID, response.Invite.ID)
	}
	require.Equal(t, 2, sendCount,
		"without a persisted receipt the same invite is retried at least once; an ambiguous enqueue can duplicate delivery")
}

// fakeOneShotContactusAccess runs the createOrReuseInviteToContact worker
// exactly once, against a caller-supplied transaction and session. Unlike
// fakeRetryingContactusAccess above it simulates no retry: these tests are
// about which BRANCH the worker takes, not about state leaking between
// attempts.
type fakeOneShotContactusAccess struct {
	tx      dal.ReadwriteTransaction
	session ContactSession
}

func (f *fakeOneShotContactusAccess) RunSpaceContactsTx(
	facade.ContextWithUser, dto4spaceus.SpaceRequest,
	func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ReuseIsCappedByStoredRole")
}

func (f *fakeOneShotContactusAccess) RunReadonlySpaceContactsTx(
	context.Context, facade.UserContext, dto4spaceus.SpaceRequest,
	func(context.Context, dal.ReadTransaction, SpaceContactsSession) error,
) error {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ReuseIsCappedByStoredRole")
}

func (f *fakeOneShotContactusAccess) RunContactTx(
	ctx facade.ContextWithUser,
	_ ContactRequest,
	worker func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, session ContactSession) error,
) error {
	return worker(ctx, f.tx, f.session)
}

func (f *fakeOneShotContactusAccess) GetSpaceMemberContactBrief(
	context.Context, dal.ReadSession, coretypes.SpaceID, string,
) (*briefs4contactus.ContactBrief, error) {
	panic("not implemented: not exercised by TestCreateOrReuseInviteToContact_ReuseIsCappedByStoredRole")
}

// TestCreateOrReuseInviteToContact_ReuseIsCappedByStoredRole drives review
// finding 3 through the LIVE request path, not just the helper.
//
// The reuse branch hands the caller an EXISTING invite wholesale -- id and pin
// -- and discards request.MemberRole. The creation-side cap validated a value
// that is then thrown away, so what the invitee actually gets on claim is the
// STORED grant, which this request never saw. Reuse must therefore be refused
// whenever the stored grant is not what this request asked for; the stale
// invite is revoked (its contact brief deleted) and a fresh one minted.
func TestCreateOrReuseInviteToContact_ReuseIsCappedByStoredRole(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("venue1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
		existingInviteID = "existinginvite1"
	)

	tests := []struct {
		name string
		// inviterRoles are the roles the inviter holds NOW.
		inviterRoles []const4contactus.SpaceMemberRole
		// storedRole is the memberRole on the invite already on file.
		storedRole string
		// requestedRole is what this request asks for.
		requestedRole string
		wantReuse     bool
	}{
		{
			// The time-of-check gap: minted while an owner, demoted since. The
			// request asks for nothing (today's universal shape), so the
			// creation-side cap lets it through -- and the stored owner invite
			// plus its pin used to come straight back.
			name:          "demoted owner must not be handed back the stored owner invite",
			inviterRoles:  []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
			storedRole:    const4contactus.SpaceMemberRoleOwner,
			requestedRole: "",
		},
		{
			// The PR #186 regression with no demotion at all: a pre-existing
			// reusable link invite silently wins and grants member +
			// space.userIDs, against the founder ruling of 2026-08-19.
			name:          "customer request must not be satisfied by a stored member invite",
			inviterRoles:  []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
			storedRole:    const4contactus.SpaceMemberRoleMember,
			requestedRole: const4contactus.SpaceMemberRoleCustomer,
		},
		{
			// Same regression, and the far likelier shape in production: every
			// invite minted before MemberRole existed stores "", which
			// ClaimPersonalInvite resolves to member.
			name:          "customer request must not be satisfied by a legacy role-less invite",
			inviterRoles:  []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
			storedRole:    "",
			requestedRole: const4contactus.SpaceMemberRoleCustomer,
		},
		{
			name:          "today's universal path still reuses",
			inviterRoles:  []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
			storedRole:    "",
			requestedRole: "",
			wantReuse:     true,
		},
		{
			name:          "a matching customer grant still reuses",
			inviterRoles:  []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
			storedRole:    const4contactus.SpaceMemberRoleCustomer,
			requestedRole: const4contactus.SpaceMemberRoleCustomer,
			wantReuse:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:   coretypes.SpaceTypeGroup,
					Title:  "A venue",
					Status: dbmodels.StatusActive,
				},
			})
			session := &fakeRetryingContactSession{
				space: space,
				contacts: map[string]*briefs4contactus.ContactBrief{
					inviterContactID: {
						Title:      "Inviter",
						WithUserID: dbmodels.WithUserID{UserID: inviterUserID},
						RolesField: with.RolesField{Roles: tt.inviterRoles},
					},
					inviteeContactID: {Title: "Invitee"},
				},
				existingInviteBriefID: existingInviteID,
			}

			ctrl := gomock.NewController(t)
			tx := mock_dal.NewMockReadwriteTransaction(ctrl)
			// The reuse branch always LOADS the stored invite first.
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, rec record.Record) error {
					invite := rec.Data().(*dbo4invitus.InviteDbo)
					invite.Status = dbo4invitus.InviteStatusPending
					invite.MemberRole = tt.storedRole
					rec.SetError(nil)
					return nil
				})
			var inserted int
			var revokedTo []string
			if !tt.wantReuse {
				// Refusing reuse must MINT a replacement, not just fail.
				tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(
					func(context.Context, record.Record, ...dal.InsertOption) error {
						inserted++
						return nil
					})
				// ...and must actually REVOKE the one it replaces. Deleting the
				// contact's invite brief does not: ClaimPersonalInvite loads the
				// invite by ID, never via the brief, so without a status change
				// the old link and pin stay claimable alongside the new invite.
				tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, _ *record.Key, updates []update.Update, _ ...dal.Precondition) error {
						for _, u := range updates {
							if u.FieldName() == "status" {
								revokedTo = append(revokedTo, string(u.Value().(dbo4invitus.InviteStatus)))
							}
						}
						return nil
					})
			}

			service := NewService(
				sneatcoretesting.NewMemoryDB(),
				WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}),
			)
			ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
			request := InviteContactRequest{
				ContactRequest: ContactRequest{
					SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
					ContactID:    inviteeContactID,
				},
				To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
					Channel:   "link",
					ContactID: inviteeContactID,
				}},
				MemberRole: tt.requestedRole,
			}

			resp, err := service.CreateOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
				return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
			})
			require.NoError(t, err)

			if tt.wantReuse {
				require.Equal(t, existingInviteID, resp.Invite.ID,
					"an invite whose stored grant matches the request must still be reused")
				require.Empty(t, session.deletedInviteBriefs, "nothing should have been revoked")
				require.Zero(t, inserted, "no replacement invite should have been minted")
				return
			}

			require.NotEqual(t, existingInviteID, resp.Invite.ID,
				"BUG: the stored invite (memberRole=%q) was handed back for a request asking for %q",
				tt.storedRole, tt.requestedRole)
			require.Equal(t, 1, inserted, "a replacement invite must be minted")
			require.Contains(t, session.deletedInviteBriefs, existingInviteID,
				"the stale invite's contact brief must be removed")
			require.Equal(t, []string{string(dbo4invitus.InviteStatusRevoked)}, revokedTo,
				"BUG: the replaced invite was left claimable -- its status must become %q, "+
					"since deleting the contact BRIEF does not touch the invite document that "+
					"ClaimPersonalInvite loads by ID",
				dbo4invitus.InviteStatusRevoked)
			require.Equal(t, tt.requestedRole, resp.Invite.Data.MemberRole,
				"the freshly minted invite must grant exactly what this request asked for")
		})
	}
}

func TestCreateInviteToContact_RefusesReservedRole(t *testing.T) {
	const gate = "cm.contact_invite_gate"
	const spaceID = coretypes.SpaceID("cm_contact_invite_space")
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "cm",
		ReservedRoles:     []string{"cm-system", "mentor"},
	}))

	const inviterUID = "user-owner"
	const inviterContactID = "contact-owner"
	const targetContactID = "target-contact"

	session := &fakeContactSession{
		space: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			InviteGate: gate,
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Status: dbmodels.StatusActive},
		}),
		contacts: map[string]*briefs4contactus.ContactBrief{
			inviterContactID: {
				UserID:     inviterUID,
				RolesField: with.RolesField{Roles: []string{"owner", "member"}},
			},
		},
	}

	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	service := NewService(
		sneatcoretesting.NewMemoryDB(),
		WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}),
	)

	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext(inviterUID))
	req := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ContactID:    targetContactID,
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "link",
			ContactID: targetContactID,
		}},
		MemberRole: "cm-system", // Reserved role!
	}

	_, err := service.CreateOrReuseInviteToContact(ctx, req, func() dbmodels.RemoteClientInfo {
		return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
	})
	require.Error(t, err)
	require.ErrorIs(t, err, facade.ErrForbidden)
}
