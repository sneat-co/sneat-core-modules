package facade4auth

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

var createSpaceTxWorker = facade4spaceus.CreateSpaceTxWorker

// defaultUserSpaceTypes are the Spaces init with default Spaces ensures the user has.
var defaultUserSpaceTypes = []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypePersonal}

// hasAllDefaultSpaces reports whether the user already has a Space of every default type.
func hasAllDefaultSpaces(user *dbo4userus.UserDbo) bool {
	for _, spaceType := range defaultUserSpaceTypes {
		if spaceID, _ := user.GetFirstSpaceBriefBySpaceType(spaceType); spaceID == "" {
			return false
		}
	}
	return true
}

// createDefaultUserSpacesTx creates each default Space type the user does not have yet.
func createDefaultUserSpacesTx(ctx context.Context, tx dal.ReadwriteTransaction, params *CreateUserWorkerParams) (err error) {
	for _, spaceType := range defaultUserSpaceTypes {
		if spaceID, _ := params.User.Data.GetFirstSpaceBriefBySpaceType(spaceType); spaceID == "" {
			createSpaceParams := facade4spaceus.CreateSpaceParams{
				User:    params.User,
				Changes: &params.Changes,
			}
			spaceRequest := dto4spaceus.CreateSpaceRequest{Type: spaceType}
			if err = createSpaceTxWorker(ctx, tx, params.Started, spaceRequest, &createSpaceParams); err != nil {
				return
			}
		}
	}
	// RunUserWorker saves an existing user with TxUpdateUser whenever params.UserUpdates is non-empty,
	// otherwise with tx.Set. Init data (names, timezone) may have queued partial updates, and those alone
	// would drop the new Space briefs; forwarding the briefs' updates is no better, because each Space adds
	// its own "spaceIDs" update and Firestore rejects a field path repeated in one update. The record was
	// read in this transaction and its in-memory data holds every change (init data, briefs, gender), so
	// the whole record is saved with tx.Set instead. A new user is inserted, which ignores UserUpdates.
	if params.User.Record.Exists() {
		params.UserUpdates = nil
	}
	return
}
