package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// renameSpace is a seam for handler tests.
var renameSpace = facade4spaceus.RenameSpace

// httpPostUpdateSpaceTitle renames a Space. Refusals answer 403 (not an owner
// or admin) or 400, for example for a personal or an archived Space.
func httpPostUpdateSpaceTitle(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.UpdateSpaceTitleRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, renameSpace(ctx, request)
		})
}
