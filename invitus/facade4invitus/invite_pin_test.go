package facade4invitus

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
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

const longPinPattern = `^[0-9]{18}$`

func createInviteForPinTest(t *testing.T, tx dal.ReadwriteTransaction, gate, channel, address string) (InviteEntry, error) {
	t.Helper()
	return createInviteToContactTx(
		context.Background(), tx, "inviter-user",
		dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		"space-1",
		&dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "A group"},
		dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Channel: "link", UserID: "inviter-user", ContactID: "inviter-contact"}},
		dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: dbo4invitus.InviteChannel(channel), Address: address, ContactID: "invitee-contact", Title: "Invitee"}},
		true, "", nil, "", gate,
	)
}

func TestCreateInviteToContactTxPinFollowsGateAndChannel(t *testing.T) {
	for _, tt := range []struct {
		name, gate, channel, address string
		want                         string
	}{
		{name: "gated link", gate: testInviteGate, channel: "link", want: longPinPattern},
		{name: "gated email", gate: testInviteGate, channel: "email", address: "to@example.com", want: longPinPattern},
		{name: "ungated link", channel: "link", want: longPinPattern},
		{name: "ungated telegram", channel: "telegram", want: longPinPattern},
		{name: "ungated email can be typed", channel: "email", address: "to@example.com", want: `^[0-9]{4}$`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
			tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
			invite, err := createInviteForPinTest(t, tx, tt.gate, tt.channel, tt.address)
			require.NoError(t, err)
			assert.Regexp(t, tt.want, invite.Data.Pin)
			request := JoinInfoRequest{InviteID: "invite1", Pin: invite.Data.Pin}
			assert.NoError(t, request.Validate(), "join_info must accept the PIN it is going to be given")
		})
	}
	t.Run("entropy failure writes nothing", func(t *testing.T) {
		setInvitePinEntropy(t, iotest.ErrReader(errors.New("no entropy")))
		tx := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t)) // Insert unexpected
		_, err := createInviteForPinTest(t, tx, "", "link", "")
		assert.ErrorContains(t, err, "no entropy")
	})
}

func setInvitePinEntropy(t *testing.T, entropy io.Reader) {
	t.Helper()
	previous := invitePinEntropy
	invitePinEntropy = entropy
	t.Cleanup(func() { invitePinEntropy = previous })
}

// Every PIN comes from the crypto/rand seam, and a small value keeps its digits.
func TestNewInvitePinDrawsFromEntropySeam(t *testing.T) {
	for _, tt := range []struct {
		name, gate string
		channel    dbo4invitus.InviteChannel
		want       string
	}{
		{name: "gated", gate: testInviteGate, channel: "email", want: "000000000000000000"},
		{name: "link", channel: "link", want: "000000000000000000"},
		{name: "email", channel: "email", want: "0000"},
		{name: "sms", channel: "sms", want: "0000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			setInvitePinEntropy(t, bytes.NewReader(make([]byte, 64)))
			pin, err := newInvitePin(tt.gate, tt.channel)
			require.NoError(t, err)
			assert.Equal(t, tt.want, pin)
		})
	}
}

func TestNewLinkInvitePinIsLongAndVaries(t *testing.T) {
	first, err := NewLinkInvitePin()
	require.NoError(t, err)
	second, err := NewLinkInvitePin()
	require.NoError(t, err)
	assert.Regexp(t, longPinPattern, first)
	assert.NotEqual(t, first, second)
}

func TestLongPinDigitsStayWithinAtoi(t *testing.T) {
	_, err := strconv.Atoi("999999999999999999")
	require.NoError(t, err)
	assert.Equal(t, 18, longInvitePinDigits)
}

func TestIsInvitePinStrongEnough(t *testing.T) {
	assert.True(t, isInvitePinStrongEnough("1234", "", "email"), "a typed invite keeps its short PIN")
	assert.True(t, isInvitePinStrongEnough("1234", "", "sms"))
	assert.False(t, isInvitePinStrongEnough("1234", "", "link"))
	assert.False(t, isInvitePinStrongEnough("1234", testInviteGate, "email"))
	assert.True(t, isInvitePinStrongEnough("123456789012345678", testInviteGate, "link"))
}

func TestCreateOrReuseInviteToContactReplacesWeakPin(t *testing.T) {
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
		channel         dbo4invitus.InviteChannel
		pinFailures     int
		wantReplaced    bool
	}{
		{name: "stamped gate with short PIN", spaceGate: testInviteGate, gate: testInviteGate, storedPin: "1234", wantReplaced: true},
		{name: "minted before the Space was gated", spaceGate: testInviteGate, storedPin: "1234", wantReplaced: true},
		{name: "gated with long PIN", spaceGate: testInviteGate, gate: testInviteGate, storedPin: longPin},
		{name: "ungated link with short PIN", storedPin: "1234", wantReplaced: true},
		{name: "ungated link with long PIN", storedPin: longPin},
		{name: "ungated email with short PIN", storedPin: "1234", channel: "email"},
		{name: "ungated email with spent attempts", storedPin: "1234", channel: "email", pinFailures: invitePinAttemptLimit, wantReplaced: true},
		{name: "ungated email one attempt left", storedPin: "1234", channel: "email", pinFailures: invitePinAttemptLimit - 1},
		{name: "long PIN keeps a stray count", storedPin: longPin, pinFailures: invitePinAttemptLimit},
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
				invite.PinFailures = tt.pinFailures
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
				To:             dbo4invitus.InviteTo{InviteContact: inviteContactForChannel(tt.channel, inviteeContactID)},
			}, remoteClientInfo)
			require.NoError(t, err)
			if tt.wantReplaced {
				assert.NotEqual(t, tt.storedPin, resp.Invite.Data.Pin)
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

func inviteContactForChannel(channel dbo4invitus.InviteChannel, contactID string) dbo4invitus.InviteContact {
	if channel == "email" {
		return dbo4invitus.InviteContact{Channel: channel, Address: "to@example.com", ContactID: contactID}
	}
	return dbo4invitus.InviteContact{Channel: "link", ContactID: contactID}
}

// directPinCompare finds a PIN compared by anything but invitePinMatches: with ==
// or != against anything but a string literal, or with bytes.Equal at all.
var directPinCompare = regexp.MustCompile(`(?i)\bpin\s*(==|!=)\s*[^"\s]|(==|!=)\s*(\w+\.)*\w*pin\b|bytes\.Equal\b`)

func TestDirectPinComparePattern(t *testing.T) {
	for _, source := range []string{
		`invite.Pin == given`, `invite.Data.Pin != r.Pin`, `given == invite.Pin`,
		`pin != stored`, `stored == pin`, `bytes.Equal([]byte(a), []byte(b))`, `var _ = bytes.Equal`,
	} {
		assert.Regexp(t, directPinCompare, source)
	}
	for _, source := range []string{`v.Pin == ""`, `v.Pin != ""`, `invitePinMatches(stored, pin)`, `spin == 1`} {
		assert.NotRegexp(t, directPinCompare, source)
	}
}

// A timing-safe compare behaves like != in every test that can observe a result,
// so this guards the source: no file of this package compares a PIN directly, and
// none uses math/rand or strongo/random, which a PIN could then come from.
func TestInvitePinSourcesAreSafe(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	predictable := regexp.MustCompile(`"math/rand(/v2)?"|"github.com/strongo/random"`)
	var scanned int
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		scanned++
		source, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Empty(t, directPinCompare.FindAllString(string(source), -1), "%s compares a PIN directly", file)
		assert.NotRegexp(t, predictable, string(source), file)
	}
	assert.Greater(t, scanned, 20, "the scan must have read the package")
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
	_, err = service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "i-long", Pin: longPin})
	assert.NoError(t, err, "wrong guesses must not lock out a long PIN")
}
