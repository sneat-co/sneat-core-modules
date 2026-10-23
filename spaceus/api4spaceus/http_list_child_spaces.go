package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// httpPostListChildSpaces lists the child Spaces of a Space the caller is a
// member of — a club's teams page asks this. The membership check lives in the
// facade (via GetSpace), so a non-member gets unauthorized, not an empty list.
func httpPostListChildSpaces(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.ListChildSpacesRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusOK,
		func(ctx facade.ContextWithUser) (any, error) {
			spaces, err := listChildSpaces(ctx, request.SpaceID)
			if err != nil {
				return nil, err
			}
			return dto4spaceus.ListChildSpacesResponse{Spaces: spaces}, nil
		})
}

var listChildSpaces = facade4spaceus.ListChildSpaces

