package api4invitus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

var createMassInviteFunc = facade4invitus.CreateMassInvite

// httpPostCreateMassInvite is an API endpoint to create a mass-invite
func httpPostCreateMassInvite(w http.ResponseWriter, r *http.Request) {

	var request facade4invitus.CreateMassInviteRequest
	ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}

	// The public route never binds an invite to a product: Product is set only
	// by in-process product code, so a client-supplied value is refused.
	if request.Invite.Product != "" {
		apicore.ReturnJSON(ctx, w, r, http.StatusBadRequest,
			validation.NewErrBadRequestFieldValue("invite.product", "can not be set through this endpoint"), nil)
		return
	}

	var response facade4invitus.CreateInviteResponse
	response, err = createMassInviteFunc(ctx, request, func() dbmodels.RemoteClientInfo {
		return apicore.GetRemoteClientInfo(r)
	})

	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, response)
}
