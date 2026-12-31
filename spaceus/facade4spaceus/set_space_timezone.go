package facade4spaceus

import (
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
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
	return setSpaceTimezone(ctx, spaceID, loc, func(*dbo4spaceus.SpaceDbo) error { return nil })
}

// The refusals of a request to set the time zone. The messages are shown to people.
var (
	ErrTimezoneNotActiveSpace = fmt.Errorf("%w: restore the space before setting its time zone", facade.ErrBadRequest)
	ErrTimezoneAlreadySet     = fmt.Errorf("%w: the space already has another time zone", facade.ErrConflict)
)

// RequestSpaceTimezone is SetSpaceTimezone for a request of a member: the
// Space must be active, and OnlyIfUnset never replaces another time zone.
func RequestSpaceTimezone(ctx facade.ContextWithUser, request dto4spaceus.SetSpaceTimezoneRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	loc, _ := request.Location() // Validate has checked it
	_, err := setSpaceTimezone(ctx, request.SpaceID, loc, func(space *dbo4spaceus.SpaceDbo) error {
		if space.Status != dbmodels.StatusActive {
			return ErrTimezoneNotActiveSpace
		}
		if request.OnlyIfUnset && space.Timezone != nil && space.Timezone.Iana != request.Timezone {
			return ErrTimezoneAlreadySet
		}
		return nil
	})
	// People see the message, so it must not have the prefix of the worker.
	for _, refusal := range []error{ErrTimezoneNotActiveSpace, ErrTimezoneAlreadySet} {
		if errors.Is(err, refusal) {
			return refusal
		}
	}
	return err
}

func setSpaceTimezone(ctx facade.ContextWithUser, spaceID coretypes.SpaceID, loc *time.Location,
	check func(*dbo4spaceus.SpaceDbo) error,
) (space dbo4spaceus.SpaceEntry, err error) {
	err = dal4spaceus.RunSpaceMemberWorker(ctx, spaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			// RunSpaceMemberWorker has loaded the Space and checked membership.
			space = params.Space
			if err := check(space.Data); err != nil {
				return err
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
