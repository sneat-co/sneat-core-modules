package api4invitus

import (
	"errors"
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/strongo/logus"
)

var claimPersonalInvite = facade4invitus.ClaimPersonalInvite

// httpPostClaimPersonalInvite is an API endpoint that marks a personal invite as accepted
func httpPostClaimPersonalInvite(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
	if err != nil {
		return
	}

	var request facade4invitus.ClaimPersonalInviteRequest
	if err = apicore.DecodeRequestBody(w, r, &request); err != nil {
		return
	}

	request.RemoteClient = apicore.GetRemoteClientInfo(r)

	// Public route: it never passes facade4invitus.AllowGate, so a
	// product-gated invite is refused here (403) and stays claimable only
	// in-process by the product that owns its gate.
	_, err = claimPersonalInvite(ctx, request)
	if tries4invitus.Refuse(w, err) {
		return
	}

	if errors.Is(err, facade4invitus.ErrInviteGated) {
		// Answer with the bare sentinel so the response message starts with
		// the stable code "invite_gated" however the transaction wrapped it;
		// the full chain goes to the log first.
		logus.Warningf(ctx, "httpPostClaimPersonalInvite: gated invite refused: %v", err)
		err = facade4invitus.ErrInviteGated
	}

	apicore.IfNoErrorReturnOK(ctx, w, r, err)
}
