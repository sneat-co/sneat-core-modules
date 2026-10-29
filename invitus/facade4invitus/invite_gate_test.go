package facade4invitus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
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
	ungated := &dbo4invitus.InviteDbo{}
	gated := &dbo4invitus.InviteDbo{Gate: testInviteGate}

	assert.NoError(t, validateInviteGate(ungated, newClaimOptions(nil)),
		"an ungated invite is claimable without options")
	assert.NoError(t, validateInviteGate(ungated, newClaimOptions([]ClaimOption{AllowGate(testInviteGate)})),
		"an ungated invite is claimable by a gate-aware caller too")
	assert.ErrorIs(t, validateInviteGate(gated, newClaimOptions(nil)), ErrInviteGated)
	assert.ErrorIs(t, validateInviteGate(gated, newClaimOptions([]ClaimOption{AllowGate("other.flow")})), ErrInviteGated,
		"a caller allowing a different gate is refused")
	assert.NoError(t, validateInviteGate(gated, newClaimOptions([]ClaimOption{AllowGate("other.flow"), AllowGate(testInviteGate)})),
		"any of several allowed gates matches")
}

func TestIsReusableForRequestedGate(t *testing.T) {
	assert.True(t, isReusableForRequestedGate("", ""))
	assert.True(t, isReusableForRequestedGate(testInviteGate, testInviteGate))
	assert.False(t, isReusableForRequestedGate("", testInviteGate), "never hand an ungated invite to a gated request")
	assert.False(t, isReusableForRequestedGate(testInviteGate, ""), "never hand a gated invite to an ungated request")
}

func TestInviteContactRequestValidateGate(t *testing.T) {
	request := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
			ContactID:    "c1",
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "link", ContactID: "c1", Title: "Friend"}},
	}
	require.NoError(t, request.Validate())
	request.Gate = testInviteGate
	require.NoError(t, request.Validate())
	request.Gate = "Bad Gate"
	err := request.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "gate")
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
	err := claimInviteTx(context.Background(), tx, time.Now(), "u-1", invite, ClaimInviteRequest{
		InviteRequest: InviteRequest{InviteID: "i-gated", Pin: "1234"},
		Operation:     InviteClaimOperationAccept,
	})
	assert.ErrorIs(t, err, ErrInviteGated)
	assert.Equal(t, dbo4invitus.InviteStatus(""), invite.Data.Status, "the refused invite is left untouched")
}

// TestClaimPersonalInviteGate drives the live ClaimPersonalInvite flow against
// a stored gated invite: the generic facade (what the public
// accept_personal_invite route calls) refuses it before any write, and the
// owning product's AllowGate claim completes it.
func TestClaimPersonalInviteGate(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("dtspace1")
		inviteID         = "gatedinvite1"
		pin              = "1234"
		inviterUID       = "owner-uid"
		inviterContactID = "owner-contact"
		inviteeContactID = "friend-contact"
		claimantUID      = "friend-uid"
	)

	newSession := func(gate string) *fakeClaimSession {
		space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Project", Status: dbmodels.StatusActive},
		})
		stored := &dbo4invitus.InviteDbo{
			Status:           dbo4invitus.InviteStatusPending,
			Pin:              pin,
			SpaceID:          spaceID,
			ToSpaceContactID: briefs4contactus.GetFullContactID(spaceID, inviteeContactID),
			FromUserID:       inviterUID,
			Gate:             gate,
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

	register := func(t *testing.T, tx *mock_dal.MockReadwriteTransaction, session SpaceContactsSession) {
		t.Helper()
		prevAccess := contactusAccess
		t.Cleanup(func() { RegisterContactusAccess(prevAccess) })
		RegisterContactusAccess(&fakeClaimContactusAccess{tx: tx, session: session})
	}

	ctx := facade.NewContextWithUserID(context.Background(), claimantUID)

	for _, operation := range []InviteClaimOperation{InviteClaimOperationAccept, InviteClaimOperationDecline} {
		t.Run("generic claim refuses a gated invite: "+string(operation), func(t *testing.T) {
			session := newSession(testInviteGate)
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

	t.Run("a different gate is refused", func(t *testing.T) {
		register(t, mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), newSession(testInviteGate))
		_, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationAccept), AllowGate("other.flow"))
		assert.ErrorIs(t, err, ErrInviteGated)
	})

	t.Run("a wrong pin is refused before the gate is revealed", func(t *testing.T) {
		register(t, mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)), newSession(testInviteGate))
		request := newRequest(InviteClaimOperationAccept)
		request.Pin = "9999"
		_, err := ClaimPersonalInvite(ctx, request)
		assert.ErrorIs(t, err, ErrInvitePinDoesNotMatch)
		assert.NotErrorIs(t, err, ErrInviteGated)
	})

	t.Run("the owning product claims with AllowGate", func(t *testing.T) {
		session := newSession(testInviteGate)
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rec dalrecord.Record) error {
				rec.SetError(dalrecord.ErrRecordNotFound)
				return dalrecord.ErrRecordNotFound
			}).AnyTimes()
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		register(t, tx, session)

		_, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationAccept), AllowGate(testInviteGate))
		assertClaimGotPastTheGate(t, err)
		assert.NotEmpty(t, session.spaceModuleUpdates, "the claim went on to bind the invitee's contact")
	})

	t.Run("an ungated invite still claims through the generic facade", func(t *testing.T) {
		session := newSession("")
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, rec dalrecord.Record) error {
				rec.SetError(dalrecord.ErrRecordNotFound)
				return dalrecord.ErrRecordNotFound
			}).AnyTimes()
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Set(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		register(t, tx, session)

		_, err := ClaimPersonalInvite(ctx, newRequest(InviteClaimOperationAccept))
		assertClaimGotPastTheGate(t, err)
	})

	t.Run("the owning product may decline its gated invite", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		tx := mock_dal.NewMockReadwriteTransaction(ctrl)
		tx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		register(t, tx, newSession(testInviteGate))
		response, err := ClaimPersonalInviteWithOptions(ctx, newRequest(InviteClaimOperationDecline), AllowGate(testInviteGate))
		require.NoError(t, err)
		assert.Equal(t, dbo4invitus.InviteStatusDeclined, response.Invite.Data.Status)
	})
}

// assertClaimGotPastTheGate proves the claim was not refused by the gate: the
// flow runs on into the user-record step, which this contactus-free double
// cannot satisfy (a brand-new user built from the fake contact lacks the
// status and age group the real contactus record carries) -- the same
// "allowed past the guard" pattern as
// TestClaimPersonalInviteRechecksStoredElevatedGrant.
func assertClaimGotPastTheGate(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrInviteGated)
	assert.Contains(t, err.Error(), "failed to create or update user record")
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
