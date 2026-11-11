package facade4invitus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

type inviteFields struct {
	inlineMessageID string
}

type InviteFieldArg func(v *inviteFields)

func WithInlineMessageID(inlineMessageID string) InviteFieldArg {
	return func(v *inviteFields) {
		v.inlineMessageID = inlineMessageID
	}
}

func SetInviteStatus(ctx context.Context, inviteID string, currentStatus, newStatus dbo4invitus.InviteStatus, fields ...InviteFieldArg) (invite InviteEntry, err error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return
	}
	return service.SetInviteStatus(ctx, inviteID, currentStatus, newStatus, fields...)
}

func (s *Service) SetInviteStatus(ctx context.Context, inviteID string, currentStatus, newStatus dbo4invitus.InviteStatus, fields ...InviteFieldArg) (invite InviteEntry, err error) {
	args := new(inviteFields)
	for _, arg := range fields {
		arg(args)
	}

	if err = s.db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) (err error) {
		invite = NewInviteEntry(inviteID)
		if err = tx.Get(txCtx, invite.Record); err != nil {
			return err
		}
		if currentStatus != "" && invite.Data.Status != currentStatus {
			return fmt.Errorf("invite status is %v, expected %v", invite.Data.Status, currentStatus)
		}
		if invite.Data.Status == newStatus {
			return nil
		}
		if invite.Data.Status != "" {
			switch newStatus {
			case dbo4invitus.InviteStatusSent:
				if invite.Data.Status != dbo4invitus.InviteStatusPending &&
					invite.Data.Status != dbo4invitus.InviteStatusSending {
					return fmt.Errorf(
						"only invite in status %s|%s can be moved to %s status, current invite status is: %s",
						dbo4invitus.InviteStatusPending, dbo4invitus.InviteStatusSending,
						dbo4invitus.InviteStatusSent,
						invite.Data.Status)
				}
			}
		}

		if invite.Data.SpaceID != "" {
			spaceEntry := dbo4spaceus.NewSpaceEntry(invite.Data.SpaceID)
			if sErr := tx.Get(txCtx, spaceEntry.Record); sErr != nil {
				return sErr
			}
			spaceGate := spaceInviteGate(spaceEntry)
			inviteGate := invite.Data.Gate
			if inviteGate != "" && spaceGate != "" && inviteGate != spaceGate {
				return fmt.Errorf("%w: invite gate %q does not match space gate %q", facade.ErrForbidden, inviteGate, spaceGate)
			}
			gate := effectiveInviteGate(inviteGate, spaceGate)
			if gate != "" {
				var actorUserID string
				if userCtx, ok := ctx.(facade.ContextWithUser); ok && userCtx.User() != nil {
					actorUserID = userCtx.User().GetUserID()
				}
				if pErr := contract4spaceus.CheckGatedWrite(txCtx, tx, contract4spaceus.GatedWriteParams{
					SpaceID:      invite.Data.SpaceID,
					Gate:         gate,
					Action:       WriteActionSetInviteStatus,
					ActorUserID:  actorUserID,
					TargetUserID: invite.Data.ToUserID,
					Payload: SetInviteStatusPayload{
						InviteID:        inviteID,
						CurrentStatus:   invite.Data.Status,
						NewStatus:       newStatus,
						InlineMessageID: args.inlineMessageID,
					},
				}); pErr != nil {
					return pErr
				}
			}
		}

		updates := []update.Update{update.ByFieldName("status", newStatus)}
		invite.Data.Status = newStatus
		if args.inlineMessageID != "" {
			invite.Data.InlineMessageID = args.inlineMessageID
			updates = append(updates, update.ByFieldName("inlineMessageID", args.inlineMessageID))
		}
		if err = invite.Data.Validate(); err != nil {
			return err
		}
		return tx.Update(ctx, invite.Key, updates)
	}); err != nil {
		return
	}
	return
}
