package facade4spaceus

import (
	"context"
	"fmt"
	"slices"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// CurrentSpaceAccessAuthority is the production Core reader for present-tense
// Space/module/membership/role decisions. It is deliberately separate from a
// capability reservation: an ordinary protected read must not create a
// durable module marker or a lease as a side effect.
type CurrentSpaceAccessAuthority struct{}

var _ contract4spaceus.AccessAuthority = (*CurrentSpaceAccessAuthority)(nil)

func NewCurrentSpaceAccessAuthority() *CurrentSpaceAccessAuthority {
	return new(CurrentSpaceAccessAuthority)
}

func (*CurrentSpaceAccessAuthority) VerifyActiveOrdinarySpace(ctx context.Context, spaceID coretypes.SpaceID, module string) error {
	if err := dbo4spaceus.ValidateSpaceID(spaceID); err != nil || !isSafeAuthorityLabel(module) {
		return fmt.Errorf("%w: invalid Space access request", facade.ErrUnauthorized)
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err = db.Get(ctx, space.Record); err != nil || !space.Record.Exists() || space.Data.Validate() != nil {
		return fmt.Errorf("%w: Space is unavailable", facade.ErrUnauthorized)
	}
	return validateEnabledOrdinarySpace(space.Data, module)
}

func (*CurrentSpaceAccessAuthority) AuthorizeCurrentRoles(ctx context.Context, spaceID coretypes.SpaceID, actorID string, roles []string) error {
	requiredRoles, err := normalizedRequiredRoles(roles)
	if err != nil || dbo4spaceus.ValidateSpaceID(spaceID) != nil || actorID == "" {
		return fmt.Errorf("%w: invalid Space role access request", facade.ErrUnauthorized)
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	actor := dbo4userus.NewUserEntry(actorID)
	if err = db.GetMulti(ctx, []record.Record{space.Record, actor.Record}); err != nil || !space.Record.Exists() || !actor.Record.Exists() ||
		space.Data.Validate() != nil || actor.Data.Validate() != nil {
		return fmt.Errorf("%w: Space role authority is unavailable", facade.ErrUnauthorized)
	}
	if err = validateOrdinarySpace(space.Data); err != nil {
		return err
	}
	return validateCurrentRoles(spaceID, space.Data, actor.Data, actorID, requiredRoles)
}

func validateEnabledOrdinarySpace(space *dbo4spaceus.SpaceDbo, module string) error {
	if err := validateOrdinarySpace(space); err != nil {
		return err
	}
	if !slices.Contains(space.Modules, module) {
		return fmt.Errorf("%w: required Space module is disabled", facade.ErrUnauthorized)
	}
	return nil
}
