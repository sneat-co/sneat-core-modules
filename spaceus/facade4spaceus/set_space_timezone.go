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
// The acting user must be a member of the space, whatever its type: a
// system Space admits any signed-in user elsewhere, never here.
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
	err = dal4spaceus.RunSpaceMemberWorker(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			// RunSpaceMemberWorker has loaded the Space and checked membership.
			space = params.Space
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
	return zeroSpaceOnError(space, err)
}

// zeroSpaceOnError returns space, or a zero SpaceEntry when err is set, so a
// refused retry never hands back the Space an earlier attempt loaded.
func zeroSpaceOnError(space dbo4spaceus.SpaceEntry, err error) (dbo4spaceus.SpaceEntry, error) {
	if err != nil {
		return dbo4spaceus.SpaceEntry{}, err
	}
	return space, nil
}
