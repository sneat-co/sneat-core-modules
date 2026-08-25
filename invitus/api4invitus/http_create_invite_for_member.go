package api4invitus

import (
	"fmt"
	"net/http"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/httpserver"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// createOrReuseInviteToContact is a seam for handler tests (same pattern as
// createMassInviteFunc).
var createOrReuseInviteToContact = facade4invitus.CreateOrReuseInviteToContact

// httpPostCreateOrReuseInviteForMember supports both POST & GET methods
func httpPostCreateOrReuseInviteForMember(w http.ResponseWriter, r *http.Request) {
	var request facade4invitus.InviteContactRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusCreated,
		func(ctx facade.ContextWithUser) (any, error) {
			if request.To.Channel == "link" {
				return nil, fmt.Errorf("%w: link invites should be requested via GET", facade.ErrBadRequest)
			}
			var resp facade4invitus.CreateInviteResponse
			var err error
			resp, err = createOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
				return apicore.GetRemoteClientInfo(r)
			})
			if err != nil {
				return nil, err
			}
			// Same {invite: {id, pin}} shape as the GET link endpoint — the
			// published web client's ICreatePersonalInviteResponse.
			return inviteIDAndPinResponse{
				Invite: inviteIDAndPin{ID: resp.Invite.ID, Pin: resp.Invite.Data.Pin},
			}, nil
		})
}

// httpGetOrCreateInviteLink gets or creates an invitation link
func httpGetOrCreateInviteLink(w http.ResponseWriter, r *http.Request) {
	var request facade4invitus.InviteContactRequest
	q := r.URL.Query()

	if request.SpaceID = coretypes.SpaceID(q.Get("space")); request.SpaceID == "" {
		apicore.ReturnError(r.Context(), w, r, validation.NewErrRequestIsMissingRequiredField("space"))
		// TODO(deprecate): httpserver.HandleError(nil, validation.NewErrRequestIsMissingRequiredField("space"), "httpGetOrCreateInviteLink", w, r)
		return
	}
	// The published web client sends the contact id as `member` (a member IS a
	// contact-in-space); accept both spellings.
	if request.To.ContactID = q.Get("contact"); request.To.ContactID == "" {
		request.To.ContactID = q.Get("member")
	}
	if request.To.ContactID == "" {
		apicore.ReturnError(r.Context(), w, r, validation.NewErrRequestIsMissingRequiredField("contact"))
		return
	}
	// InviteContactRequest.Validate requires the embedded ContactRequest's
	// ContactID to be set and to MATCH To.ContactID — leaving it empty made
	// every GET link request fail validation.
	request.ContactID = request.To.ContactID

	request.To.Channel = "link"
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.Request(
		verify.AuthenticationRequired(true),
		verify.MaximumContentLength(0),
	))
	if err != nil {
		httpserver.HandleError(ctx, err, "VerifyRequestAndCreateUserContext", w, r)
		return
	}
	var resp facade4invitus.CreateInviteResponse
	resp, err = createOrReuseInviteToContact(ctx, request, func() dbmodels.RemoteClientInfo {
		return apicore.GetRemoteClientInfo(r)
	})
	if err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, inviteIDAndPinResponse{
		Invite: inviteIDAndPin{ID: resp.Invite.ID, Pin: resp.Invite.Data.Pin},
	})
}

// inviteIDAndPinResponse is the shape the published web client
// (ICreatePersonalInviteResponse) has always expected: {invite: {id, pin}}.
// The pin is required to compose the join link (…/join/…?id=<id>#pin=<pin>);
// returning a bare id string left the caller unable to build a working link.
type inviteIDAndPinResponse struct {
	Invite inviteIDAndPin `json:"invite"`
}

type inviteIDAndPin struct {
	ID  string `json:"id"`
	Pin string `json:"pin,omitempty"`
}
