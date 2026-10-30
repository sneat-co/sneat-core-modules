package facade4invitus

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// An invite ID reaches us from a link the invitee pasted, so an unknown one is
// ordinary user input — a withdrawn invite, an already-deleted one, a typo. It must
// not be a server error, which paged on-call and told the invitee nothing, and it
// must answer as a wrong PIN does, so this anonymous route does not tell which IDs
// exist.
func TestGetSpaceJoinInfoAnswersAnUnknownInviteAsAWrongPin(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	storeInvite(t, db, "known", personalInviteForAttempts(attemptsLongPin, dbo4invitus.InviteStatusPending))
	service := NewService(db)

	_, unknown := service.GetSpaceJoinInfo(context.Background(), JoinInfoRequest{InviteID: "no-such-invite", Pin: "1234"})
	_, wrong := service.GetSpaceJoinInfo(context.Background(), JoinInfoRequest{InviteID: "known", Pin: "1234"})

	require.ErrorIs(t, unknown, facade.ErrForbidden)
	require.EqualError(t, unknown, wrong.Error())
}
