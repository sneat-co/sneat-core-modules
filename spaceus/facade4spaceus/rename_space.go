package facade4spaceus

import (
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// MaxSpaceTitleLength is the longest title, in characters, that a person can
// give a Space. Every member's user record holds a copy of it.
const MaxSpaceTitleLength = 100

// The refusals of renaming a Space. The messages are shown to people.
var (
	ErrRenameTitleTooLong   = fmt.Errorf("%w: a space title can not be longer than %d characters", facade.ErrBadRequest, MaxSpaceTitleLength)
	ErrRenamePersonalSpace  = fmt.Errorf("%w: a personal space can not be renamed", facade.ErrBadRequest)
	ErrRenameNotActiveSpace = fmt.Errorf("%w: restore the space before renaming it", facade.ErrBadRequest)
	ErrRenameTooManyMembers = fmt.Errorf("%w: a space with more than %d members can not be renamed yet", facade.ErrBadRequest, maxInlineBriefSyncMembers)
)

// RenameSpace gives an active Space a new title on behalf of a current owner or
// admin of it, in the Space and in every member's brief of it. Everyone else
// gets the same refusal, also for a missing Space. A personal Space can not be
// renamed.
func RenameSpace(ctx facade.ContextWithUser, request dto4spaceus.UpdateSpaceTitleRequest) error {
	if utf8.RuneCountInString(request.Title) > MaxSpaceTitleLength {
		return ErrRenameTitleTooLong
	}
	_, err := updateSpaceTitle(ctx, request, checkSpaceCanBeRenamed)
	if errors.Is(err, dal4spaceus.ErrNotSpaceMember) {
		return dal4spaceus.ErrNotSpaceManager
	}
	return err
}

func checkSpaceCanBeRenamed(space dbo4spaceus.SpaceEntry, actor dbo4userus.UserEntry) error {
	if err := dal4spaceus.CheckSpaceManager(space, actor); err != nil {
		return err
	}
	if coretypes.CanonicalSpaceType(space.Data.Type) == coretypes.SpaceTypePersonal {
		return ErrRenamePersonalSpace
	}
	if space.Data.Status != dbmodels.StatusActive {
		return ErrRenameNotActiveSpace
	}
	if len(space.Data.UserIDs) > maxInlineBriefSyncMembers {
		return ErrRenameTooManyMembers
	}
	return nil
}
