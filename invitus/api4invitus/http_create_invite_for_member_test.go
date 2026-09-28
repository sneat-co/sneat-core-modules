package api4invitus

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// The GET link endpoint failed validation on every request because the
// handler set To.ContactID but not the embedded ContactRequest.ContactID —
// and returned a bare id string while the published web client expects
// {invite: {id, pin}} (without the pin no join link can be composed). This
// test pins both parts of the contract.
func TestGetOrCreateInviteLink(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFacade := createOrReuseInviteToContact
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		createOrReuseInviteToContact = prevFacade
	})
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "unit-test-user"}, nil
	}

	var got facade4invitus.InviteContactRequest
	createOrReuseInviteToContact = func(ctx facade.ContextWithUser, request facade4invitus.InviteContactRequest, remoteClient func() dbmodels.RemoteClientInfo) (facade4invitus.CreateInviteResponse, error) {
		got = request
		if remoteClient != nil {
			_ = remoteClient()
		}
		var resp facade4invitus.CreateInviteResponse
		resp.Invite = facade4invitus.NewInviteEntryWithDbo("inv1", &dbo4invitus.InviteDbo{Pin: "246810"})
		return resp, nil
	}
	_ = got

	// `member=` — the alias the published web client sends (contact= works too).
	req := httptest.NewRequest(http.MethodGet, "/v0/invites/invite_link_for_member?space=s1&member=c1", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	http.HandlerFunc(httpGetOrCreateInviteLink).ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rr.Code, rr.Body.String())
	}
	if got.ContactID != "c1" || got.To.ContactID != "c1" {
		t.Fatalf("ContactID must be set on BOTH the request (%q) and To (%q)", got.ContactID, got.To.ContactID)
	}
	if got.To.Channel != "link" {
		t.Fatalf("channel = %q, want link", got.To.Channel)
	}
	var body struct {
		Invite struct {
			ID  string `json:"id"`
			Pin string `json:"pin"`
		} `json:"invite"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Invite.ID != "inv1" || body.Invite.Pin != "246810" {
		t.Fatalf("body = %+v, want invite {id: inv1, pin: 246810}", body)
	}
}
