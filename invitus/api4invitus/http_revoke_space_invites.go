package api4invitus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
)

// revokeSpaceInvites is a seam for handler tests.
var revokeSpaceInvites = facade4invitus.RevokeSpaceInvites

// httpPostRevokeSpaceInvites revokes one pending invite (inviteID set) or every
// pending invite of a Space (inviteID omitted). Owner only.
func httpPostRevokeSpaceInvites(w http.ResponseWriter, r *http.Request) {
	var request facade4invitus.RevokeSpaceInvitesRequest
	ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}
	response, err := revokeSpaceInvites(ctx, request)
	if tries4invitus.Refuse(w, err) {
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, response)
}
