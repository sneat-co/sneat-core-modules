package facade4spaceus

import (
	"context"
	"fmt"
	"slices"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// VerifyPersonalSpaceOwner proves a buyer's current authority over exactly one
// personal Space using only reads on the caller's transaction. The caller must
// authenticate buyerID before invoking this verifier.
func VerifyPersonalSpaceOwner(ctx context.Context, tx dal.ReadTransaction, buyerID string, spaceID coretypes.SpaceID) error {
	_, _, err := readVerifiedPersonalSpaceOwner(ctx, tx, buyerID, spaceID)
	return err
}

// readVerifiedPersonalSpaceOwner also returns the owner's user record it read,
// so a caller can reuse it instead of reading it again.
func readVerifiedPersonalSpaceOwner(ctx context.Context, tx dal.ReadTransaction, buyerID string, spaceID coretypes.SpaceID) (dbo4spaceus.SpaceEntry, dbo4userus.UserEntry, error) {
	var unavailable dbo4spaceus.SpaceEntry
	var noUser dbo4userus.UserEntry
	unauthorized := fmt.Errorf("%w: current personal Space ownership is unavailable", facade.ErrUnauthorized)
	if tx == nil || buyerID == "" || spaceID == "" {
		return unavailable, noUser, unauthorized
	}
	if coretypes.ValidateSpaceID(spaceID) != nil {
		return unavailable, noUser, unauthorized
	}

	user, err := dal4userus.GetUserByID(ctx, tx, buyerID)
	if err != nil {
		if record.IsNotFound(err) {
			return unavailable, noUser, unauthorized
		}
		return unavailable, noUser, fmt.Errorf("read current user: %w", err)
	}
	if !user.Record.Exists() || user.Data == nil || user.Data.Validate() != nil || user.Data.Status != dbmodels.StatusActive || user.Data.MergedIntoUserID != "" ||
		!slices.Contains(user.Data.SpaceIDs, string(spaceID)) {
		return unavailable, noUser, unauthorized
	}

	var personalCount int
	var personalBriefContactID string
	var personalBriefOwner bool
	for id, brief := range user.Data.Spaces {
		if coretypes.CanonicalSpaceType(brief.Type) == coretypes.SpaceTypePersonal {
			personalCount++
			if id == string(spaceID) {
				personalBriefContactID = brief.UserContactID
				personalBriefOwner = brief.HasRole(const4contactus.SpaceMemberRoleOwner)
			}
		}
	}
	if personalCount != 1 || personalBriefContactID == "" || !personalBriefOwner {
		return unavailable, noUser, unauthorized
	}

	space, err := GetSpaceByID(ctx, tx, spaceID)
	if err != nil {
		if record.IsNotFound(err) {
			return unavailable, noUser, unauthorized
		}
		return unavailable, noUser, fmt.Errorf("read current personal Space: %w", err)
	}
	if !space.Record.Exists() || space.Data == nil || space.Data.Validate() != nil ||
		coretypes.CanonicalSpaceType(space.Data.Type) != coretypes.SpaceTypePersonal ||
		space.Data.Status != dbmodels.StatusActive ||
		space.Data.CreatedBy != buyerID || !space.Data.HasUser(buyerID) {
		return unavailable, noUser, unauthorized
	}
	return space, user, nil
}
