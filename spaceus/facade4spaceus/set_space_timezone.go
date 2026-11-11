package facade4spaceus

import (
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// SetSpaceTimezone sets the timezone on a space record.
// The acting user must be a member of the space.
func SetSpaceTimezone(
	ctx facade.ContextWithUser,
	spaceID coretypes.SpaceID,
	loc *time.Location,
) (
	space dbo4spaceus.SpaceEntry, err error,
) {
	if ctx == nil {
		panic("ctx cannot be nil")
	}
	if loc == nil {
		panic("loc cannot be nil")
	}
	if spaceID == "" {
		return space, fmt.Errorf("spaceID cannot be empty")
	}
	err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			if err = params.GetRecords(ctx, tx); err != nil {
				return fmt.Errorf("failed to get space record: %w", err)
			}
			space = params.Space
			if space.Data.InviteGate != "" {
				if gErr := CheckGatedWrite(ctx, tx, GatedWriteParams{
					SpaceID:      spaceID,
					Gate:         space.Data.InviteGate,
					Action:       WriteActionSetSpaceTimezone,
					ActorUserID:  ctx.User().GetUserID(),
					TargetUserID: ctx.User().GetUserID(),
					Payload:      loc.String(),
				}); gErr != nil {
					return gErr
				}
			}
			withTZ := &dbmodels.WithTimezone{Timezone: space.Data.Timezone}
			updates, _ := withTZ.SetTimezone(loc)
			if len(updates) == 0 {
				return nil
			}
			space.Data.Timezone = withTZ.Timezone
			if err = dal4spaceus.TxUpdateSpace(ctx, tx, params.Started, space, updates); err != nil {
				return fmt.Errorf("failed to update space record: %w", err)
			}
			return nil
		},
	)
	return
}
