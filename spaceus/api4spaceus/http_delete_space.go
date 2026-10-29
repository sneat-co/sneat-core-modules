package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// deleteSpace is a seam for handler tests.
var deleteSpace = facade4spaceus.DeleteSpace

// httpPostDeleteSpace deletes a group Space whose owner is its only user.
// Refusals answer 403 (not the owner) or 400 with a space_delete_* code.
func httpPostDeleteSpace(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.SpaceRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, deleteSpace(ctx, request)
		})
}
