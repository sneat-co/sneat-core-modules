package api4invitus

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/httpserver"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubInviteFacade replaces the facade seam with one that always fails with
// err, and restores the previous wiring afterwards.
func stubInviteFacade(t *testing.T, err error) {
	t.Helper()
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFacade := createOrReuseInviteToContact
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		createOrReuseInviteToContact = prevFacade
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "unit-test-user"}, nil
	}
	createOrReuseInviteToContact = func(facade.ContextWithUser, facade4invitus.InviteContactRequest, func() dbmodels.RemoteClientInfo) (facade4invitus.CreateInviteResponse, error) {
		return facade4invitus.CreateInviteResponse{}, err
	}
}

func postCreateInviteForMember(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	body := new(bytes.Buffer)
	require.NoError(t, json.NewEncoder(body).Encode(facade4invitus.InviteContactRequest{
		ContactRequest: facade4invitus.ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"},
			ContactID:    "invitee1",
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "invitee@example.com",
			ContactID: "invitee1",
		}},
		MemberRole: "owner",
	}))
	req := httptest.NewRequest(http.MethodPost, "/v0/invites/create_invite_for_member", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	http.HandlerFunc(httpPostCreateOrReuseInviteForMember).ServeHTTP(rr, req)
	return rr
}

func getInviteLinkForMember(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet,
		"/v0/invites/invite_link_for_member?space=space1&member=invitee1&memberRole=owner", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	http.HandlerFunc(httpGetOrCreateInviteLink).ServeHTTP(rr, req)
	return rr
}

// TestInviteRoleRefusalAnswers403 closes review finding 5 at the level the
// finding is actually about: the HTTP status a browser sees.
//
// The role cap originally wrapped facade.ErrUnauthorized, and both its doc
// comment and its test claimed "so the route answers 403 rather than 500". It
// answered 401. That is not cosmetic: SPAs treat 401 as "token expired", so a
// member who tried to over-grant was SIGNED OUT instead of being shown a
// refusal. The unit test asserted only ErrorIs(err, ErrUnauthorized) and never
// looked at a status code, which is exactly how the wrong claim survived.
//
// This test asserts the REAL status on both live routes, so neither the
// sentinel nor the sneat-go-core pin can regress silently. The pin matters as
// much as the sentinel: httpserver.IsForbiddenError first exists in
// sneat-go-core v0.67.4, and on the previous pin (v0.67.2) ErrForbidden had no
// mapping at all and fell through to 500 -- worse than the 401 it replaced.
func TestInviteRoleRefusalAnswers403(t *testing.T) {
	// The REAL refusal the cap produces, taken from the policy function itself
	// rather than hand-built here -- otherwise this test would keep passing if
	// the production sentinel regressed to ErrUnauthorized.
	refusal := facade4invitus.ValidateGrantableSpaceMemberRole(
		[]const4contactus.SpaceMemberRole{const4contactus.SpaceMemberRoleMember},
		const4contactus.SpaceMemberRoleOwner)
	require.Error(t, refusal, "precondition: a member must not be able to grant owner")

	t.Run("POST create_invite_for_member", func(t *testing.T) {
		stubInviteFacade(t, refusal)
		rr := postCreateInviteForMember(t)
		assert.Equal(t, http.StatusForbidden, rr.Code,
			"a role-cap refusal must be 403 Forbidden, not 401 (signs the SPA out) or 500: %s", rr.Body.String())
	})

	t.Run("GET invite_link_for_member", func(t *testing.T) {
		stubInviteFacade(t, refusal)
		rr := getInviteLinkForMember(t)
		assert.Equal(t, http.StatusForbidden, rr.Code,
			"the link route returns errors via apicore.ReturnError and must map ErrForbidden the same way: %s", rr.Body.String())
	})

	t.Run("contrast: ErrUnauthorized still answers 401", func(t *testing.T) {
		// The behaviour the cap used to produce, pinned so the difference this
		// fix makes is visible rather than asserted in prose.
		stubInviteFacade(t, fmt.Errorf("%w: not a member of the space", facade.ErrUnauthorized))
		rr := postCreateInviteForMember(t)
		assert.Equal(t, http.StatusUnauthorized, rr.Code,
			"ErrUnauthorized is the sentinel that yields 401 -- which is why a policy refusal must not use it")
	})
}

// TestInviteClaimedByAnotherIsForbiddenNot500 pins an incidental fix that
// rides along with the sneat-go-core v0.67.4 bump.
//
// ErrInviteClaimedByAnother has wrapped facade.ErrForbidden since it was
// written, but no released sneat-go-core mapped that sentinel to a status, so
// httpserver.HandleError fell through to its default: this refusal has been
// answering 500 Internal Server Error in production, and paging as an error
// via monitoring.CaptureError. The bump makes it a 403.
func TestInviteClaimedByAnotherIsForbiddenNot500(t *testing.T) {
	require.True(t, httpserver.IsForbiddenError(facade4invitus.ErrInviteClaimedByAnother),
		"ErrInviteClaimedByAnother must be recognised as a forbidden error")

	req := httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	// The exact call the claim route makes: apicore.IfNoErrorReturnOK ->
	// httpserver.HandleError.
	apicore.IfNoErrorReturnOK(req.Context(), rr, req, facade4invitus.ErrInviteClaimedByAnother)
	assert.Equal(t, http.StatusForbidden, rr.Code,
		"claiming someone else's invite is a refusal, not a server fault: %s", rr.Body.String())
}
