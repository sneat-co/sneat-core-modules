package api4userus

import (
	"net/http"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/strongo/strongoapp/appuser"
)

// createUserRecordsFromClient initializes the user from an untrusted client body.
// Tests replace it to cover the handler's error and success paths.
var createUserRecordsFromClient = facade4auth.CreateUserRecordsFromClient

// httpInitUserRecord sets user title
func httpInitUserRecord(w http.ResponseWriter, r *http.Request) {
	httpInitUserRecordForApp("")(w, r)
}

// authAccountHint is the auth account the client claims. It is only a hint: the user ID always comes from the
// verified token, and a missing or ID-less account is derived from that token by facade4auth.
// A claim without a provider is dropped, as the account could not be told apart from a malformed one.
func authAccountHint(request dto4userus.InitUserRecordRequest) appuser.AccountKey {
	if request.AuthProvider == "" {
		return appuser.AccountKey{}
	}
	return appuser.AccountKey{
		Provider: request.AuthProvider,
		ID:       strings.ToLower(strings.TrimSpace(request.Email)),
	}
}

func httpInitUserRecordForApp(appID string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.DefaultJsonWithAuthRequired)
		if err != nil {
			return
		}
		var request dto4userus.InitUserRecordRequest
		if err = apicore.DecodeRequestBody(w, r, &request); err != nil {
			return
		}
		request.RemoteClient = apicore.GetRemoteClientInfo(r)
		registrationAppID := appID
		if registrationAppID == "" {
			registrationAppID = request.AppID
		}
		userToCreate := dto4auth.DataToCreateUser{
			AgeGroup:        request.AgeGroup,
			AuthAccount:     authAccountHint(request),
			Email:           request.Email,
			EmailIsVerified: request.EmailIsVerified,
			Gender:          request.Gender,
			IanaTimezone:    request.IanaTimezone,
			RemoteClient:    request.RemoteClient,
		}
		if request.Names != nil {
			userToCreate.Names = *request.Names
		}
		// The body is an untrusted claim about the email and the account: the facade keeps only what the verified token backs.
		// The app ID also selects the sign-up policy: an app marked NoDefaultSpaces (AskStage) gets no default Spaces
		// (the facade enforces it as well); every other caller gets them as before.
		isCreateDefaultSpaces := const4userus.CreatesDefaultSpacesOnSignUp(registrationAppID)
		params, err := createUserRecordsFromClient(ctx, userToCreate, isCreateDefaultSpaces, registrationAppID)
		if err != nil {
			apicore.ReturnError(ctx, w, r, err)
			return
		}
		apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, params.User.Data)
	}
}
