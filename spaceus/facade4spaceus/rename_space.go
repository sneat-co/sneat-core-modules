package facade4spaceus

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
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
// admin of it, in the Space and in every member's brief of it, in one
// transaction. Everyone else gets the same refusal, also for a missing Space.
// A personal Space can not be renamed.
//
// Repeating a call changes only the briefs that do not have the title yet.
func RenameSpace(ctx facade.ContextWithUser, request dto4spaceus.UpdateSpaceTitleRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	if utf8.RuneCountInString(request.Title) > MaxSpaceTitleLength {
		return ErrRenameTitleTooLong
	}
	actorID := ctx.User().GetUserID()
	if !validSpaceAccessUserID(actorID) { // its own brief could not be updated
		return dal4spaceus.ErrNotSpaceManager
	}
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		// A retry takes a new time: it may follow another change of the Space.
		return renameSpaceTx(ctx, tx, request, actorID, time.Now().UTC())
	})
}

func renameSpaceTx(ctx context.Context, tx dal.ReadwriteTransaction, request dto4spaceus.UpdateSpaceTitleRequest, actorID string, now time.Time) error {
	space, actor, err := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, request.SpaceID, actorID)
	if err != nil {
		return err
	}
	memberIDs := spaceMemberIDs(ctx, space.ID, space.Data.UserIDs)
	if err = checkSpaceCanBeRenamed(space, len(memberIDs)); err != nil {
		return err
	}
	users, err := loadUsers(ctx, tx, memberIDs, actor)
	if err != nil {
		return err
	}
	if space.Data.Title != request.Title {
		space.Data.Title = request.Title
		space.Data.UpdatedAt = now
		space.Data.UpdatedBy = actorID
		if err = dal4spaceus.TxUpdateSpace(ctx, tx, now, space, []update.Update{
			update.ByFieldName("title", request.Title),
			update.ByFieldName("updatedAt", now),
			update.ByFieldName("updatedBy", actorID),
		}); err != nil {
			return fmt.Errorf("failed to update the title of the Space: %w", err)
		}
	}
	for _, user := range users {
		if !user.Record.Exists() {
			continue
		}
		if brief := user.Data.GetUserSpaceInfoByID(space.ID); brief == nil || brief.Title == request.Title {
			continue
		}
		if err = tx.Update(ctx, user.Record.Key(), []update.Update{
			briefFieldUpdate(space.ID, "title", request.Title, false),
			update.ByFieldName("timestamp", now),
		}); err != nil {
			return fmt.Errorf("failed to update a member's brief of the Space: %w", err)
		}
	}
	return nil
}

func checkSpaceCanBeRenamed(space dbo4spaceus.SpaceEntry, membersCount int) error {
	if coretypes.CanonicalSpaceType(space.Data.Type) == coretypes.SpaceTypePersonal {
		return ErrRenamePersonalSpace
	}
	if space.Data.Status != dbmodels.StatusActive {
		return ErrRenameNotActiveSpace
	}
	if membersCount > maxInlineBriefSyncMembers {
		return ErrRenameTooManyMembers
	}
	return nil
}
