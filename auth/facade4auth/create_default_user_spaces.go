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

// hasSpaceOfType reports whether the user has a Space of the type, archived ones included: signing in must
// not replace a family Space that its owner archived.
func hasSpaceOfType(user *dbo4userus.UserDbo, spaceType coretypes.SpaceType) bool {
	return len(user.GetSpaceBriefsByType(spaceType)) > 0
}

// hasAllDefaultSpaces reports whether the user already has a Space of every default type.
func hasAllDefaultSpaces(user *dbo4userus.UserDbo) bool {
	for _, spaceType := range defaultUserSpaceTypes {
		if !hasSpaceOfType(user, spaceType) {
			return false
		}
	}
	return true
}

// refuseInit logs that init refuses the user and why. It logs at warning level with a fixed message, the
// user ID and a reason code: no Space ID and no error text, which could carry another user's Space ID or
// name.
func refuseInit(ctx context.Context, userID, reason string) {
	logus.Warningf(ctx, "init refused: userID=%s reason=%s", userID, reason)
}

// existingUserInitRefused reports whether init refuses an existing account outright, whatever the app and
// the Space policy: a tombstone left by an account merge (MergedIntoUserID is set) or a user who is not
// active (archived, deleted). It only reads the loaded user, so the caller asks it before staging any
// write and a refused init writes nothing (issues #390, #399).
func existingUserInitRefused(ctx context.Context, user dbo4userus.UserEntry) bool {
	if user.Data.MergedIntoUserID != "" {
		refuseInit(ctx, user.ID, "merge_tombstone")
		return true
	}
	if user.Data.Status != dbmodels.StatusActive {
		refuseInit(ctx, user.ID, "user_not_active")
		return true
	}
	return false
}

// personalSpaceAnomaly reports whether an existing, active account (see existingUserInitRefused) has a
// personal brief ResolvePersonalSpace refuses:
//   - more than one personal brief;
//   - a personal brief that fails VerifyPersonalSpaceOwner: a Space someone else owns, a deleted Space, a
//     non-active Space, or a brief of an invalid type.
//
// Such an anomaly only stops init from creating default Spaces, so no Space is built on the record. It
// never refuses the init: the account's names, timezone and registration are its own, and refusing them
// would block them forever with no repair path. The caller asks on every init of an existing account,
// whatever the app and the Space policy, so the outcome is the same on every path. It only reads, and it
// logs each anomaly at warning level with a fixed message, the user ID and the anomaly kind: no Space ID
// and no error text, which could carry another user's Space ID or name. A failure to read the ownership
// (not a refusal) is an error, so the transaction can retry.
func personalSpaceAnomaly(ctx context.Context, tx dal.ReadwriteTransaction, user dbo4userus.UserEntry) (anomalous bool, err error) {
	anomaly := func(kind string) (bool, error) {
		logus.Warningf(ctx, "init creates no default Spaces: userID=%s anomaly=%s", user.ID, kind)
		return true, nil
	}
	personal := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
	if len(personal) > 1 {
		return anomaly("multiple_personal_briefs")
	}
	for id := range personal {
		if err = verifyPersonalSpaceOwner(ctx, tx, user.ID, coretypes.SpaceID(id)); err != nil {
			if errors.Is(err, facade.ErrUnauthorized) {
				return anomaly("personal_space_ownership_refused")
			}
			return false, fmt.Errorf("failed to verify the personal Space owner: %w", err)
		}
	}
	return false, nil
}

var verifyPersonalSpaceOwner = facade4spaceus.VerifyPersonalSpaceOwner

// createDefaultUserSpacesTx creates each default Space type the user does not have yet.
func createDefaultUserSpacesTx(ctx context.Context, tx dal.ReadwriteTransaction, params *CreateUserWorkerParams) (err error) {
	for _, spaceType := range defaultUserSpaceTypes {
		if !hasSpaceOfType(params.User.Data, spaceType) {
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
