package facade4auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/logus"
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

// existingUserNeedsDefaultSpaces reports whether init should ensure default Spaces for an existing user,
// and whether it refuses the init outright. It refuses the records ResolvePersonalSpace refuses, so init
// never builds on them:
//   - a tombstone left by an account merge (MergedIntoUserID is set);
//   - a user who is not active (archived, deleted);
//   - more than one personal brief;
//   - a personal brief that fails VerifyPersonalSpaceOwner: a Space someone else owns, a deleted Space, a
//     non-active Space, or a brief of an invalid type.
//
// It only reads, and the caller asks it before staging any write, so a refused init writes nothing.
// A user who already has every default Space is never refused: there is nothing to ensure.
// A user with a personal brief is never given a second personal Space anyway, because
// createDefaultUserSpacesTx creates only the missing types. The ownership check reads only when a
// personal brief exists and the family Space is missing.
// Each refusal is logged at warning level with a fixed message, the user ID and a reason code: no Space
// ID and no error text, which could carry another user's Space ID or name.
func existingUserNeedsDefaultSpaces(ctx context.Context, tx dal.ReadwriteTransaction, user dbo4userus.UserEntry) (needs, refused bool, err error) {
	if hasAllDefaultSpaces(user.Data) {
		return false, false, nil
	}
	refuse := func(reason string) (bool, bool, error) {
		logus.Warningf(ctx, "init withholds default Spaces: userID=%s reason=%s", user.ID, reason)
		return false, true, nil
	}
	if user.Data.MergedIntoUserID != "" {
		return refuse("merge_tombstone")
	}
	if user.Data.Status != dbmodels.StatusActive {
		return refuse("user_not_active")
	}
	personal := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
	if len(personal) > 1 {
		return refuse("multiple_personal_briefs")
	}
	for id := range personal {
		if err = verifyPersonalSpaceOwner(ctx, tx, user.ID, coretypes.SpaceID(id)); err != nil {
			if errors.Is(err, facade.ErrUnauthorized) {
				return refuse("personal_space_ownership_refused")
			}
			return false, false, fmt.Errorf("failed to verify the personal Space owner: %w", err)
		}
	}
	return true, false, nil
}

var verifyPersonalSpaceOwner = facade4spaceus.VerifyPersonalSpaceOwner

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
			params.UserUpdates = append(params.UserUpdates, createSpaceParams.UserUpdates...)
		}
	}
	// RunUserWorker saves an existing user with TxUpdateUser whenever params.UserUpdates is non-empty. Never
	// fall back to tx.Set: it rewrites the document from UserDbo and erases fields the struct does not model
	// (TxUpdateUser's "timestamp", the legacy inline "datatug" project index the DataTug app still reads).
	// The updates hold every change: init data (names, timezone, title) and each Space's brief. Each Space
	// also adds its own "spaceIDs" update and Firestore rejects a field path repeated in one update, so only
	// the last value per path is kept; the last "spaceIDs" holds the full list. Space creation also sets an
	// empty gender to "unknown" in memory only, which cannot happen here: a loaded user is validated and
	// UserDbo.Validate requires a gender. A new user is inserted, which ignores UserUpdates.
	params.UserUpdates = lastUpdatePerPath(params.UserUpdates)
	return
}

// lastUpdatePerPath keeps one update per field path, the last one, at the position of the first.
func lastUpdatePerPath(updates []update.Update) []update.Update {
	result := make([]update.Update, 0, len(updates))
	index := make(map[string]int, len(updates))
	for _, u := range updates {
		path := u.FieldPath()
		if len(path) == 0 {
			path = update.FieldPath{u.FieldName()}
		}
		key := strings.Join(path, "\x00")
		if i, seen := index[key]; seen {
			result[i] = u
			continue
		}
		index[key] = len(result)
		result = append(result, u)
	}
	return result
}
