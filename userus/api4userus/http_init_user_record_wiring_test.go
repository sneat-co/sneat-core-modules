package api4userus

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/person"
)

const initUserRecordRoute = "POST /v0/users/init_user_record"

// registeredInitHandler returns the init_user_record handler a route composition registers.
func registeredInitHandler(t *testing.T, compose func(extension.HTTPHandleFunc) error) http.HandlerFunc {
	t.Helper()
	handlers := map[string]http.HandlerFunc{}
	if err := compose(func(method, path string, handler http.HandlerFunc) { handlers[method+" "+path] = handler }); err != nil {
		t.Fatal(err)
	}
	handler := handlers[initUserRecordRoute]
	if handler == nil {
		t.Fatalf("composition did not register %s", initUserRecordRoute)
	}
	return handler
}

type initFacadeCall struct {
	called         bool
	defaultSpaces  bool
	registrationID string
	referralCodes  dto4userus.ReferralCodes
}

// stubInitFacade records what the handler asks the facade for, without a database.
func stubInitFacade(t *testing.T) *initFacadeCall {
	t.Helper()
	origVerify, origCreate := apicore.VerifyRequestAndCreateUserContext, createUserRecordsFromClient
	t.Cleanup(func() {
		apicore.VerifyRequestAndCreateUserContext, createUserRecordsFromClient = origVerify, origCreate
	})
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, _ verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}
	got := &initFacadeCall{}
	createUserRecordsFromClient = func(_ facade.ContextWithUser, _ dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, codes dto4userus.ReferralCodes) (facade4auth.CreateUserWorkerParams, error) {
		*got = initFacadeCall{called: true, defaultSpaces: isCreateDefaultSpaces, registrationID: appID, referralCodes: codes}
		user := dbo4userus.NewUserEntry("u1")
		user.Data.Type = briefs4contactus.ContactTypePerson
		user.Data.Status = "active"
		user.Data.Gender = "male"
		user.Data.AgeGroup = "adult"
		user.Data.Names = &person.NameFields{FirstName: "Alice"}
		user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
		return facade4auth.CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: user}}, nil
	}
	return got
}

func postInit(handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	res := httptest.NewRecorder()
	handler(res, httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(body)))
	return res
}

// B1a wiring: every route composition registers the handler that matches its binding. A host bound to
// AskStage passes "askstage" and no default Spaces whatever the body says; an unbound host passes no app.
func TestInitUserRecordRouteCompositionBindsTheApp(t *testing.T) {
	for _, tc := range []struct {
		name              string
		compose           func(extension.HTTPHandleFunc) error
		wantApp           string
		wantDefaultSpaces bool
	}{
		{name: "RegisterHttpRoutesForApp_askstage", compose: func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesForApp(h, "askstage") }, wantApp: "askstage"},
		{name: "RegisterHttpRoutesWithOptions_askstage", compose: func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesWithOptions(h, "askstage", "") }, wantApp: "askstage"},
		{name: "RegisterHttpRoutesForApp_datatug", compose: func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesForApp(h, "datatug") }, wantApp: "datatug", wantDefaultSpaces: true},
		{name: "RegisterHttpRoutes_unbound", compose: func(h extension.HTTPHandleFunc) error { RegisterHttpRoutes(h); return nil }, wantDefaultSpaces: true},
		{name: "RegisterHttpRoutesWithOptions_unbound", compose: func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesWithOptions(h, "", "") }, wantDefaultSpaces: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stubInitFacade(t)
			handler := registeredInitHandler(t, tc.compose)
			// The body names other apps: the binding (or its absence) must win over every one of them.
			for _, body := range []string{`{}`, `{"appId":"askstage"}`, `{"appId":"datatug"}`} {
				*got = initFacadeCall{}
				res := postInit(handler, body)
				if res.Code != http.StatusOK {
					t.Errorf("body %s: status %d: %s", body, res.Code, res.Body.String())
				}
				if !got.called || got.registrationID != tc.wantApp || got.defaultSpaces != tc.wantDefaultSpaces {
					t.Errorf("body %s: facade got app=%q defaultSpaces=%v, want app=%q defaultSpaces=%v",
						body, got.registrationID, got.defaultSpaces, tc.wantApp, tc.wantDefaultSpaces)
				}
			}
		})
	}
}

// An unknown body appId answers 400 on the unbound and the bound route, and reaches no facade.
func TestInitUserRecordUnknownBodyAppIDIsBadRequest(t *testing.T) {
	for name, compose := range map[string]func(extension.HTTPHandleFunc) error{
		"unbound":        func(h extension.HTTPHandleFunc) error { RegisterHttpRoutes(h); return nil },
		"bound_askstage": func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesForApp(h, "askstage") },
	} {
		t.Run(name, func(t *testing.T) {
			got := stubInitFacade(t)
			res := postInit(registeredInitHandler(t, compose), `{"appId":"not-a-catalog-app"}`)
			if res.Code != http.StatusBadRequest || got.called {
				t.Errorf("status=%d facadeCalled=%v body=%s, want 400 and no facade call", res.Code, got.called, res.Body.String())
			}
			if !strings.Contains(res.Body.String(), "appId") {
				t.Errorf("400 body does not name the appId field: %s", res.Body.String())
			}
		})
	}
}

// The presented referral codes reach the facade as decoded; invalid ones fail
// the request before any facade call.
func TestInitUserRecordPassesReferralCodes(t *testing.T) {
	got := stubInitFacade(t)
	handler := registeredInitHandler(t, func(h extension.HTTPHandleFunc) error { return RegisterHttpRoutesForApp(h, "askstage") })
	code := "mi_" + strings.Repeat("a", 32)
	res := postInit(handler, `{"referralCodes":[{"code":"`+code+`","source":"x","at":"2026-11-18T09:00:00Z"}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status %d: %s", res.Code, res.Body.String())
	}
	if len(got.referralCodes) != 1 || got.referralCodes[0].Code != code || got.referralCodes[0].Source != "x" {
		t.Fatalf("facade got referral codes %+v", got.referralCodes)
	}
	*got = initFacadeCall{}
	res = postInit(handler, `{"referralCodes":[{"code":"mi_short","at":"2026-11-18T09:00:00Z"}]}`)
	if res.Code != http.StatusBadRequest || got.called {
		t.Fatalf("an invalid code: status %d, facade called %v", res.Code, got.called)
	}
}
