package facade4invitus

import (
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
		TargetIDs:  []string{"qnastage", "u-ref"},
	})
	_, err := claimInviteTx(testUserCtx("u-1"), nil, time.Now(), "u-1", "", invite, ClaimInviteRequest{Operation: InviteClaimOperationAccept})
	if !errors.Is(err, ErrReferralInviteNotClaimable) {
		t.Fatalf("want ErrReferralInviteNotClaimable, got %v", err)
	}
	if len(invite.Data.AcceptedByUserIDs) != 0 || invite.Record.HasChanged() {
		t.Fatal("a refused referral claim must not touch the invite")
	}
}

// A discount voucher or code is PIN-less too, and only its checkout claims it.
func TestClaimInviteTx_RefusesDiscountInvites(t *testing.T) {
	for _, targetType := range []string{dbo4invitus.TargetTypeQnAStageVoucher, dbo4invitus.TargetTypeQnAStageDiscountCode} {
		invite := NewMassInviteEntryWithDbo("ASK7QX2P", &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
			Status:     dbo4invitus.InviteStatusPending,
			TargetType: targetType,
			TargetIDs:  []string{"u-ann", "youtube"},
		})
		_, err := claimInviteTx(testUserCtx("u-1"), nil, time.Now(), "u-1", "", invite, ClaimInviteRequest{Operation: InviteClaimOperationAccept})
		if !errors.Is(err, ErrDiscountInviteNotClaimable) {
			t.Fatalf("%s: want ErrDiscountInviteNotClaimable, got %v", targetType, err)
		}
		if invite.Data.AcceptedCount != 0 || invite.Record.HasChanged() {
			t.Fatalf("%s: a refused discount claim must not touch the invite", targetType)
		}
	}
}

// A free-show code is a PIN-less mass invite too, and only QnAStage's
// claim_free_shows claims it (with its grant and the first purchase). The
// generic claim would record a bogus acceptance and could run the join
// referral hook (the issuing admin as the caller's referrer), so it refuses
// the type before the PIN check, and before any read or write (tx is nil).
func TestClaimInviteTx_RefusesFreeShowInvites(t *testing.T) {
	for _, op := range []InviteClaimOperation{InviteClaimOperationAccept, InviteClaimOperationDecline} {
		invite := NewMassInviteEntryWithDbo("FREECODE22", &dbo4invitus.InviteDbo{
			InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass},
			Status:     dbo4invitus.InviteStatusPending,
			TargetType: dbo4invitus.TargetTypeQnAStageFreeShows,
			TargetIDs:  []string{"u-admin", "email:ann@example.com"},
			Limit:      1, GrantUnits: 2, GrantBand: "1",
			Expires: time.Now().Add(time.Hour),
		})
		// A wrong PIN still gets the type's refusal: it comes before the PIN check.
		_, err := claimInviteTx(testUserCtx("u-1"), nil, time.Now(), "u-1", "", invite, ClaimInviteRequest{InviteRequest: InviteRequest{Pin: "9999"}, Operation: op})
		if !errors.Is(err, ErrFreeShowsInviteNotClaimable) {
			t.Fatalf("%s, wrong PIN: want ErrFreeShowsInviteNotClaimable, got %v", op, err)
		}
		_, err = claimInviteTx(testUserCtx("u-1"), nil, time.Now(), "u-1", "", invite, ClaimInviteRequest{Operation: op})
		if !errors.Is(err, ErrFreeShowsInviteNotClaimable) {
			t.Fatalf("%s: want ErrFreeShowsInviteNotClaimable, got %v", op, err)
		}
		if invite.Data.AcceptedCount != 0 || len(invite.Data.DeclinedByUserIDs) != 0 || invite.Record.HasChanged() {
			t.Fatalf("%s: a refused free-show claim must not touch the invite", op)
		}
	}
}
