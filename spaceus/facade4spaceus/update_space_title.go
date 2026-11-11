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
// every current user's space brief in the same transaction.
func UpdateSpaceTitle(
	ctx facade.ContextWithUser,
	request dto4spaceus.UpdateSpaceTitleRequest,
) (space dbo4spaceus.SpaceEntry, err error) {
	if ctx == nil {
		panic("ctx cannot be nil")
	}
	if err = request.Validate(); err != nil {
		return space, err
	}
	err = dal4spaceus.RunSpaceWorkerWithUserContext(
		ctx,
		request.SpaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			if err = params.GetRecords(ctx, tx); err != nil {
				return fmt.Errorf("failed to load space: %w", err)
			}
			space = params.Space

			users := make([]dbo4userus.UserEntry, len(space.Data.UserIDs))
			userRecords := make([]dalrecord.Record, len(users))
			for i, userID := range space.Data.UserIDs {
				users[i] = dbo4userus.NewUserEntry(userID)
				userRecords[i] = users[i].Record
			}
			if err = tx.GetMulti(ctx, userRecords); err != nil {
				return fmt.Errorf("failed to load space users: %w", err)
			}

			actorUserID := ctx.User().GetUserID()
			var actorCanManage bool
			for i := range users {
				user := users[i]
				if !user.Record.Exists() {
					continue
				}
				brief := user.Data.GetUserSpaceInfoByID(request.SpaceID)
				if brief == nil {
					if user.ID == actorUserID {
						return fmt.Errorf("%w: acting user has no space brief", facade.ErrUnauthorized)
					}
					continue
				}
				if user.ID == actorUserID {
					actorCanManage = canManageSpace(brief)
				}
			}
			if !actorCanManage {
				return fmt.Errorf("%w: owner, admin, or contributor role is required to rename a space", facade.ErrForbidden)
			}
			if space.Data.InviteGate != "" {
				if err = CheckGatedWrite(ctx, tx, GatedWriteParams{
					SpaceID:      request.SpaceID,
					Gate:         space.Data.InviteGate,
					Action:       WriteActionUpdateSpaceTitle,
					ActorUserID:  actorUserID,
					TargetUserID: actorUserID,
					Payload:      request,
				}); err != nil {
					return err
				}
			}
			for i := range users {
				user := users[i]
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
	return space, err
}

func canManageSpace(brief *dbo4userus.UserSpaceBrief) bool {
	return brief != nil &&
		(brief.HasRole(const4contactus.SpaceMemberRoleOwner) ||
			brief.HasRole(const4contactus.SpaceMemberRoleAdmin) ||
			brief.HasRole(const4contactus.SpaceMemberRoleContributor))
}
