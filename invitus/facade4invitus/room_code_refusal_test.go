package facade4invitus

import (
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// The empty PIN of a room code would match an empty PIN of the request.
func TestClaimChecksRefuseRoomCode(t *testing.T) {
	err := refuseClaim(dbo4invitus.InviteDbo{TargetType: dbo4invitus.TargetTypeHextlersRoom}, "stranger", time.Now(),
		ClaimInviteRequest{Operation: InviteClaimOperationAccept})
	if !record.IsNotFound(err) {
		t.Fatalf("got %v", err)
	}
}
