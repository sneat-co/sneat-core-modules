package facade4invitus

import (
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ErrInviteGiftGranterNotInstalled is returned when a user accepts a gifted
// invite while no InviteGiftGranter has been wired by the host.
var ErrInviteGiftGranterNotInstalled = errors.New("invite gift granter is not installed")

// ErrInviteGiftOnNonMassInvite refuses accepting a damaged record: Validate
// allows a gift only on a mass invite, so one elsewhere is never honoured
// silently.
var ErrInviteGiftOnNonMassInvite = errors.New("invite gift on a non-mass invite")

// InviteGiftGranter grants an invite's money gift to the claiming user inside
// the claim transaction. It runs after every claim read and before any claim
// write, and returns an optional afterCommit callback to run once after the
// transaction commits.
//
// A host installs it (sneat-go wiring); nil, the default, fails closed on
// gifted invites.
type InviteGiftGranter = func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, grant contract4invitus.InviteGiftGrant) (afterCommit func(), err error)

var inviteGiftGranter InviteGiftGranter

// SetInviteGiftGranter installs the gift granter; nil disables it (fail closed
// on gifted invites).
func SetInviteGiftGranter(granter InviteGiftGranter) {
	inviteGiftGranter = granter
}

func grantInviteGift(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, invite InviteEntry, userID string, now time.Time) (func(), error) {
	gift := invite.Data.Gift // non-nil: the caller grants only a gifted invite
	granter := inviteGiftGranter
	if granter == nil {
		return nil, ErrInviteGiftGranterNotInstalled
	}
	var expiresAt *time.Time
	if gift.ExpiresDays > 0 {
		t := now.Add(time.Duration(gift.ExpiresDays) * 24 * time.Hour)
		expiresAt = &t
	}
	return granter(ctx, tx, contract4invitus.InviteGiftGrant{
		UserID:      userID,
		InviteID:    invite.ID,
		Currency:    gift.Currency,
		AmountMinor: gift.AmountMinor,
		ExpiresAt:   expiresAt,
	})
}
