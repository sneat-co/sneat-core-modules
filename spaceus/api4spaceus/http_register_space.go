package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// httpPostRegisterSpace registers a Space for one extension — the single
// endpoint every product's registration form posts to, on school-portal.app,
// gametable.space, noticeboard.cc and sneat.club alike.
//
// It supersedes each product's own registration path. Note that the request
// carries no Space type: that comes from the extension's registration profile,
// so a client cannot ask for a type the extension does not own. See sneat-specs
// decision 0006.
func httpPostRegisterSpace(w http.ResponseWriter, r *http.Request) {
	var request dto4spaceus.RegisterSpaceRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusCreated,
		func(ctx facade.ContextWithUser) (any, error) {
			return registerSpace(ctx, request)
		})
}

var registerSpace = facade4spaceus.RegisterSpace

