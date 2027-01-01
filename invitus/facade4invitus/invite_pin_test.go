package facade4invitus

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strconv"
	"testing"
	"testing/iotest"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

var gatedPinPattern = regexp.MustCompile(`^[0-9]{18}$`)

func createInviteForPinTest(t *testing.T, tx dal.ReadwriteTransaction, gate string) (InviteEntry, error) {
	t.Helper()
	return createInviteToContactTx(
		context.Background(), tx, "inviter-user",
		dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		"space-1",
		&dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "A group"},
		dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Channel: "link", UserID: "inviter-user", ContactID: "inviter-contact"}},
		dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "link", ContactID: "invitee-contact", Title: "Invitee"}},
		true, "", nil, "", gate,
	)
}

func TestCreateInviteToContactTxPinLengthFollowsGate(t *testing.T) {
	t.Run("gated invite gets a long PIN join_info can parse", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
		invite, err := createInviteForPinTest(t, tx, testInviteGate)
		require.NoError(t, err)
		assert.Regexp(t, gatedPinPattern, invite.Data.Pin)
		request := JoinInfoRequest{InviteID: "invite1", Pin: invite.Data.Pin}
		assert.NoError(t, request.Validate(), "join_info must accept the PIN it is going to be given")
	})
	t.Run("ungated invite keeps a PIN a person can type", func(t *testing.T) {
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
		invite, err := createInviteForPinTest(t, tx, "")
		require.NoError(t, err)
		assert.Regexp(t, `^[0-9]{4}$`, invite.Data.Pin)
	})
	t.Run("entropy failure writes nothing", func(t *testing.T) {
		previous := gatedInvitePinEntropy
		gatedInvitePinEntropy = iotest.ErrReader(errors.New("no entropy"))
		t.Cleanup(func() { gatedInvitePinEntropy = previous })
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)) // Insert unexpected
		_, err := createInviteForPinTest(t, tx, testInviteGate)
		assert.ErrorContains(t, err, "no entropy")
	})
}

func TestNewInvitePinGatedDrawsFromEntropySeam(t *testing.T) {
	previous := gatedInvitePinEntropy
	t.Cleanup(func() { gatedInvitePinEntropy = previous })

	// All-zero entropy proves both that the seam is what is read and that a small
	// value keeps all 18 digits.
	gatedInvitePinEntropy = bytes.NewReader(make([]byte, 64))
	pin, err := newInvitePin(testInviteGate)
	require.NoError(t, err)
	assert.Equal(t, "000000000000000000", pin)
}

func TestGatedPinDigitsStayWithinAtoi(t *testing.T) {
	_, err := strconv.Atoi("999999999999999999")
	require.NoError(t, err)
	assert.Equal(t, 18, gatedInvitePinDigits)
}

func TestIsInvitePinStrongEnough(t *testing.T) {
	assert.True(t, isInvitePinStrongEnough("1234", ""), "an ungated invite keeps its short PIN")
	assert.False(t, isInvitePinStrongEnough("1234", testInviteGate))
	assert.True(t, isInvitePinStrongEnough("123456789012345678", testInviteGate))
}

func TestCreateOrReuseInviteToContactReplacesShortPinWhenGated(t *testing.T) {
	const (
		spaceID          = coretypes.SpaceID("dtspace1")
		inviterUserID    = "inviteruser"
		inviterContactID = "invitercontact"
		inviteeContactID = "inviteecontact"
		existingInviteID = "existinginvite1"
		longPin          = "123456789012345678"
	)
	for _, tt := range []struct {
		name            string
		spaceGate, gate string
		storedPin       string
		wantReplaced    bool
	}{
		{name: "stamped gate with short PIN", spaceGate: testInviteGate, gate: testInviteGate, storedPin: "1234", wantReplaced: true},
		{name: "minted before the Space was gated", spaceGate: testInviteGate, storedPin: "1234", wantReplaced: true},
		{name: "gated with long PIN", spaceGate: testInviteGate, gate: testInviteGate, storedPin: longPin},
		{name: "ungated with short PIN", storedPin: "1234"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			session := &fakeRetryingContactSession{
				space: dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
					SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Project", Status: dbmodels.StatusActive},
					InviteGate: tt.spaceGate,
				}),
				contacts: map[string]*briefs4contactus.ContactBrief{
					inviterContactID: {
						Title:      "Inviter",
						WithUserID: dbmodels.WithUserID{UserID: inviterUserID},
						RolesField: with.RolesField{Roles: []string{const4contactus.SpaceMemberRoleMember}},
					},
					inviteeContactID: {Title: "Invitee"},
				},
				existingInviteBriefID: existingInviteID,
			}
			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			tx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec record.Record) error {
				invite := rec.Data().(*dbo4invitus.InviteDbo)
				invite.Status = dbo4invitus.InviteStatusPending
				invite.Pin = tt.storedPin
				invite.Gate = tt.gate
				rec.SetError(nil)
				return nil
			})
			if tt.wantReplaced {
				tx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			}
			service := NewService(sneatcoretesting.NewMemoryDB(),
				WithContactusAccess(&fakeOneShotContactusAccess{tx: tx, session: session}))
			ctx := facade.NewContextWithUserID(context.Background(), inviterUserID)
			resp, err := service.CreateOrReuseInviteToContact(ctx, InviteContactRequest{
				ContactRequest: ContactRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID}, ContactID: inviteeContactID},
				To:             dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "link", ContactID: inviteeContactID}},
			}, remoteClientInfo)
			require.NoError(t, err)
			if tt.wantReplaced {
				assert.Regexp(t, gatedPinPattern, resp.Invite.Data.Pin)
				assert.Equal(t, []string{existingInviteID}, session.deletedInviteBriefs)
				return
			}
			assert.Equal(t, tt.storedPin, resp.Invite.Data.Pin)
			assert.Empty(t, session.deletedInviteBriefs)
		})
	}
}

func TestInvitePinMatches(t *testing.T) {
	assert.True(t, invitePinMatches("1234", "1234"))
	assert.False(t, invitePinMatches("1234", "1235"))
	assert.False(t, invitePinMatches("1234", "12345"))
	assert.False(t, invitePinMatches("1234", ""))
}

// A timing-safe compare behaves like != in every test that can observe a result,
// so this guards the source: no invite PIN path compares with == or !=.
func TestInvitePinIsNeverComparedDirectly(t *testing.T) {
	direct := regexp.MustCompile(`\.Pin\s*(==|!=)\s*[^"\s]|(==|!=)\s*\w+(\.\w+)*\.Pin\b`)
	for _, file := range []string{"join_info.go", "claim_invite.go", "claim_personal_invite.go"} {
		source, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Empty(t, direct.FindAllString(string(source), -1), "%s compares a PIN directly", file)
	}
}

func TestGetSpaceJoinInfoWithLongPin(t *testing.T) {
	const longPin = "012345678901234567"
	db := sneatcoretesting.NewMemoryDB()
	ctx := context.Background()
	inviteDbo := &dbo4invitus.InviteDbo{
		Pin:       longPin,
		SpaceID:   "space1",
		Status:    dbo4invitus.InviteStatusPending,
		CreatedAt: time.Now(),
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
		},
		Roles:            []string{"contributor"},
		FromUserID:       "u-from",
		ToSpaceContactID: "space1:c-to",
		Space:            &dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "Project"},
		Gate:             testInviteGate,
		Address:          "to@example.com",
		InviteBase: dbo4invitus.InviteBase{
			Type:    dbo4invitus.InviteTypePersonal,
			Channel: "email",
			From:    dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Title: "From", UserID: "u-from", ContactID: "c-from", Channel: "email", Address: "from@example.com"}},
			To:      &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Title: "To", Channel: "email", Address: "to@example.com"}},
		},
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, record.NewRecordWithData(NewInviteKey("i-long"), inviteDbo))
	}))
	service := NewService(db)

	response, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-long", Pin: longPin})
	require.NoError(t, err)
	assert.Equal(t, coretypes.SpaceID("space1"), response.SpaceID)

	for _, wrong := range []string{"012345678901234568", "1234", "12345678901234567"} {
		_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-long", Pin: wrong})
		assert.ErrorIs(t, err, facade.ErrForbidden, wrong)
	}
}

func TestAnOrdinaryPINHasFourDigits(t *testing.T) {
	seen := map[string]bool{}
	for range 100 {
		pin, err := newInvitePin("")
		require.NoError(t, err)
		require.Regexp(t, `^[0-9]{4}$`, pin)
		seen[pin] = true
	}
	assert.Greater(t, len(seen), 50)
}
