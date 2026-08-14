package facade4spaceus

import (
	"fmt"
	"slices"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// CurrentManagedSpaceDirectory reads a user's current Space candidates and
// revalidates every result against authoritative Space state before exposing a
// deliberately small safe projection to a trusted extension adapter.
type CurrentManagedSpaceDirectory struct{}

var _ contract4spaceus.ManagedSpaceDirectory = (*CurrentManagedSpaceDirectory)(nil)

func NewCurrentManagedSpaceDirectory() *CurrentManagedSpaceDirectory {
	return new(CurrentManagedSpaceDirectory)
}

func (*CurrentManagedSpaceDirectory) ListActiveOrdinarySpacesForRoles(
	ctx facade.ContextWithUser,
	moduleID coretypes.ExtID,
	requiredRoles []string,
) ([]contract4spaceus.ManagedSpace, error) {
	actorID, err := authenticatedActorID(ctx)
	if err != nil {
		return nil, err
	}
	roles, err := normalizedRequiredRoles(requiredRoles)
	if err != nil || !isSafeAuthorityLabel(string(moduleID)) {
		return nil, fmt.Errorf("%w: invalid managed Space directory request", facade.ErrUnauthorized)
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return nil, err
	}

	actor := dbo4userus.NewUserEntry(actorID)
	if err = db.Get(ctx, actor.Record); err != nil || !actor.Record.Exists() || actor.Data.Validate() != nil {
		return nil, fmt.Errorf("%w: current Space directory is unavailable", facade.ErrUnauthorized)
	}

	// UserDbo.Spaces supplies only candidate IDs. Neither its cached title/type
	// nor any cached membership/module data is returned or trusted as authority.
	spaceIDs := make([]coretypes.SpaceID, 0, len(actor.Data.Spaces))
	for rawSpaceID := range actor.Data.Spaces {
		spaceID := coretypes.SpaceID(rawSpaceID)
		if err = dbo4spaceus.ValidateSpaceID(spaceID); err != nil {
			return nil, fmt.Errorf("%w: current Space directory is unavailable", facade.ErrUnauthorized)
		}
		spaceIDs = append(spaceIDs, spaceID)
	}
	slices.Sort(spaceIDs)

	spaces := make([]dbo4spaceus.SpaceEntry, len(spaceIDs))
	records := make([]record.Record, len(spaceIDs))
	for i, spaceID := range spaceIDs {
		spaces[i] = dbo4spaceus.NewSpaceEntry(spaceID)
		records[i] = spaces[i].Record
	}
	if len(records) > 0 {
		if err = db.GetMulti(ctx, records); err != nil {
			return nil, fmt.Errorf("read current Space directory: %w", err)
		}
	}

	managedSpaces := make([]contract4spaceus.ManagedSpace, 0, len(spaces))
	for _, space := range spaces {
		if !space.Record.Exists() || space.Data.Validate() != nil {
			// A missing/stale or corrupt candidate is not safely distinguishable
			// from an incomplete read, so do not return a partial directory.
			return nil, fmt.Errorf("%w: current Space directory is unavailable", facade.ErrUnauthorized)
		}
		if validateOrdinarySpace(space.Data) != nil ||
			!slices.Contains(space.Data.Modules, string(moduleID)) ||
			!slices.Contains(space.Data.UserIDs, actorID) ||
			!actorHasAnyRole(actor.Data.Spaces[string(space.ID)], roles) {
			continue
		}
		managedSpaces = append(managedSpaces, contract4spaceus.ManagedSpace{
			SpaceID:   space.ID,
			Title:     space.Data.Title,
			SpaceType: space.Data.Type,
		})
	}
	slices.SortFunc(managedSpaces, func(left, right contract4spaceus.ManagedSpace) int {
		if left.Title != right.Title {
			if left.Title < right.Title {
				return -1
			}
			return 1
		}
		if left.SpaceID < right.SpaceID {
			return -1
		}
		if left.SpaceID > right.SpaceID {
			return 1
		}
		return 0
	})
	return managedSpaces, nil
}

func actorHasAnyRole(brief *dbo4userus.UserSpaceBrief, requiredRoles []string) bool {
	if brief == nil {
		return false
	}
	for _, role := range requiredRoles {
		if brief.HasRole(role) {
			return true
		}
	}
	return false
}
