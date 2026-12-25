package api4spaceus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
)

var getMySpaces = facade4spaceus.GetMySpaces

// httpGetMySpaces lists the Spaces that the caller is a member of.
func httpGetMySpaces(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.Request(verify.AuthenticationRequired(true)))
	if err != nil {
		return
	}
	var response dto4spaceus.MySpacesResponse
	response, err = getMySpaces(ctx)
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, &response)
}
