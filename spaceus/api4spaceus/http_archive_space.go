package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// archiveSpace and restoreSpace are seams for handler tests.
var (
	archiveSpace = facade4spaceus.ArchiveSpace
	restoreSpace = facade4spaceus.RestoreSpace
)

// httpPostArchiveSpace archives a Space. Refusals answer 403 (not an owner or
// admin) or 400, for example for a personal Space.
func httpPostArchiveSpace(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.SpaceRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, archiveSpace(ctx, request)
		})
}

// httpPostRestoreSpace makes an archived Space active again.
func httpPostRestoreSpace(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.SpaceRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, restoreSpace(ctx, request)
		})
}
