package facade4spaceus

import (
	"fmt"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// UpdateSpaceTitle renames a space and propagates its denormalised title to
// every current user's space brief in the same transaction. It is for a
// product that renames a Space it manages, on behalf of an owner, admin or
// contributor; a person renames a Space with RenameSpace.
func UpdateSpaceTitle(
	ctx facade.ContextWithUser,
	request dto4spaceus.UpdateSpaceTitleRequest,
) (space dbo4spaceus.SpaceEntry, err error) {
	return updateSpaceTitle(ctx, request, func(_ dbo4spaceus.SpaceEntry, actor dbo4userus.UserEntry) error {
		if actor.Record.Exists() {
			brief := actor.Data.GetUserSpaceInfoByID(request.SpaceID)
			if brief == nil {
				return fmt.Errorf("%w: acting user has no space brief", facade.ErrUnauthorized)
			}
			if canManageSpace(brief) {
				return nil
			}
		}
		return fmt.Errorf("%w: owner, admin, or contributor role is required to rename a space", facade.ErrForbidden)
	})
}

// updateSpaceTitle renames the Space unless check refuses. check gets the Space
// and the acting member's user record, which may not exist, before the other
// members' records are read.
func updateSpaceTitle(
	ctx facade.ContextWithUser,
	request dto4spaceus.UpdateSpaceTitleRequest,
	check func(space dbo4spaceus.SpaceEntry, actor dbo4userus.UserEntry) error,
) (space dbo4spaceus.SpaceEntry, err error) {
	if ctx == nil {
		panic("ctx cannot be nil")
	}
	if err = request.Validate(); err != nil {
		return space, err
	}
	err = dal4spaceus.RunSpaceMemberWorker(
		ctx,
		request.SpaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			space = params.Space

			actorUserID := ctx.User().GetUserID()
			actors, err := loadUsers(ctx, tx, []string{actorUserID})
			if err != nil {
				return err
			}
			if err = check(space, actors[0]); err != nil {
				return err
			}
			users, err := loadSpaceUsers(ctx, tx, request.SpaceID, space.Data, actors...)
			if err != nil {
				return err
			}
			for _, user := range users {
				if !user.Record.Exists() {
					continue
				}
				brief := user.Data.GetUserSpaceInfoByID(request.SpaceID)
				if brief == nil || brief.Title == request.Title {
					continue
				}
				brief.Title = request.Title
				params.RecordUpdates = append(params.RecordUpdates, dalrecord.Updates{
					Record: user.Record,
					Updates: []update.Update{
						update.ByFieldPath([]string{"spaces", string(request.SpaceID), "title"}, request.Title),
						update.ByFieldName("timestamp", params.Started),
					},
				})
			}
			if space.Data.Title != request.Title {
				space.Data.Title = request.Title
				space.Data.UpdatedBy = actorUserID
				space.Data.UpdatedAt = params.Started
				space.Record.MarkAsChanged()
				params.SpaceUpdates = append(
					params.SpaceUpdates,
					update.ByFieldName("title", request.Title),
					update.ByFieldName("updatedBy", actorUserID),
				)
			}
			return nil
		},
	)
	return zeroSpaceOnError(space, err)
}

func canManageSpace(brief *dbo4userus.UserSpaceBrief) bool {
	return brief != nil &&
		(brief.HasRole(const4contactus.SpaceMemberRoleOwner) ||
			brief.HasRole(const4contactus.SpaceMemberRoleAdmin) ||
			brief.HasRole(const4contactus.SpaceMemberRoleContributor))
}
