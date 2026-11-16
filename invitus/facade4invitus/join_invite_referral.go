package facade4invitus

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// JoinInviteReferralWriter stages a referral candidate in the claim
// transaction. It runs after the claim's own writes.
type JoinInviteReferralWriter = func(ctx context.Context, tx dal.ReadwriteTransaction) error

// JoinInviteReferralHook is told that userID is accepting a join invite (a
// team, group or Space invite: any invite that is not a referral code), so the
// inviter may become the person's referrer when they are new to the invite's
// product (owner, 2026-11-16). It runs BEFORE the claim writes anything
// (Firestore refuses a read after a write in one transaction): it may read,
// must not write, and returns the writer to run after the claim's writes, or
// nil. Nothing about a join invite is ever kept in the browser.
//
// A host installs it (sneat-go wiring); nil, the default, is the off switch.
type JoinInviteReferralHook = func(ctx context.Context, tx dal.ReadSession, invite dbo4invitus.InviteDbo, userID string, now time.Time) (JoinInviteReferralWriter, error)

var joinInviteReferralHook JoinInviteReferralHook

// SetJoinInviteReferralHook installs the hook; nil disables it.
func SetJoinInviteReferralHook(hook JoinInviteReferralHook) {
	joinInviteReferralHook = hook
}

// prepareJoinInviteReferral calls the hook for a join invite when one is
// installed. A referral invite never reaches it (it is not claimable).
func prepareJoinInviteReferral(ctx context.Context, tx dal.ReadSession, invite dbo4invitus.InviteDbo, userID string, now time.Time) (JoinInviteReferralWriter, error) {
	hook := joinInviteReferralHook
	if hook == nil || invite.TargetType == dbo4invitus.TargetTypeReferral {
		return nil, nil
	}
	return hook(ctx, tx, invite, userID, now)
}

// runJoinInviteReferral runs a prepared writer, if any.
func runJoinInviteReferral(ctx context.Context, tx dal.ReadwriteTransaction, write JoinInviteReferralWriter) error {
	if write == nil {
		return nil
	}
	return write(ctx, tx)
}
