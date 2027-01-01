package api4invitus

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestRegisterHttpRoutes(t *testing.T) {
	routes := make(map[string]http.HandlerFunc)
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) {
		routes[method+" "+path] = handler
	})
	expected := []string{
		"POST /v0/invites/create_invite_for_member",
		"GET /v0/invites/invite_link_for_member",
		"GET /v0/invites/personal_invite",
		"POST /v0/invites/create_mass_invite",
		"POST /v0/invites/accept_personal_invite",
		"POST /v0/invites/decline_personal_invite",
		"POST /v0/invites/revoke_space_invites",
	}
	for _, exp := range expected {
		if _, ok := routes[exp]; !ok {
			t.Errorf("missing route %s", exp)
		}
	}
}

func TestHttpPostClaimPersonalInvite(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevClaim := claimPersonalInvite
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		claimPersonalInvite = prevClaim
	})

	// 1. Auth failure
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return nil, errors.New("auth failed")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", strings.NewReader(`{}`))
	httpPostClaimPersonalInvite(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// 2. Decode failure
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", strings.NewReader(`invalid json`))
	httpPostClaimPersonalInvite(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}

	// 3. Claim failure
	claimPersonalInvite = func(ctx facade.ContextWithUser, request facade4invitus.ClaimPersonalInviteRequest) (facade4invitus.ClaimPersonalInviteResponse, error) {
		return facade4invitus.ClaimPersonalInviteResponse{}, errors.New("claim failed")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", strings.NewReader(`{"spaceID":"s1","inviteID":"i1","operation":"accept","pin":"123456"}`))
	httpPostClaimPersonalInvite(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Gated invite: the public route answers 403 with the stable code,
	// however deeply the transaction wrapped the refusal.
	for _, path := range []string{"/v0/invites/accept_personal_invite", "/v0/invites/decline_personal_invite"} {
		claimPersonalInvite = func(ctx facade.ContextWithUser, request facade4invitus.ClaimPersonalInviteRequest) (facade4invitus.ClaimPersonalInviteResponse, error) {
			return facade4invitus.ClaimPersonalInviteResponse{}, fmt.Errorf("contacts tx: %w", facade4invitus.ErrInviteGated)
		}
		w = httptest.NewRecorder()
		r = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"spaceID":"s1","inviteID":"i1","operation":"accept","pin":"123456"}`))
		httpPostClaimPersonalInvite(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: expected 403 for a gated invite, got %d: %s", path, w.Code, w.Body.String())
		}
		var body struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: response is not JSON: %v: %s", path, err, w.Body.String())
		}
		if !strings.HasPrefix(body.Error.Message, "forbidden: "+facade4invitus.InviteGatedCode+":") {
			t.Fatalf("%s: expected the message to lead with the %q code, got %q", path, facade4invitus.InviteGatedCode, body.Error.Message)
		}
	}

	// 5. Too many wrong tries
	claimPersonalInvite = func(facade.ContextWithUser, facade4invitus.ClaimPersonalInviteRequest) (facade4invitus.ClaimPersonalInviteResponse, error) {
		return facade4invitus.ClaimPersonalInviteResponse{}, &tries4invitus.LimitedError{Wait: time.Minute}
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", strings.NewReader(`{"spaceID":"s1","inviteID":"i1","operation":"accept","pin":"123456"}`))
	httpPostClaimPersonalInvite(w, r)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected 429, got %d: %s", w.Code, w.Body.String())
	}

	// 6. Success
	claimPersonalInvite = func(ctx facade.ContextWithUser, request facade4invitus.ClaimPersonalInviteRequest) (facade4invitus.ClaimPersonalInviteResponse, error) {
		return facade4invitus.ClaimPersonalInviteResponse{}, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/accept_personal_invite", strings.NewReader(`{"spaceID":"s1","inviteID":"i1","operation":"accept","pin":"123456"}`))
	httpPostClaimPersonalInvite(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHttpGetPersonal(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevGet := getPersonal
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		getPersonal = prevGet
	})

	// 1. Auth failure
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return nil, errors.New("auth failed")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v0/invites/personal_invite?spaceID=s1&inviteID=i1", strings.NewReader("{}"))
	httpGetPersonal(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// 2. Facade error
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	getPersonal = func(ctx facade.ContextWithUser, request facade4invitus.GetPersonalInviteRequest) (facade4invitus.PersonalInviteResponse, error) {
		return facade4invitus.PersonalInviteResponse{}, errors.New("not found")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/personal_invite?spaceID=s1&inviteID=i1", strings.NewReader("{}"))
	httpGetPersonal(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}

	// 3. Too many wrong tries
	getPersonal = func(facade.ContextWithUser, facade4invitus.GetPersonalInviteRequest) (facade4invitus.PersonalInviteResponse, error) {
		return facade4invitus.PersonalInviteResponse{}, &tries4invitus.LimitedError{Wait: time.Minute}
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/personal_invite?spaceID=s1&inviteID=i1", strings.NewReader("{}"))
	httpGetPersonal(w, r)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", w.Code)
	}

	// 4. Success
	getPersonal = func(ctx facade.ContextWithUser, request facade4invitus.GetPersonalInviteRequest) (facade4invitus.PersonalInviteResponse, error) {
		return facade4invitus.PersonalInviteResponse{}, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/personal_invite?spaceID=s1&inviteID=i1", strings.NewReader("{}"))
	httpGetPersonal(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestHttpPostCreateOrReuseInviteForMember(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFacade := createOrReuseInviteToContact
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		createOrReuseInviteToContact = prevFacade
	})

	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}

	// 1. Channel is "link" -> ErrBadRequest
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v0/invites/create_invite_for_member", strings.NewReader(`{"spaceID":"s1","contactID":"c1","to":{"contactID":"c1","channel":"link"}}`))
	httpPostCreateOrReuseInviteForMember(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Facade error
	createOrReuseInviteToContact = func(ctx facade.ContextWithUser, request facade4invitus.InviteContactRequest, remoteClient func() dbmodels.RemoteClientInfo) (facade4invitus.CreateInviteResponse, error) {
		return facade4invitus.CreateInviteResponse{}, errors.New("facade error")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/create_invite_for_member", strings.NewReader(`{"spaceID":"s1","contactID":"c1","to":{"contactID":"c1","channel":"email","address":"test@example.com"}}`))
	httpPostCreateOrReuseInviteForMember(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", w.Code)
	}

	// 3. Success
	createOrReuseInviteToContact = func(ctx facade.ContextWithUser, request facade4invitus.InviteContactRequest, remoteClient func() dbmodels.RemoteClientInfo) (facade4invitus.CreateInviteResponse, error) {
		if remoteClient != nil {
			_ = remoteClient()
		}
		var resp facade4invitus.CreateInviteResponse
		resp.Invite = facade4invitus.NewInviteEntryWithDbo("inv1", &dbo4invitus.InviteDbo{Pin: "123456"})
		return resp, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/create_invite_for_member", strings.NewReader(`{"spaceID":"s1","contactID":"c1","to":{"contactID":"c1","channel":"email","address":"test@example.com"}}`))
	httpPostCreateOrReuseInviteForMember(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d", w.Code)
	}
}

func TestHttpGetOrCreateInviteLink_Errors(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFacade := createOrReuseInviteToContact
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		createOrReuseInviteToContact = prevFacade
	})

	// 1. Missing space
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/v0/invites/invite_link_for_member", nil)
	httpGetOrCreateInviteLink(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing space, got %d", w.Code)
	}

	// 2. Missing contact/member
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/invite_link_for_member?space=s1", nil)
	httpGetOrCreateInviteLink(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing contact, got %d", w.Code)
	}

	// 3. Auth error
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return nil, errors.New("auth failed")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/invite_link_for_member?space=s1&contact=c1", nil)
	httpGetOrCreateInviteLink(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for auth failure, got %d", w.Code)
	}

	// 4. Facade error
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	createOrReuseInviteToContact = func(ctx facade.ContextWithUser, request facade4invitus.InviteContactRequest, remoteClient func() dbmodels.RemoteClientInfo) (facade4invitus.CreateInviteResponse, error) {
		return facade4invitus.CreateInviteResponse{}, errors.New("create error")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodGet, "/v0/invites/invite_link_for_member?space=s1&contact=c1", nil)
	httpGetOrCreateInviteLink(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 for facade error, got %d", w.Code)
	}
}

func TestHttpPostCreateMassInvite_Errors(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFunc := createMassInviteFunc
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		createMassInviteFunc = prevFunc
	})

	// 1. Auth error
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return nil, errors.New("auth error")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v0/invites/create_mass_invite", strings.NewReader(`{}`))
	httpPostCreateMassInvite(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", w.Code)
	}

	// 2. Facade error
	apicore.GetAuthTokenFromHttpRequest = func(r *http.Request, authRequired bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "u1"}, nil
	}
	createMassInviteFunc = func(ctx facade.ContextWithUser, request facade4invitus.CreateMassInviteRequest, _ func() dbmodels.RemoteClientInfo) (response facade4invitus.CreateInviteResponse, err error) {
		return response, errors.New("mass invite error")
	}
	var invite dbo4invitus.InviteDbo
	invite.Type = dbo4invitus.InviteTypeMass
	invite.Channel = "email"
	invite.Roles = []string{"contributor"}
	invite.From = dbo4invitus.InviteFrom{
		InviteContact: dbo4invitus.InviteContact{
			Channel:   "email",
			Address:   "from@example.com",
			Title:     "From Title",
			ContactID: "f1",
			UserID:    "u1",
		},
	}
	invite.FromUserID = "u1"
	invite.SpaceID = "unit-test"
	invite.Space = &dbo4invitus.InviteSpace{
		Type:  coretypes.SpaceTypeFamily,
		Title: "Unit Test",
	}
	invite.Created.Client.HostOrApp = "unit-test"
	invite.Created.Client.RemoteAddr = "127.0.0.1"
	invite.CreatedAt = time.Now()
	invite.Status = dbo4invitus.InviteStatusPending
	invite.Pin = "123456"

	b, _ := json.Marshal(facade4invitus.CreateMassInviteRequest{Invite: invite})
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/invites/create_mass_invite", bytes.NewReader(b))
	httpPostCreateMassInvite(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d: %s", w.Code, w.Body.String())
	}
}
