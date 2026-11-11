package facade4invitus

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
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

func claimInviteTx(ctx context.Context, tx dal.ReadwriteTransaction, now time.Time, userID string, invite InviteEntry, r ClaimInviteRequest) (err error) {
	if !invitePinMatches(invite.Data.Pin, r.Pin) {
		return ErrInvitePinDoesNotMatch
	}
	var spaceGate string
	if invite.Data.SpaceID != "" {
		spaceEntry := dbo4spaceus.NewSpaceEntry(invite.Data.SpaceID)
		if sErr := tx.Get(ctx, spaceEntry.Record); sErr != nil {
			return sErr
		}
		spaceGate = spaceInviteGate(spaceEntry)
		inviteGate := invite.Data.Gate
		if inviteGate != "" && spaceGate != "" && inviteGate != spaceGate {
			return fmt.Errorf("%w: invite gate %q does not match space gate %q", facade.ErrForbidden, inviteGate, spaceGate)
		}
	}
	gate := effectiveInviteGate(invite.Data.Gate, spaceGate)
	if err = validateInviteGate(gate, claimOptions{}); err != nil {
		return err
	}
	if err = validateClaimable(*invite.Data, userID, now, r.Operation); err != nil {
		return err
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
					return ErrInviteAlreadyAccepted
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
		return err
	}
	if invite.Record.HasChanged() {
		if err = tx.Set(ctx, invite.Record); err != nil {
			return
		}
	}
	return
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
	invite = NewInviteEntry(r.InviteID)
	now := time.Now()
	userID := ctx.User().GetUserID()
	if err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if err = tx.Get(ctx, invite.Record); err != nil {
			return
		}
		return claimInviteTx(ctx, tx, now, userID, invite, r)
	}); err != nil {
		return
	}
	return
}
