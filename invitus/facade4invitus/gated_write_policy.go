// Copyright 2026 Sneat.app

package facade4invitus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

const (
	WriteActionSetInviteStatus = contract4spaceus.WriteActionSetInviteStatus
)

// SetInviteStatusPayload carries the intended status and inline message facts for gate policy verification.
type SetInviteStatusPayload struct {
	InviteID        string                   `json:"inviteID"`
	CurrentStatus   dbo4invitus.InviteStatus `json:"currentStatus"`
	NewStatus       dbo4invitus.InviteStatus `json:"newStatus"`
	InlineMessageID string                   `json:"inlineMessageID,omitempty"`
}

// CheckInviteGatedWrite checks gated write policy for invitation operations on a Space.
func CheckInviteGatedWrite(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, gate, action, actorUserID string, payload any) error {
	return contract4spaceus.CheckGatedWrite(ctx, tx, contract4spaceus.GatedWriteParams{
		SpaceID:      spaceID,
		Gate:         gate,
		Action:       action,
		ActorUserID:  actorUserID,
		TargetUserID: actorUserID,
		Payload:      payload,
	})
}
