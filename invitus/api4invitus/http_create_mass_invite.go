package api4invitus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var (
	createMassInviteFunc = facade4invitus.CreateMassInvite
	newMassInvitePin     = facade4invitus.NewLinkInvitePin
)

// httpPostCreateMassInvite is an API endpoint to create a mass-invite
func httpPostCreateMassInvite(w http.ResponseWriter, r *http.Request) {

	var request facade4invitus.CreateMassInviteRequest
	ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}

	// The server mints the PIN: a caller-chosen one could be as weak as it likes.
	if request.Invite.Pin, err = newMassInvitePin(); err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}

	var response facade4invitus.CreateInviteResponse
	response, err = createMassInviteFunc(ctx, request, func() dbmodels.RemoteClientInfo {
		return apicore.GetRemoteClientInfo(r)
	})

	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, response)
}
