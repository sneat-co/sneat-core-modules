package facade4invitus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/mocks/mock_dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestCreateInviteToContactTxUsesCanonicalPendingStatus(t *testing.T) {
	ctrl := gomock.NewController(t)
	tx := mock_dal.NewMockReadwriteTransaction(ctrl)
	tx.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)

	previousRandomPinCode := randomPinCode
	randomPinCode = func() string { return "1234" }
	t.Cleanup(func() { randomPinCode = previousRandomPinCode })

	invite, err := createInviteToContactTx(
		context.Background(),
		tx,
		"inviter-user",
		dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		coretypes.SpaceID("space-1"),
		&dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeGroup, Title: "A group"},
		dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
			Channel:   "link",
			UserID:    "inviter-user",
			ContactID: "inviter-contact",
		}},
		dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "link",
			ContactID: "invitee-contact",
			Title:     "Invitee",
		}},
		true,
		"",
		nil,
	)
	require.NoError(t, err)
	require.Equal(t, dbo4invitus.InviteStatusPending, invite.Data.Status)
	require.NoError(t, invite.Data.Validate())
}

func TestIsReusablePersonalInviteStatus(t *testing.T) {
	tests := []struct {
		status dbo4invitus.InviteStatus
		want   bool
	}{
		{status: dbo4invitus.InviteStatusPending, want: true},
		{status: dbo4invitus.InviteStatusSending, want: true},
		{status: dbo4invitus.InviteStatusSent, want: true},
		{status: "active", want: true},
		{status: "", want: true},
		{status: dbo4invitus.InviteStatusAccepted, want: false},
		{status: dbo4invitus.InviteStatusDeclined, want: false},
		{status: dbo4invitus.InviteStatusRevoked, want: false},
		{status: dbo4invitus.InviteStatusExpired, want: false},
		{status: "unexpected", want: false},
	}
	for _, tt := range tests {
		t.Run(string(tt.status), func(t *testing.T) {
			require.Equal(t, tt.want, isReusablePersonalInviteStatus(tt.status))
		})
	}
}
