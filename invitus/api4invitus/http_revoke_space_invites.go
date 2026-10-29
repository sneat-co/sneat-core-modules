package api4invitus

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// revokeSpaceInvites is a seam for handler tests.
var revokeSpaceInvites = facade4invitus.RevokeSpaceInvites

// httpPostRevokeSpaceInvites revokes one pending invite (inviteID set) or every
// pending invite of a Space (inviteID omitted). Owner only.
func httpPostRevokeSpaceInvites(w http.ResponseWriter, r *http.Request) {
	var request facade4invitus.RevokeSpaceInvitesRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusOK,
		func(ctx facade.ContextWithUser) (any, error) {
			return revokeSpaceInvites(ctx, request)
		})
}
