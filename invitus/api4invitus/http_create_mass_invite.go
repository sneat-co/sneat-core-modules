package api4invitus

import (
	"net/http"
	"slices"
	"strings"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

var createMassInviteFunc = facade4invitus.CreateMassInvite

// productMessages start the message of an invite that a game makes. These games
// have no target type.
var productMessages = []string{"poker:", "preferans:"}

// productField names the field that makes an invite one of a product, or returns
// "". Products make their invites in process, so the public route takes none of
// them.
func productField(invite dbo4invitus.InviteDbo) string {
	switch {
	case invite.Product != "":
		return "invite.product"
	case invite.TargetType != "" || len(invite.TargetIDs) > 0:
		return "invite.targetType"
	case slices.ContainsFunc(productMessages, func(start string) bool { return strings.HasPrefix(invite.Message, start) }):
		return "invite.message"
	}
	return ""
}

// httpPostCreateMassInvite is an API endpoint to create a mass-invite
func httpPostCreateMassInvite(w http.ResponseWriter, r *http.Request) {

	var request facade4invitus.CreateMassInviteRequest
	ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}

	if field := productField(request.Invite); field != "" {
		apicore.ReturnJSON(ctx, w, r, http.StatusBadRequest,
			validation.NewErrBadRequestFieldValue(field, "can not be set through this endpoint"), nil)
		return
	}

	var response facade4invitus.CreateInviteResponse
	response, err = createMassInviteFunc(ctx, request, func() dbmodels.RemoteClientInfo {
		return apicore.GetRemoteClientInfo(r)
	})

	apicore.ReturnJSON(ctx, w, r, http.StatusCreated, err, response)
}
