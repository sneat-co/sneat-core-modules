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
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// fakeContactSession is a minimal ContactSession test double. Only the
// methods exercised by the "personal space does not support invites" early
// return in createOrReuseInviteToContact are meaningfully implemented; the
// rest panic because the tests here never reach them.
type fakeContactSession struct {
	space dbo4spaceus.SpaceEntry
}

func (f *fakeContactSession) Space() dbo4spaceus.SpaceEntry { return f.space }
func (f *fakeContactSession) GetRecords(_ context.Context, _ dal.ReadSession, _ ...record.Record) error {
	return nil
}
func (f *fakeContactSession) Contacts() map[string]*briefs4contactus.ContactBrief {
	panic("not implemented")
}
func (f *fakeContactSession) GetContactBriefByUserID(string) (string, *briefs4contactus.ContactBrief) {
	panic("not implemented")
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

func (f *fakeRetryingContactSession) AppendContactDeleteInviteBrief(string) {}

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
