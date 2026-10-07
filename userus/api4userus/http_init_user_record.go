package api4userus

import (
	"net/http"
	"strings"

	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/strongo/strongoapp/appuser"
)

// httpInitUserRecord sets user title
func httpInitUserRecord(w http.ResponseWriter, r *http.Request) {
	httpInitUserRecordForApp("")(w, r)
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
		var params facade4auth.CreateUserWorkerParams
		userToCreate := dto4auth.DataToCreateUser{
			AuthAccount: appuser.AccountKey{
				Provider: request.AuthProvider,
				ID:       strings.ToLower(strings.TrimSpace(request.Email)),
			},
			Email:           request.Email,
			EmailIsVerified: request.EmailIsVerified,
			IanaTimezone:    request.IanaTimezone,
			RemoteClient:    request.RemoteClient,
		}
		if request.Names != nil {
			userToCreate.Names = *request.Names
		}
		if registrationAppID == "" {
			params, err = facade4auth.CreateUserRecords(ctx, userToCreate, true)
		} else {
			params, err = facade4auth.CreateUserRecordsForApp(ctx, userToCreate, true, registrationAppID)
		}
		if err != nil {
			apicore.ReturnError(ctx, w, r, err)
			return
		}
		apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, params.User.Data)
	}
}
