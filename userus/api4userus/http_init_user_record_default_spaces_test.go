package api4userus

import (
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
)

// N7 and B1a (ruling A): pins what the init handler asks the facade for. Only a host-bound route
// (httpInitUserRecordForApp) names the app: on it AskStage skips the default Spaces and every other app
// gets them. The unbound route ignores the request body's appId, so a client cannot choose the Space
// policy or the registration marker; it always asks for default Spaces with no app.
func TestHttpInitUserRecordDefaultSpacesPerApp(t *testing.T) {
	origVerify := apicore.VerifyRequestAndCreateUserContext
	origCreate := createUserRecordsFromClient
	defer func() {
		apicore.VerifyRequestAndCreateUserContext = origVerify
		createUserRecordsFromClient = origCreate
	}()
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}
	var gotDefaultSpaces bool
	var gotAppID string
	createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, _ dto4userus.ReferralCodes) (facade4auth.CreateUserWorkerParams, error) {
		gotDefaultSpaces, gotAppID = isCreateDefaultSpaces, appID
		user := dbo4userus.NewUserEntry("u1")
		return facade4auth.CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: user}}, nil
	}
	call := func(handler http.HandlerFunc, body string) {
		t.Helper()
		gotDefaultSpaces, gotAppID = false, "unset"
		r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(body))
		handler(httptest.NewRecorder(), r)
	}

	call(httpInitUserRecord, `{}`)
	if !gotDefaultSpaces || gotAppID != "" {
		t.Errorf("no appId: defaultSpaces=%v appID=%q, want true and empty", gotDefaultSpaces, gotAppID)
	}
	for _, app := range const4userus.RegistrationApps() {
		want := app.ID != "askstage"
		call(httpInitUserRecord, `{"appId":"`+app.ID+`"}`)
		if !gotDefaultSpaces || gotAppID != "" {
			t.Errorf("unbound route, body appId %q: defaultSpaces=%v appID=%q, want true and empty", app.ID, gotDefaultSpaces, gotAppID)
		}
		call(httpInitUserRecordForApp(app.ID), `{}`)
		if gotDefaultSpaces != want || gotAppID != app.ID {
			t.Errorf("host app %q: defaultSpaces=%v appID=%q, want %v", app.ID, gotDefaultSpaces, gotAppID, want)
		}
	}
}
