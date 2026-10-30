package facade4invitus

import (
	"context"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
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
	// The generic claim never consumes a product-gated invite: no caller of it
	// owns a gate, so it allows none. It does not load the Space, so it relies
	// on the gate stamped on the invite when it was minted (mass invites are
	// refused in a gated Space, so they never carry one).
	if err = validateInviteGate(invite.Data.Gate, claimOptions{}); err != nil {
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
				invite.Data.AcceptedByUserIDs = slice.RemoveInPlaceByValue(invite.Data.AcceptedByUserIDs, userID)
				invite.Data.DeclinedCount -= 1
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

func (s *Service) ClaimInvite(ctx facade.ContextWithUser, r ClaimInviteRequest) (invite InviteEntry, err error) {
	invite = NewInviteEntry(r.InviteID)
	now := time.Now()
	userID := ctx.User().GetUserID()
	// A wrong long PIN needs no transaction, so guesses do not contend with a claim.
	if stored, getErr := GetPersonalInviteByID(ctx, s.db, r.InviteID); getErr == nil && isWrongLongInvitePin(stored, r.Pin) {
		return invite, ErrInvitePinDoesNotMatch
	}
	var pinRefusal error
	if err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) (err error) {
		if err = tx.Get(ctx, invite.Record); err != nil {
			return
		}
		if pinRefusal, err = spendInvitePinAttempt(ctx, tx, invite, r.Pin); err != nil || pinRefusal != nil {
			return
		}
		return claimInviteTx(ctx, tx, now, userID, invite, r)
	}); err != nil {
		return
	}
	return invite, pinRefusal
}
