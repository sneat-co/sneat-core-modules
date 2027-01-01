package facade4invitus

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

// An invite ID reaches us from a link the invitee pasted, so an unknown one is
// ordinary user input — a withdrawn invite, an already-deleted one, a typo.
// Reported as a server error it paged on-call AND told the invitee nothing:
// the join page has no error to show, so it spun on "Loading your invite…"
// forever. As a bad request the API answers with a message the page can render.
func TestGetSpaceJoinInfoReportsUnknownInviteAsBadRequest(t *testing.T) {
	service := NewService(sneatcoretesting.NewMemoryDB())

	_, err := service.GetSpaceJoinInfo(context.Background(), JoinInfoRequest{
		InviteID: "no-such-invite",
		Pin:      "1234",
	})

	require.Error(t, err)
	require.True(t, validation.IsBadRequestError(err),
		"unknown invite must be a bad request, got: %v", err)
	require.NotContains(t, err.Error(), "no-such-invite", "the answer does not repeat the code")
}
