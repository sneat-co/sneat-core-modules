package facade4invitus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// A referral invite has no PIN, and an empty stored PIN matches an empty
// request PIN, so the generic claim must refuse the type before the PIN check.
// tx is nil: the refusal must happen before any read or write.
func TestClaimInviteTx_RefusesReferralInvite(t *testing.T) {
	invite := NewMassInviteEntryWithDbo("mi_ref", &dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
		Status:     dbo4invitus.InviteStatusSent,
		TargetType: dbo4invitus.TargetTypeReferral,
		TargetIDs:  []string{"askstage", "u-ref"},
	})
	err := claimInviteTx(context.Background(), nil, time.Now(), "u-1", invite, ClaimInviteRequest{Operation: InviteClaimOperationAccept})
	if !errors.Is(err, ErrReferralInviteNotClaimable) {
		t.Fatalf("want ErrReferralInviteNotClaimable, got %v", err)
	}
	if len(invite.Data.AcceptedByUserIDs) != 0 || invite.Record.HasChanged() {
		t.Fatal("a refused referral claim must not touch the invite")
	}
}

// A discount voucher or code is PIN-less too, and only its checkout claims it.
func TestClaimInviteTx_RefusesDiscountInvites(t *testing.T) {
	for _, targetType := range []string{dbo4invitus.TargetTypeAskStageVoucher, dbo4invitus.TargetTypeAskStageDiscountCode} {
		invite := NewMassInviteEntryWithDbo("ASK7QX2P", &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
			Status:     dbo4invitus.InviteStatusPending,
			TargetType: targetType,
			TargetIDs:  []string{"u-ann", "youtube"},
		})
		err := claimInviteTx(context.Background(), nil, time.Now(), "u-1", invite, ClaimInviteRequest{Operation: InviteClaimOperationAccept})
		if !errors.Is(err, ErrDiscountInviteNotClaimable) {
			t.Fatalf("%s: want ErrDiscountInviteNotClaimable, got %v", targetType, err)
		}
		if invite.Data.AcceptedCount != 0 || invite.Record.HasChanged() {
			t.Fatalf("%s: a refused discount claim must not touch the invite", targetType)
		}
	}
}
