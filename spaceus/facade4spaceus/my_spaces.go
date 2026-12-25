package facade4spaceus

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// GetMySpaces lists the active Spaces that the caller is a member of now.
//
// The user record only supplies candidates. It can lag behind, so membership,
// title and type come from the Space records. A Space that is gone, or that the
// caller has left, is left out and not mentioned.
func GetMySpaces(ctx facade.ContextWithUser) (response dto4spaceus.MySpacesResponse, err error) {
	response.Spaces = []dto4spaceus.MySpace{}
	userID, err := authenticatedActorID(ctx)
	if err != nil {
		return response, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return response, err
	}
	user := dbo4userus.NewUserEntry(userID)
	if err = db.Get(ctx, user.Record); err != nil {
		if record.IsNotFound(err) { // signed in, but has never opened an app
			return response, nil
		}
		return response, fmt.Errorf("failed to read the user: %w", err)
	}
	var spaces []dbo4spaceus.SpaceEntry
	var records []record.Record
	for id := range user.Data.Spaces {
		if dbo4spaceus.ValidateSpaceID(coretypes.SpaceID(id)) != nil {
			continue
		}
		space := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(id))
		spaces = append(spaces, space)
		records = append(records, space.Record)
	}
	if len(records) == 0 {
		return response, nil
	}
	if err = db.GetMulti(ctx, records); err != nil {
		return response, fmt.Errorf("failed to read the user's spaces: %w", err)
	}
	for _, space := range spaces {
		if !space.Record.Exists() || space.Data.Status != dbmodels.StatusActive ||
			!slices.Contains(space.Data.UserIDs, userID) {
			continue
		}
		mySpace := dto4spaceus.MySpace{
			ID:    space.ID,
			Type:  coretypes.CanonicalSpaceType(space.Data.Type),
			Title: space.Data.Title,
		}
		if space.Data.Timezone != nil {
			mySpace.TimeZone = space.Data.Timezone.Iana
		}
		response.Spaces = append(response.Spaces, mySpace)
	}
	slices.SortFunc(response.Spaces, func(a, b dto4spaceus.MySpace) int {
		return cmp.Or(cmp.Compare(a.Title, b.Title), cmp.Compare(a.ID, b.ID))
	})
	return response, nil
}
