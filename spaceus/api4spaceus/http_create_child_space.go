package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// httpPostCreateChildSpace creates a child Space (a club's team) under a Space
// the caller is a member of. Type and module markers are inherited from the
// parent — the request cannot name them.
func httpPostCreateChildSpace(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.CreateChildSpaceRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusCreated,
		func(ctx facade.ContextWithUser) (any, error) {
			return createChildSpace(ctx, request)
		})
}

var createChildSpace = facade4spaceus.CreateChildSpace

