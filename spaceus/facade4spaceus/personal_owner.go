package facade4spaceus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// VerifyPersonalSpaceOwner proves a buyer's current authority over exactly one
// personal Space using only reads on the caller's transaction. The caller must
// authenticate buyerID before invoking this verifier.
func VerifyPersonalSpaceOwner(ctx context.Context, tx dal.ReadTransaction, buyerID string, spaceID coretypes.SpaceID) error {
	unauthorized := fmt.Errorf("%w: current personal Space ownership is unavailable", facade.ErrUnauthorized)
	if tx == nil || buyerID == "" || spaceID == "" {
		return unauthorized
	}
	if coretypes.ValidateSpaceID(spaceID) != nil {
		return unauthorized
	}

	user, err := dal4userus.GetUserByID(ctx, tx, buyerID)
	if err != nil {
		if record.IsNotFound(err) {
			return unauthorized
		}
		return fmt.Errorf("read current user: %w", err)
	}
	if !user.Record.Exists() || user.Data == nil || user.Data.MergedIntoUserID != "" {
		return unauthorized
	}

	var personalCount int
	var personalBriefContactID string
	var personalBriefOwner bool
	for id, brief := range user.Data.Spaces {
		if id == "" || brief == nil || !coretypes.IsValidSpaceType(coretypes.CanonicalSpaceType(brief.Type)) {
			return unauthorized
		}
		if coretypes.CanonicalSpaceType(brief.Type) == coretypes.SpaceTypePersonal {
			personalCount++
			if id == string(spaceID) {
				personalBriefContactID = brief.UserContactID
				personalBriefOwner = brief.HasRole(const4contactus.SpaceMemberRoleOwner)
			}
		}
	}
	if personalCount != 1 || personalBriefContactID == "" || !personalBriefOwner {
		return unauthorized
	}

	space, err := GetSpaceByID(ctx, tx, spaceID)
	if err != nil {
		if record.IsNotFound(err) {
			return unauthorized
		}
		return fmt.Errorf("read current personal Space: %w", err)
	}
	if !space.Record.Exists() || space.Data == nil ||
		coretypes.CanonicalSpaceType(space.Data.Type) != coretypes.SpaceTypePersonal ||
		space.Data.Status != dbmodels.StatusActive ||
		space.Data.CreatedBy != buyerID || !space.Data.HasUser(buyerID) {
		return unauthorized
	}
	return nil
}
