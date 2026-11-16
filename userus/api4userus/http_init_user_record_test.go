package api4userus

import (
	"errors"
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
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/person"
)

func TestHttpInitUserRecord(t *testing.T) {
	// 1. VerifyRequestAndCreateUserContext error
	origVerify := apicore.VerifyRequestAndCreateUserContext
	defer func() { apicore.VerifyRequestAndCreateUserContext = origVerify }()

	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return nil, errors.New("auth error")
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{}`))
	httpInitUserRecord(w, r)

	// 2. DecodeRequestBody error
	apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), "u1"), nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`invalid json`))
	httpInitUserRecord(w, r)

	// 3. createUserRecordsFromClient error
	origCreate := createUserRecordsFromClient
	defer func() { createUserRecordsFromClient = origCreate }()

	createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, _ dto4userus.ReferralCodes) (facade4auth.CreateUserWorkerParams, error) {
		return facade4auth.CreateUserWorkerParams{}, errors.New("create error")
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"test@example.com"}`))
	httpInitUserRecord(w, r)

	// 4. Success with names
	createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string, _ dto4userus.ReferralCodes) (facade4auth.CreateUserWorkerParams, error) {
		user := dbo4userus.NewUserEntry("u1")
		user.Data.Type = briefs4contactus.ContactTypePerson
		user.Data.Status = "active"
		user.Data.Gender = "male"
		user.Data.AgeGroup = "adult"
		user.Data.Names = &person.NameFields{FirstName: "Alice"}
		user.Data.Created = dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}
		return facade4auth.CreateUserWorkerParams{
			UserWorkerParams: &dal4userus.UserWorkerParams{
				User: user,
			},
		}, nil
	}
	w = httptest.NewRecorder()
	r = httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"test@example.com","names":{"firstName":"Alice"}}`))
	httpInitUserRecord(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d, body=%s", w.Code, w.Body.String())
	}
}
