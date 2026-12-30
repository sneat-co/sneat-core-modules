package facade4userus

import (
	"errors"
	"fmt"
	"math"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

type SetUserCountryRequest struct {
	CountryID string `json:"countryID"`
}

func (v SetUserCountryRequest) Validate() error {
	if v.CountryID == "" {
		return validation.NewErrRequestIsMissingRequiredField("countryID")
	}
	if len(v.CountryID) != 2 {
		return validation.NewErrBadRequestFieldValue("countryID", "must be 2 characters long")
	}
	return nil
}

func SetUserCountry(ctx facade.ContextWithUser, request SetUserCountryRequest) (err error) {
	return dal4userus.RunUserWorker(ctx, true,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) (err error) {
			if err = txSetUserCountry(ctx, tx, request, params); err != nil {
				return fmt.Errorf("failed in txSetUserCountry(): %w", err)
			}
			return
		})
}

func txSetUserCountry(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, request SetUserCountryRequest, params *dal4userus.UserWorkerParams) (err error) {
	if params.User.Data.CountryID != request.CountryID {
		profile := params.User.Data
		if profile.Version < 0 || profile.Version == math.MaxInt {
			return facade.ErrConflict
		}
		profile.CountryID = request.CountryID
		profile.WithVersion.IncreaseVersion()
		params.User.Record.MarkAsChanged()
		params.UserUpdates = append(params.UserUpdates, update.ByFieldName("countryID", request.CountryID))
		params.UserUpdates = append(params.UserUpdates, profile.WithVersion.GetUpdates()...)
	}

	if contactusCountryUpdater == nil {
		return errors.New("contactus country updater is not registered")
	}

	userID := ctx.User().GetUserID()

	// Firestore requires ALL reads in a transaction to happen before ANY
	// write. Collect every space's pending contactus updates first (read
	// phase only, no writes for any space), then apply everything collected
	// in one write phase - never interleave a space's read with another
	// space's write, or the transaction is rejected.
	var pendingUpdates []ContactusCountryPendingUpdate
	for spaceID, spaceBrief := range params.User.Data.Spaces {
		canonicalSpaceType := coretypes.CanonicalSpaceType(spaceBrief.Type)
		if IsUnknownCountryID(spaceBrief.CountryID) && (canonicalSpaceType == coretypes.SpaceTypeFamily || canonicalSpaceType == coretypes.SpaceTypePersonal) {
			spaceBrief.CountryID = request.CountryID
			params.UserUpdates = append(params.UserUpdates, update.ByFieldName(fmt.Sprintf("spaces.%s.countryID", spaceID), request.CountryID))
		}
		var spaceUpdates []ContactusCountryPendingUpdate
		if spaceUpdates, err = contactusCountryUpdater.CollectUserContactCountryUpdates(ctx, tx, coretypes.SpaceID(spaceID), userID, request.CountryID); err != nil {
			return fmt.Errorf("failed to collect contactus updates for space %s: %w", spaceID, err)
		}
		pendingUpdates = append(pendingUpdates, spaceUpdates...)
	}

	if len(pendingUpdates) > 0 {
		if err = contactusCountryUpdater.ApplyUserContactCountryUpdates(ctx, tx, pendingUpdates); err != nil {
			return fmt.Errorf("failed to apply contactus updates: %w", err)
		}
	}
	return
}

// IsUnknownCountryID checks if countryID is empty or "--" - TODO: move next to dbmodels.UnknownCountryID
func IsUnknownCountryID(countryID string) bool {
	return countryID == "" || countryID == with.UnknownCountryID
}
