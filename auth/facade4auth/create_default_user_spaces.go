package facade4auth

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

var createSpaceTxWorker = facade4spaceus.CreateSpaceTxWorker

func createDefaultUserSpacesTx(ctx context.Context, tx dal.ReadwriteTransaction, params *CreateUserWorkerParams) (err error) {
	for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypePersonal} {
		if spaceID, _ := params.User.Data.GetFirstSpaceBriefBySpaceType(spaceType); spaceID == "" {
			createSpaceParams := facade4spaceus.CreateSpaceParams{
				User:    params.User,
				Changes: &params.Changes,
			}
			spaceRequest := dto4spaceus.CreateSpaceRequest{Type: spaceType}
			if err = createSpaceTxWorker(ctx, tx, params.Started, spaceRequest, &createSpaceParams); err != nil {
				return
			}
			// An existing user is saved through params.UserUpdates whenever init data (names, timezone)
			// added any, so the Space briefs must travel there too or the new Spaces are never linked.
			params.UserUpdates = append(params.UserUpdates, createSpaceParams.UserUpdates...)
		}
	}
	return
}
