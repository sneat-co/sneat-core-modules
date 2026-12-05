package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contract4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

const testInviteGate = "datatug.project_join"

func TestErrInviteGated(t *testing.T) {
	assert.ErrorIs(t, ErrInviteGated, facade.ErrForbidden, "a gated refusal must answer 403")
	assert.Contains(t, ErrInviteGated.Error(), InviteGatedCode)
	assert.Equal(t, "invite_gated", InviteGatedCode, "the code is a stable client contract")
}

func TestValidateInviteGateOption(t *testing.T) {
	assert.NoError(t, validateInviteGate("", newClaimOptions(nil)), "an ungated claim needs no option")
	assert.NoError(t, validateInviteGate("", newClaimOptions([]ClaimOption{AllowGate(testInviteGate)})),
		"an ungated claim is fine for a gate-aware caller too")
	assert.ErrorIs(t, validateInviteGate(testInviteGate, newClaimOptions(nil)), ErrInviteGated)
	assert.ErrorIs(t, validateInviteGate(testInviteGate, newClaimOptions([]ClaimOption{AllowGate("other.flow")})), ErrInviteGated,
		"a caller allowing a different gate is refused")
	assert.NoError(t, validateInviteGate(testInviteGate, newClaimOptions([]ClaimOption{AllowGate("other.flow"), AllowGate(testInviteGate)})),
		"any of several allowed gates matches")
}

func TestEffectiveInviteGate(t *testing.T) {
	assert.Equal(t, "", effectiveInviteGate("", ""))
	assert.Equal(t, testInviteGate, effectiveInviteGate(testInviteGate, ""), "the stamped gate holds")
	assert.Equal(t, testInviteGate, effectiveInviteGate("", testInviteGate), "an unstamped invite inherits its Space's gate")
	assert.Equal(t, "a.b", effectiveInviteGate("a.b", testInviteGate), "the stamped gate wins")
	assert.Equal(t, "", spaceInviteGate(dbo4spaceus.SpaceEntry{}), "a Space without data is ungated")
}

func TestClaimInviteTxRefusesGatedInvite(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl) // no expectations: any write fails the test
	invite := NewInviteEntryWithDbo("i-gated", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypePersonal},
		Pin:        "1234",
		Gate:       testInviteGate,
	})
	invite.Record = dalrecord.NewRecordWithData(NewInviteKey("i-gated"), invite.Data)
	_, err := claimInviteTx(testUserCtx("u-1"), tx, time.Now(), "u-1", "", invite, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-gated", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.ErrorIs(t, err, ErrInviteGated)
	assert.Equal(t, dbo4invitus.InviteStatus(""), invite.Data.Status, "the refused invite is left untouched")
}

// validExistingUser is a signed-in claimant's user record: every DataTug
// joiner has one before join_project runs.
func validExistingUser(uid string) dbo4userus.UserDbo {
	var user dbo4userus.UserDbo
	user.Type = briefs4contactus.ContactTypePerson
	user.Status = dbmodels.StatusActive
	user.Names = &person.NameFields{FirstName: "Friend", LastName: "User"}
	user.Gender, user.AgeGroup, user.CountryID = "unknown", "unknown", with.UnknownCountryID
	user.CreatedBy, user.CreatedAt = uid, time.Now()
	user.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	return user
}

// TestClaimPersonalInviteGate drives the live ClaimPersonalInvite flow: the
// generic facade (what the public accept_personal_invite route calls) refuses
// an invite gated on the invite or on its Space before any write, and the
// owning product's AllowGate claim completes it.
func TestClaimPersonalInviteGate(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("dtspace1")
		inviteID         = "gatedinvite1"
		pin              = "1234"
		inviterUID       = "owner-uid"
		inviterContactID = "owner_contact"
		inviteeContactID = "friend_contact"
		claimantUID      = "friend-uid"
	)

	newSession := func(inviteGate, spaceGate string) *fakeClaimSession {
		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Project", Status: dbmodels.StatusActive},
			InviteGate: spaceGate,
		})
		stored := &dbo4invitus.InviteDbo{
			Status:           dbo4invitus.InviteStatusPending,
			Pin:              pin,
			SpaceID:          spaceID,
			ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, inviteeContactID),
			FromUserID:       inviterUID,
			Gate:             inviteGate,
			Roles:            []string{"contributor"},
			Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}},
		}
		stored.Type = dbo4invitus.InviteTypePersonal
		stored.Channel = "link"
		stored.ComposeOnly = true // a link invite is never sent
		stored.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
			UserID: inviterUID, ContactID: inviterContactID, Title: "Owner",
		}}
		stored.To = &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			ContactID: inviteeContactID, Channel: "link", Title: "Friend",
		}}
		session := &fakeClaimSession{
			fakeSpaceContactsSession: fakeSpaceContactsSession{space: space},
			storedInvite:             stored,
		}
		session.seedContact(inviterContactID, &briefs4contactus.ContactBrief{
			Title:      "Owner",
			WithUserID: dbmodels.WithUserID{UserID: inviterUID},
			RolesField: with.RolesField{Roles: []string{const4contactus.SpaceMemberRoleOwner}},
		})
		session.seedContact(inviteeContactID, &briefs4contactus.ContactBrief{
			Title: "Friend",
			Names: &person.NameFields{FirstName: "Friend"},
		})
		return session
	}

	newRequest := func(operation InviteClaimOperation) ClaimPersonalInviteRequest {
		return ClaimPersonalInviteRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
			ClaimInviteRequest: ClaimInviteRequest{
				Operation:     operation,
				RemoteClient:  dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
				InviteRequest: InviteRequest{InviteID: inviteID, Pin: pin},
			},
		}
	}

	register := func(t *testing.T, tx dal.ReadwriteTransaction, session SpaceContactsSession) {
		t.Helper()
		prevAccess := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prevAccess) })
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})
	}

	// succeedingTx serves the claimant's existing user record and accepts the
	// claim's writes, counting them.
	succeedingTx := func(t *testing.T, writes *int, membership bool) dal.ReadwriteTransaction {
		t.Helper()
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rec dalrecord.Record) error {
				*rec.Data().(*dbo4userus.UserDbo) = validExistingUser(claimantUID)
				rec.SetError(nil)
				return nil
			}).AnyTimes()
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
			func(context.Context, *dalrecord.Key, any, ...any) error { *writes++; return nil }).AnyTimes()
		if membership {
			tx.EXPECT().Insert(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record, _ ...dal.InsertOption) error {
				event := r.Data().(*contract4contactus.ContactAuthorityEvent)
				require.NoError(t, event.Validate())
				require.Equal(t, inviteeContactID, event.ContactID)
				require.Equal(t, claimantUID, event.UserID)
				*writes++
				return nil
			})
		}
		return tx
	}

	ctx := facade.NewContextWithUserID(context.Background(), claimantUID)

	refusals := []struct{ name, inviteGate, spaceGate string }{
		{"invite stamped with the gate", testInviteGate, testInviteGate},
		{"unstamped invite in a gated Space", "", testInviteGate},
		{"stamped invite in a Space no longer gated", testInviteGate, ""},
	}
	for _, r := range refusals {
		for _, operation := range []InviteClaimOperation{InviteClaimOperationAccept, InviteClaimOperationDecline} {
			t.Run("generic claim refuses: "+r.name+": "+string(operation), func(t *testing.T) {
				session := newSession(r.inviteGate, r.spaceGate)
				// No expectations: any read of the user or any write fails the test.
				register(t, mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), session)
				_, err := ClaimPersonalInvite(ctx, newRequest(operation))
				require.ErrorIs(t, err, ErrInviteGated)
				assert.ErrorIs(t, err, facade.ErrForbidden)
				assert.Empty(t, session.spaceUpdates, "nothing is queued for the space")
				assert.Empty(t, session.spaceModuleUpdates, "nothing is queued for the contactus module")
				assert.NotContains(t, session.space.Data.UserIDs, claimantUID)
			})
		}
	}

	t.Run("a different gate is refused", func(t *testing.T) {
		register(t, mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), newSession("", testInviteGate))
		_, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationAccept), AllowGate("other.flow"))
		assert.ErrorIs(t, err, ErrInviteGated)
	})

	t.Run("a wrong pin is refused before the gate is revealed", func(t *testing.T) {
		register(t, mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), newSession(testInviteGate, testInviteGate))
		request := newRequest(InviteClaimOperationAccept)
		request.Pin = "9999"
		_, err := ClaimPersonalInvite(ctx, request)
		assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
		assert.NotErrorIs(t, err, ErrInviteGated)
	})

	successes := []struct {
		name                  string
		inviteGate, spaceGate string
		opts                  []ClaimOption
	}{
		{"the owning product claims a gated invite with AllowGate", testInviteGate, testInviteGate, []ClaimOption{AllowGate(testInviteGate)}},
		{"the owning product claims an unstamped invite in its gated Space", "", testInviteGate, []ClaimOption{AllowGate(testInviteGate)}},
		{"an ungated invite still claims through the generic facade", "", "", nil},
	}
	for _, s := range successes {
		t.Run(s.name, func(t *testing.T) {
			session := newSession(s.inviteGate, s.spaceGate)
			var writes int
			register(t, succeedingTx(t, &writes, true), session)
			response, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationAccept), s.opts...)
			require.NoError(t, err)
			assert.Equal(t, dbo4invitus.InviteStatusAccepted, response.Invite.Data.Status)
			assert.Contains(t, session.space.Data.UserIDs, claimantUID, "the claimant joins the Space")
			assert.Positive(t, writes, "the claim was written")
		})
	}

	t.Run("the owning product may decline its gated invite", func(t *testing.T) {
		var writes int
		register(t, succeedingTx(t, &writes, false), newSession(testInviteGate, testInviteGate))
		response, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationDecline), AllowGate(testInviteGate))
		require.NoError(t, err)
		assert.Equal(t, dbo4invitus.InviteStatusDeclined, response.Invite.Data.Status)
	})

	// Join-invite referral (owner, 2026-11-16): accepting a personal (team)
	// invite tells the referral hook before any write, and runs its writer
	// after the claim's writes. Declining tells it nothing.
	t.Run("an accepted personal invite reaches the referral hook", func(t *testing.T) {
		var writes, prepared, written int
		var writesAtPrepare, writesAtWrite int
		SetJoinInviteReferralHook(func(_ context.Context, _ dal.ReadSession, invite dbo4invitus.InviteDbo, userID string, _ time.Time) (JoinInviteReferralWriter, error) {
			prepared++
			writesAtPrepare = writes
			assert.Equal(t, inviterUID, invite.FromUserID)
			assert.Equal(t, claimantUID, userID)
			return func(context.Context, dal.ReadwriteTransaction) error { written++; writesAtWrite = writes; return nil }, nil
		})
		t.Cleanup(func() { SetJoinInviteReferralHook(nil) })
		register(t, succeedingTx(t, &writes, true), newSession("", ""))
		_, err := ClaimPersonalInvite(ctx, newRequest(InviteClaimOperationAccept))
		require.NoError(t, err)
		assert.Equal(t, 1, prepared)
		assert.Equal(t, 1, written)
		assert.Zero(t, writesAtPrepare, "the hook reads before any write")
		assert.Equal(t, writes, writesAtWrite, "the candidate is written after the claim's writes")

		prepared = 0
		register(t, succeedingTx(t, &writes, false), newSession("", ""))
		_, err = ClaimPersonalInvite(ctx, newRequest(InviteClaimOperationDecline))
		require.NoError(t, err)
		assert.Zero(t, prepared, "a decline is not a referral")
	})

	t.Run("a failing referral hook or writer fails the personal claim", func(t *testing.T) {
		for name, tc := range map[string]struct {
			hook       JoinInviteReferralHook
			membership bool // the write case gets as far as the membership event
		}{
			"prepare": {func(context.Context, dal.ReadSession, dbo4invitus.InviteDbo, string, time.Time) (JoinInviteReferralWriter, error) {
				return nil, errors.New("read failed")
			}, false},
			"write": {func(context.Context, dal.ReadSession, dbo4invitus.InviteDbo, string, time.Time) (JoinInviteReferralWriter, error) {
				return func(context.Context, dal.ReadwriteTransaction) error { return errors.New("write failed") }, nil
			}, true},
		} {
			SetJoinInviteReferralHook(tc.hook)
			var writes int
			register(t, succeedingTx(t, &writes, tc.membership), newSession("", ""))
			_, err := ClaimPersonalInvite(ctx, newRequest(InviteClaimOperationAccept))
			assert.Error(t, err, name)
		}
		SetJoinInviteReferralHook(nil)
	})
}

// TestCreateOrReuseInviteToContactStampsSpaceGate proves that every personal
// invite minted into a gated Space carries the gate -- including one from the
// public create routes, which set no gate of their own.
func TestCreateOrReuseInviteToContactStampsSpaceGate(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("dtspace1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
	)
	for _, spaceGate := range []string{testInviteGate, ""} {
		t.Run("space gate "+spaceGate, func(t *testing.T) {
			session := &fakeRetryingContactSession{
				space: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
					SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Project", Status: dbmodels.StatusActive},
					InviteGate: spaceGate,
				}),
				contacts: map[string]*briefs4contactus.ContactBrief{
					inviterContactID: {
						Title:      "Inviter",
						WithUserID: dbmodels.WithUserID{UserID: inviterUserID},
						RolesField: with.RolesField{Roles: []string{const4contactus.SpaceMemberRoleMember}},
					},
					inviteeContactID: {Title: "Invitee"},
				},
			}
			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			service := NewService(sneatcoretesting.NewMemoryDB(),
				WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}))
			ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
			resp, err := service.CreateOrReuseInviteToContact(ctx, InviteContactRequest{
				ContactRequest: ContactRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}, ContactID: inviteeContactID},
				To:             dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "link", ContactID: inviteeContactID}},
			}, remoteClientInfo)
			require.NoError(t, err)
			assert.Equal(t, spaceGate, resp.Invite.Data.Gate)
		})
	}
}

func TestCreateMassInviteRefusesGatedSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("space1")
	access := &massInviteAccess{
		db:              sneatcoretesting.NewMemoryDB(),
		spaceID:         spaceID,
		callerUID:       "caller",
		callerRoles:     []const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleOwner},
		spaceInviteGate: testInviteGate,
	}
	ctx := facade.NewContextWithUserID(context.Background(), "caller")
	_, err := newMassInviteService(access).CreateMassInvite(ctx,
		CreateMassInviteRequest{Invite: validMassInvite(spaceID)}, remoteClientInfo)
	require.ErrorIs(t, err, ErrInviteGated)
	assert.True(t, access.ran, "the refusal comes from inside the Space transaction")
}

func TestCreatePersonalInviteStoresGate(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	invite, err := createInviteToContactTx(
		context.Background(), tx, "inviter-user",
		dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		"space-1",
		&dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "A group"},
		dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Channel: "link", UserID: "inviter-user", ContactID: "inviter-contact"}},
		dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "link", ContactID: "invitee-contact", Title: "Invitee"}},
		true, "", nil, "", testInviteGate,
	)
	require.NoError(t, err)
	assert.Equal(t, testInviteGate, invite.Data.Gate)
}
