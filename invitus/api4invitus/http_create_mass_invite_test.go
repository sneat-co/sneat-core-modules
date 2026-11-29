package api4invitus

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestCreateMassInvite(t *testing.T) {
	const spaceID = "unit-test"
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "email"
	invite.Roles = []string{
		"contributor",
		"test-role1",
	}
	invite.From = dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "from@example.com",
			Title:     "From Title",
			ContactID: "f1",
			UserID:    "u1",
		},
	}
	//invite.To = &dbo4invitus.InviteTo{
	//	Channel:      "email",
	//	Address:      "to@example.com",
	//	Title:        "To Title",
	//	ToSpaceContactID: "t1",
	//}
	invite.FromUserID = "u1"
	invite.SpaceID = spaceID
	invite.Space = &dbo4invitus.InviteSpace{
		Type:  coretypes.SpaceTypeFamily,
		Title: "Unit Test",
	}
	invite.Created.Client.HostOrApp = "unit-test"
	invite.Created.Client.RemoteAddr = "127.0.0.1"
	invite.CreatedAt = time.Now()
	invite.From.UserID = "u1"
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "123456"

	buffer := new(bytes.Buffer)
	encoder := json.NewEncoder(buffer)
	if err := encoder.Encode(facade4invitus.CreateMassInviteRequest{Invite: invite}); err != nil {
		t.Fatal(err)
	}
	//t.Log(buffer.String())

	req, err := http.NewRequest(http.MethodPost, "/api4meetingus/create-invite", buffer)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://localhost:3000")

	restoreMassInviteGlobals(t)
	createMassInviteFunc = func(ctx facade.ContextWithUser, request facade4invitus.CreateMassInviteRequest, remoteClient func() dbmodels.RemoteClientInfo) (response facade4invitus.CreateInviteResponse, err error) {
		if remoteClient != nil {
			_ = remoteClient()
		}
		response.Invite.ID = "test-id"
		return
	}

	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (token *sneatauth.Token, err error) {
		return &sneatauth.Token{UID: "unit-test-user"}, nil
	}

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(httpPostCreateMassInvite)
	handler.ServeHTTP(rr, req)

	responseBody := rr.Body.String()

	if expected := http.StatusCreated; rr.Code != expected {
		t.Fatalf(
			"unexpected status: got (%d) expects (%d): %s",
			rr.Code,
			expected,
			responseBody,
		)
	}

	var response facade4invitus.CreateInviteResponse
	if err = json.NewDecoder(rr.Body).Decode(&response); err != nil {
		t.Fatal(err, responseBody)
	}
	if response.Invite.ID == "" {
		t.Fatal("Response is missing invite ID")
	}
}

// The public route never binds an invite to a product: a client-supplied
// Product is refused before any facade call.
func TestCreateMassInvite_RefusesClientSuppliedProduct(t *testing.T) {
	called := false
	restoreMassInviteGlobals(t)
	createMassInviteFunc = func(facade.ContextWithUser, facade4invitus.CreateMassInviteRequest, func() dbmodels.RemoteClientInfo) (response facade4invitus.CreateInviteResponse, err error) {
		called = true
		return
	}
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (token *sneatauth.Token, err error) {
		return &sneatauth.Token{UID: "unit-test-user"}, nil
	}
	invite := validMassInvite()
	invite.Product = "committedme"
	body, err := json.Marshal(facade4invitus.CreateMassInviteRequest{Invite: invite})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "/api4meetingus/create-invite", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	http.HandlerFunc(httpPostCreateMassInvite).ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest || called {
		t.Fatalf("status=%d called=%v body=%s", rr.Code, called, rr.Body.String())
	}
}

func TestCreateMassInvite_RefusesUnauthenticated(t *testing.T) {
	called := false
	restoreMassInviteGlobals(t)
	createMassInviteFunc = func(facade.ContextWithUser, facade4invitus.CreateMassInviteRequest, func() dbmodels.RemoteClientInfo) (response facade4invitus.CreateInviteResponse, err error) {
		called = true
		return
	}
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return nil, errors.New("no credential")
	}
	invite := validMassInvite()
	body, err := json.Marshal(facade4invitus.CreateMassInviteRequest{Invite: invite})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, "/api4meetingus/create-invite", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", "http://localhost:3000")
	rr := httptest.NewRecorder()
	http.HandlerFunc(httpPostCreateMassInvite).ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized || called {
		t.Fatalf("status=%d called=%v body=%s", rr.Code, called, rr.Body.String())
	}
}

func restoreMassInviteGlobals(t *testing.T) {
	t.Helper()
	prevFunc, prevAuth := createMassInviteFunc, apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { createMassInviteFunc, apicore.GetAuthTokenFromHttpRequest = prevFunc, prevAuth })
}

func validMassInvite() dbo4invitus.InviteDbo {
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "email"
	invite.Roles = []string{"contributor"}
	invite.From = dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{Channel: "email", Address: "from@example.com", Title: "From Title", ContactID: "f1", UserID: "u1"}}
	invite.FromUserID = "u1"
	invite.SpaceID = "unit-test"
	invite.Space = &dbo4invitus.InviteSpace{Type: coretypes.SpaceTypeFamily, Title: "Unit Test"}
	invite.Created.Client.HostOrApp = "unit-test"
	invite.Created.Client.RemoteAddr = "127.0.0.1"
	invite.CreatedAt = time.Now()
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "123456"
	return invite
}
