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

// ErrNotSpaceManager is returned by ReadSpaceManagerInSession. It wraps
// facade.ErrForbidden. A missing Space returns the same error as a non-manager,
// so the answer never reveals whether a Space ID exists.
var ErrNotSpaceManager = fmt.Errorf("%w: only a current owner or admin of the space may do this", facade.ErrForbidden)

// ReadSpaceOwnerInSession loads the Space and the actor's user record through
// session and requires the actor to be a current owner:
//   - the Space exists and lists the actor in UserIDs;
//   - the user record exists, is active and is not merged into another user;
//   - the user's spaceIDs contain the Space and its Space brief carries the
//     owner role.
//
// Any unmet condition returns ErrNotSpaceOwner; a read failure is returned
// wrapped as is. The Space status is deliberately not required to be active:
// delete and restore flows must authenticate the current owner of an archived
// Space.
func ReadSpaceOwnerInSession(
	ctx context.Context,
	session dal.ReadSession,
	spaceID coretypes.SpaceID,
	actorID string,
) (space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry, err error) {
	return readSpaceManagerInSession(ctx, session, spaceID, actorID,
		[]string{const4contactus.SpaceMemberRoleOwner}, ErrNotSpaceOwner)
}

// ReadSpaceManagerInSession is ReadSpaceOwnerInSession's owner-or-admin
// counterpart for native lifecycle commands. It applies the same reciprocal
// Space/user membership and brief checks, and likewise does not require the
// Space itself to be active, so a current admin can restore an archived root.
func ReadSpaceManagerInSession(
	ctx context.Context,
	session dal.ReadSession,
	spaceID coretypes.SpaceID,
	actorID string,
) (space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry, err error) {
	return readSpaceManagerInSession(ctx, session, spaceID, actorID, spaceManagerRoles, ErrNotSpaceManager)
}

func readSpaceManagerInSession(
	ctx context.Context,
	session dal.ReadSession,
	spaceID coretypes.SpaceID,
	actorID string,
	requiredRoles []string,
	notAuthorized error,
) (space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry, err error) {
	if actorID == "" {
		return space, user, notAuthorized
	}
	space = dbo4spaceus.NewSpaceEntry(spaceID)
	user = dbo4userus.NewUserEntry(actorID)
	if err = session.GetMulti(ctx, []dalrecord.Record{space.Record, user.Record}); err != nil {
		return space, user, fmt.Errorf("failed to load space and user records: %w", err)
	}
	if !hasSpaceRole(space, user, requiredRoles) {
		return space, user, notAuthorized
	}
	return space, user, nil
}

// CheckSpaceManager is ReadSpaceManagerInSession for a caller that has already
// read both records in its transaction: it applies the same checks and returns
// ErrNotSpaceManager when any of them fails.
func CheckSpaceManager(space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) error {
	if !hasSpaceRole(space, user, spaceManagerRoles) {
		return ErrNotSpaceManager
	}
	return nil
}

var spaceManagerRoles = []string{const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleAdmin}

func hasSpaceRole(space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry, roles []string) bool {
	if !space.Record.Exists() || !user.Record.Exists() ||
		user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" ||
		!slices.Contains(space.Data.UserIDs, user.ID) ||
		!slices.Contains(user.Data.SpaceIDs, string(space.ID)) {
		return false
	}
	brief := user.Data.GetUserSpaceInfoByID(space.ID)
	return brief != nil && hasAnyRole(brief, roles)
}

func hasAnyRole(brief *dbo4userus.UserSpaceBrief, roles []string) bool {
	for _, role := range roles {
		if brief.HasRole(role) {
			return true
		}
	}
	return false
}

// IsNotSpaceOwner reports whether err is (or wraps) ErrNotSpaceOwner.
func IsNotSpaceOwner(err error) bool {
	return errors.Is(err, ErrNotSpaceOwner)
}

// IsNotSpaceManager reports whether err is (or wraps) ErrNotSpaceManager.
func IsNotSpaceManager(err error) bool {
	return errors.Is(err, ErrNotSpaceManager)
}
