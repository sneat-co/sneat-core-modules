package facade4invitus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/slice"
	"github.com/strongo/validation"
)

type ClaimInviteRequest struct {
	InviteRequest
	Operation InviteClaimOperation `json:"operation"`

	NoPinRequired bool `json:"noPinRequired,omitempty"`

	RemoteClient dbmodels.RemoteClientInfo `json:"remoteClient"`

	// TODO: Document why we need this and why it's called 'member'?
	//Member dbmodels.DtoWithID[*briefs4contactus.ContactBase] `json:"member"`

	//FullName string                      `json:"fullName"`
	//EmailAddress    string                      `json:"email"`
}

// Validate validates request
func (v *ClaimInviteRequest) Validate() error {
	if err := v.InviteRequest.Validate(); err != nil {
		return err
	}
	switch v.Operation {
	case "":
		return validation.NewErrRecordIsMissingRequiredField("operation")
	case InviteClaimOperationAccept, InviteClaimOperationDecline:
		// OK
	default:
		return validation.NewErrBadRequestFieldValue("operation", "invalid value: "+string(v.Operation))
	}
	//if err := v.Member.Validate(); err != nil {
	//	return validation.NewErrBadRequestFieldValue("member", err.Error())
	//}
	return nil
}

func ClaimInvite(ctx facade.ContextWithUser, r ClaimInviteRequest) (invite InviteEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return
	}
	return service.ClaimInvite(ctx, r)
}

// ErrReferralInviteNotClaimable refuses the generic claim of a referral code.
// A referral invite has no PIN (an empty PIN would otherwise match an empty
// request PIN) and grants nothing; it is credited only at registration, and
// nothing is ever written to the invite per person.
var ErrReferralInviteNotClaimable = fmt.Errorf("%w: a referral code is not claimable", facade.ErrBadRequest)

// ErrDiscountInviteNotClaimable refuses the generic claim of a discount
// voucher or code: it has no PIN, and only its product's checkout
// (discount4invitus) may claim it. The code's counters belong to the
// counting task alone.
var ErrDiscountInviteNotClaimable = fmt.Errorf("%w: a discount voucher or code is claimed only at checkout", facade.ErrBadRequest)

// ErrFreeShowsInviteNotClaimable refuses the generic claim of an QnAStage
// free-show code: it has no PIN, and only QnAStage's claim_free_shows claims
// it, writing the Space's grant and the claimant's first purchase.
var ErrFreeShowsInviteNotClaimable = fmt.Errorf("%w: a free-show code is claimed only through QnAStage", facade.ErrBadRequest)

// productClaimedTargetType reports whether only the invite's own product may
// claim it or change its status: a referral code, a discount voucher or code,
// or a free-show code. None has a PIN, and their owners write them directly.
func productClaimedTargetType(targetType string) bool {
	return dbo4invitus.IsProductClaimedTargetType(targetType)
}

// refuseClaim performs the claim's pure refusal checks on an invite: the
// product-claimed types, the PIN, the gate, status, expiry and limits.
func refuseClaim(invite dbo4invitus.InviteDbo, userID string, now time.Time, r ClaimInviteRequest) error {
	if invite.TargetType == dbo4invitus.TargetTypeReferral {
		return ErrReferralInviteNotClaimable
	}
	if dbo4invitus.DiscountTargetProduct(invite.TargetType) != "" {
		return ErrDiscountInviteNotClaimable
	}
	if invite.TargetType == dbo4invitus.TargetTypeQnAStageFreeShows {
		return ErrFreeShowsInviteNotClaimable
	}
	if dbo4invitus.RoomCodeTargetProduct(invite.TargetType) != "" {
		return record.ErrRecordNotFound // Never says that it exists, see HideRoomCode.
	}
	if !invitePinMatches(invite.Pin, r.Pin) {
		return ErrInvitePinDoesNotMatch
	}
	// The generic claim never consumes a product-gated invite: no caller of it
	// owns a gate, so it allows none. It does not load the Space, so it relies
	// on the gate stamped on the invite when it was minted (mass invites are
	// refused in a gated Space, so they never carry one).
	if err := validateInviteGate(invite.Gate, claimOptions{}); err != nil {
		return err
	}
	return validateClaimable(invite, userID, now, r.Operation)
}

// claimInviteTx runs one claim attempt inside the claim transaction.
// giftSpaceID is the accepter's Personal Space prepared by ClaimInvite before
// the transaction opened; it is empty when no gift grant was anticipated.
func claimInviteTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, now time.Time, userID string, giftSpaceID coretypes.SpaceID, invite InviteEntry, r ClaimInviteRequest) (afterCommit func(), err error) {
	if err = refuseClaim(*invite.Data, userID, now, r); err != nil {
		return nil, err
	}
	// A first acceptance may make the inviter the person's referrer and/or
	// grant an attached money gift. Both read before any claim write; the
	// referral candidate is written after the invite.
	firstAccept := r.Operation == InviteClaimOperationAccept && !slices.Contains(invite.Data.AcceptedByUserIDs, userID)
	var writeReferral JoinInviteReferralWriter
	if firstAccept && invite.Data.Status != dbo4invitus.InviteStatusAccepted {
		if writeReferral, err = prepareJoinInviteReferral(ctx, tx, *invite.Data, userID, now); err != nil {
			return nil, err
		}
	}
	// A mass invite tracks acceptance per user, so its gift depends only on
	// whether this user accepted before, never on the invite's overall status
	// (which SetInviteStatus may set to accepted while capacity remains).
	if firstAccept && invite.Data.Gift != nil {
		if invite.Data.Type != dbo4invitus.InviteTypeMass {
			return nil, ErrInviteGiftOnNonMassInvite
		}
		if afterCommit, err = grantInviteGift(ctx, tx, invite, userID, giftSpaceID, now); err != nil {
			return nil, err
		}
	}
	if invite.Data.Type == dbo4invitus.InviteTypeMass {
		if invite.Data.Status == dbo4invitus.InviteStatusSending {
			invite.Data.Status = dbo4invitus.InviteStatusSent
			invite.Record.MarkAsChanged()
		}
		switch r.Operation {
		case InviteClaimOperationAccept:
			if !slices.Contains(invite.Data.AcceptedByUserIDs, userID) {
				invite.Data.AcceptedByUserIDs = append(invite.Data.AcceptedByUserIDs, userID)
				invite.Data.AcceptedCount += 1
				invite.Record.MarkAsChanged()
			}
			if slices.Contains(invite.Data.DeclinedByUserIDs, userID) {
				invite.Data.DeclinedByUserIDs = slice.RemoveInPlaceByValue(invite.Data.DeclinedByUserIDs, userID)
				invite.Data.DeclinedCount -= 1
				invite.Record.MarkAsChanged()
			}
		case InviteClaimOperationDecline:
			if !slices.Contains(invite.Data.DeclinedByUserIDs, userID) {
				invite.Data.DeclinedByUserIDs = append(invite.Data.DeclinedByUserIDs, userID)
				invite.Data.DeclinedCount += 1
				invite.Record.MarkAsChanged()
			}
			if slices.Contains(invite.Data.AcceptedByUserIDs, userID) {
				// A limited (e.g. single-use) invite keeps its claimant: freeing
				// the slot would let a second user claim what the first holds.
				if invite.Data.Limit > 0 {
					return nil, ErrInviteAlreadyAccepted
				}
				invite.Data.AcceptedByUserIDs = slice.RemoveInPlaceByValue(invite.Data.AcceptedByUserIDs, userID)
				invite.Data.AcceptedCount -= 1
				invite.Record.MarkAsChanged()
			}
		default:
			err = validation.NewErrBadRequestFieldValue("operation", "invalid value: "+string(r.Operation))
		}
	} else {
		switch r.Operation {
		case InviteClaimOperationAccept:
			invite.Data.Status = dbo4invitus.InviteStatusAccepted
			invite.Record.MarkAsChanged()
		case InviteClaimOperationDecline:
			invite.Data.Status = dbo4invitus.InviteStatusDeclined
			invite.Record.MarkAsChanged()
		default:
			err = validation.NewErrBadRequestFieldValue("operation", "invalid value: "+string(r.Operation))
		}
		invite.Data.Claimed = now
		invite.Data.ToUserID = userID
	}
	if err != nil {
		return nil, err
	}
	if invite.Record.HasChanged() {
		if err = tx.Set(ctx, invite.Record); err != nil {
			return nil, err
		}
	}
	if err = runJoinInviteReferral(ctx, tx, writeReferral); err != nil {
		return nil, err
	}
	return afterCommit, nil
}

// ErrInviteLimitReached is returned when a mass invite with a Limit has been
// accepted by Limit other users already (e.g. a single-use Limit=1 invite).
var ErrInviteLimitReached = fmt.Errorf("%w: invite has reached its claim limit", facade.ErrForbidden)

// validateClaimable refuses a claim of a revoked or expired invite and makes
// single use explicit: a personal/private invite is claimed by one user only
// (recorded in ToUserID; a repeat by that user is allowed), and a mass invite
// with Limit > 0 accepts at most Limit users.
func validateClaimable(invite dbo4invitus.InviteDbo, userID string, now time.Time, op InviteClaimOperation) error {
	switch invite.Status {
	case dbo4invitus.InviteStatusRevoked:
		return ErrInviteIsRevoked
	case dbo4invitus.InviteStatusExpired:
		return ErrInviteExpired
	}
	if !invite.Expires.IsZero() && !now.Before(invite.Expires) {
		return fmt.Errorf("%w: expired at: %s", ErrInviteExpired, invite.Expires)
	}
	if invite.Type == dbo4invitus.InviteTypeMass {
		if op == InviteClaimOperationAccept && invite.Limit > 0 && invite.AcceptedCount >= invite.Limit &&
			!slices.Contains(invite.AcceptedByUserIDs, userID) {
			return ErrInviteLimitReached
		}
		return nil
	}
	if invite.IsClaimed() && invite.ToUserID != userID {
		return ErrInviteClaimedByAnother
	}
	return nil
}

func (s *Service) ClaimInvite(ctx facade.ContextWithUser, r ClaimInviteRequest) (invite InviteEntry, err error) {
	userCtx := ctx.User()
	userID := userCtx.GetUserID()
	// A gift is credited to the accepter's Personal Space. Resolving it may
	// create the space in its own transaction, so it happens here, before the
	// claim transaction opens; the granter re-reads it inside. Resolution may
	// provision the user's Personal Space even when the claim is then refused
	// (for example another user takes the last slot meanwhile): that is
	// intended, a user gets one at their first money event anyway. The claim
	// transaction stays authoritative: it fails closed when it finds a gift to
	// grant and no space was prepared.
	var giftSpaceID coretypes.SpaceID
	if giftSpaceID, err = s.prepareGiftSpace(ctx, time.Now(), r, userID); err != nil {
		return invite, err
	}
	var afterCommit func()
	if err = s.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) (err error) {
		afterCommit = nil
		if invite, err = GetPersonalInviteByID(txCtx, tx, r.InviteID); err != nil {
			return err
		}
		// Each attempt checks expiry, and stamps the claim and the gift's
		// expiry, at its own time after reading the invite: never at a time
		// captured before the gift space was resolved.
		afterCommit, err = claimInviteTx(facade.NewContextWithUser(txCtx, userCtx), tx, time.Now(), userID, giftSpaceID, invite, r)
		return err
	}); err != nil {
		return invite, err
	}
	if afterCommit != nil {
		afterCommit()
	}
	return invite, nil
}

// prepareGiftSpace resolves the accepter's Personal Space when the claim may
// grant the invite's gift: a first acceptance, acceptable on the pre-read, of
// a gifted invite bound to a product. It reads the invite outside the
// transaction only to decide that; a decline, a repeat acceptance or an
// invite without a gift never calls the resolver, which may write.
func (s *Service) prepareGiftSpace(ctx facade.ContextWithUser, now time.Time, r ClaimInviteRequest, userID string) (coretypes.SpaceID, error) {
	if r.Operation != InviteClaimOperationAccept {
		return "", nil
	}
	invite, err := GetPersonalInviteByID(ctx, s.db, r.InviteID)
	if err != nil {
		if record.IsNotFound(err) {
			return "", nil // the claim transaction reports the missing invite
		}
		return "", err
	}
	// Only a first acceptance of a gifted mass invite bound to a product is
	// granted (claimInviteTx refuses a gift on any other invite type). A claim
	// already refused on this pre-read (wrong PIN, revoked, expired, limit
	// reached, ...) skips resolution and is reported by the transaction. This
	// is an optimisation, not a guarantee: the invite can change before the
	// transaction reads it again.
	if refuseClaim(*invite.Data, userID, now, r) != nil || invite.Data.Gift == nil || invite.Data.Product == "" || invite.Data.Type != dbo4invitus.InviteTypeMass ||
		slices.Contains(invite.Data.AcceptedByUserIDs, userID) {
		return "", nil
	}
	if inviteGiftGranter == nil {
		// Fail closed before the resolver, which may create a Personal Space.
		return "", ErrInviteGiftGranterNotInstalled
	}
	resolver := inviteGiftSpaceResolver
	if resolver == nil {
		return "", ErrInviteGiftSpaceResolverNotInstalled
	}
	spaceID, err := resolver(ctx)
	if err != nil {
		return "", fmt.Errorf("resolve the gift's Personal Space: %w", err)
	}
	if spaceID == "" {
		return "", ErrInviteGiftSpaceNotPrepared
	}
	return spaceID, nil
}
