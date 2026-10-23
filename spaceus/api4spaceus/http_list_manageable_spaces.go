package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// httpPostListManageableSpaces answers "which of my Spaces already run this
// product?" — the question every registration form asks before offering to
// register a new one, so an operator who already has a venue is not pushed into
// registering a second.
//
// It generalises Competios' ListEventOwnerSpaces so each product stops writing
// its own resolve-or-create logic (kids-club and rsvp-express each wrote a
// different one). Two things are deliberately NOT taken from the request: the
// required role, and whether a Space counts as ordinary. A browser that could
// choose its own role filter could enumerate Spaces it may not manage.
func httpPostListManageableSpaces(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.ListManageableSpacesRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusOK,
		func(ctx facade.ContextWithUser) (any, error) {
			// "member" is the content-management privilege on an operator
			// Space: any staff member may manage the venue's content, while
			// "owner" is reserved for membership changes and critical
			// settings (Competios decision 0009). A Space creator always holds
			// member, so this never excludes the person who registered it.
			spaces, err := listActiveOrdinarySpacesForRoles(ctx, request.ExtensionID, []string{const4contactus.SpaceMemberRoleMember})
			if err != nil {
				return nil, err
			}
			if spaces == nil {
				spaces = []contract4spaceus.ManagedSpace{}
			}
			return dto4spaceus.ListManageableSpacesResponse{Spaces: spaces}, nil
		})
}

var listActiveOrdinarySpacesForRoles = func(ctx facade.ContextWithUser, extensionID coretypes.ExtID, roles []string) ([]contract4spaceus.ManagedSpace, error) {
	return facade4spaceus.NewCurrentManagedSpaceDirectory().
		ListActiveOrdinarySpacesForRoles(ctx, extensionID, roles)
}

