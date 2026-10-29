package dal4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// ErrNotSpaceOwner is returned by ReadSpaceOwnerInSession. It wraps
// facade.ErrForbidden. A missing Space returns the same error as a non-owner,
// so the answer never reveals whether a Space ID exists.
var ErrNotSpaceOwner = fmt.Errorf("%w: only a current owner of the space may do this", facade.ErrForbidden)

// ReadSpaceOwnerInSession loads the Space and the actor's user record through
// session and requires the actor to be a current owner:
//   - the Space exists and lists the actor in UserIDs;
//   - the user record exists, is active and is not merged into another user;
//   - the user's spaceIDs contain the Space and its Space brief carries the
//     owner role.
//
// Any unmet condition returns ErrNotSpaceOwner; a read failure is returned
// wrapped as is.
func ReadSpaceOwnerInSession(
	ctx context.Context,
	session dal.ReadSession,
	spaceID coretypes.SpaceID,
	actorID string,
) (space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry, err error) {
	if actorID == "" {
		return space, user, ErrNotSpaceOwner
	}
	space = dbo4spaceus.NewSpaceEntry(spaceID)
	user = dbo4userus.NewUserEntry(actorID)
	if err = session.GetMulti(ctx, []dalrecord.Record{space.Record, user.Record}); err != nil {
		return space, user, fmt.Errorf("failed to load space and user records: %w", err)
	}
	if !space.Record.Exists() || !user.Record.Exists() {
		return space, user, ErrNotSpaceOwner
	}
	if user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" ||
		!slices.Contains(space.Data.UserIDs, actorID) ||
		!slices.Contains(user.Data.SpaceIDs, string(spaceID)) {
		return space, user, ErrNotSpaceOwner
	}
	if brief := user.Data.GetUserSpaceInfoByID(spaceID); brief == nil || !brief.HasRole(const4contactus.SpaceMemberRoleOwner) {
		return space, user, ErrNotSpaceOwner
	}
	return space, user, nil
}

// IsNotSpaceOwner reports whether err is (or wraps) ErrNotSpaceOwner.
func IsNotSpaceOwner(err error) bool {
	return errors.Is(err, ErrNotSpaceOwner)
}
