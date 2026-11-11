// Copyright 2026 Sneat.co

package api4userus

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/person"
)

var initTestPolicyOnce sync.Once

func ensureTestPolicy(t *testing.T) {
	t.Helper()
	var installErr error
	initTestPolicyOnce.Do(func() {
		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{
			"reserved-http-actor-uid",
		})
		if err != nil {
			installErr = err
			return
		}
		installErr = accountguard.InstallPolicy(p)
	})
	if installErr != nil {
		t.Fatalf("failed to install test policy: %v", installErr)
	}
}

type dummyUser struct {
	id string
}

func (u dummyUser) GetUserID() string { return u.id }

func TestHttpInitUserRecord_AccountGuardEnforcement(t *testing.T) {
	ensureTestPolicy(t)

	origVerify := apicore.VerifyRequestAndCreateUserContext
	origCreate := createUserRecordsFromClient
	defer func() {
		apicore.VerifyRequestAndCreateUserContext = origVerify
		createUserRecordsFromClient = origCreate
	}()

	t.Run("reserved_actor_uid_rejected_with_401_before_callback_override", func(t *testing.T) {
		callbackInvocations := 0
		createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (facade4auth.CreateUserWorkerParams, error) {
			callbackInvocations++
			return facade4auth.CreateUserWorkerParams{}, nil
		}

		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			return facade.NewContextWithUserID(r.Context(), "reserved-http-actor-uid"), nil
		}

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"admin@example.com"}`))
		httpInitUserRecord(w, r)

		if callbackInvocations != 0 {
			t.Fatalf("expected 0 callback invocations on reserved actor UID, got %d", callbackInvocations)
		}
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected HTTP 401 Unauthorized on reserved actor UID, got: %d (body: %s)", w.Code, w.Body.String())
		}
	})

	t.Run("empty_actor_uid_rejected_with_401_before_callback_override", func(t *testing.T) {
		callbackInvocations := 0
		createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (facade4auth.CreateUserWorkerParams, error) {
			callbackInvocations++
			return facade4auth.CreateUserWorkerParams{}, nil
		}

		// Use dummyUser to avoid GoCore's NewContextWithUserID panic on empty UID
		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			return facade.NewContextWithUser(r.Context(), dummyUser{id: ""}), nil
		}

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"user@example.com"}`))
		httpInitUserRecord(w, r)

		if callbackInvocations != 0 {
			t.Fatalf("expected 0 callback invocations on empty actor UID, got %d", callbackInvocations)
		}
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected HTTP 401 Unauthorized on empty actor UID, got: %d (body: %s)", w.Code, w.Body.String())
		}
	})

	t.Run("nil_user_context_rejected_with_401", func(t *testing.T) {
		callbackInvocations := 0
		createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (facade4auth.CreateUserWorkerParams, error) {
			callbackInvocations++
			return facade4auth.CreateUserWorkerParams{}, nil
		}

		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			return nil, nil
		}

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"user@example.com"}`))
		httpInitUserRecord(w, r)

		if callbackInvocations != 0 {
			t.Fatalf("expected 0 callback invocations on nil context, got %d", callbackInvocations)
		}
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected HTTP 401 Unauthorized on nil context, got: %d", w.Code)
		}
	})

	t.Run("ordinary_actor_uid_proceeds_to_callback", func(t *testing.T) {
		callbackInvocations := 0
		createUserRecordsFromClient = func(ctx facade.ContextWithUser, userToCreate dto4auth.DataToCreateUser, isCreateDefaultSpaces bool, appID string) (facade4auth.CreateUserWorkerParams, error) {
			callbackInvocations++
			user := dbo4userus.NewUserEntry("ordinary-allowed-user")
			user.Data.Type = briefs4contactus.ContactTypePerson
			user.Data.Status = "active"
			user.Data.Gender = "male"
			user.Data.AgeGroup = "adult"
			user.Data.Names = &person.NameFields{FirstName: "Bob"}
			user.Data.Created = dbmodels.CreatedInfo{
				Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"},
			}
			return facade4auth.CreateUserWorkerParams{
				UserWorkerParams: &dal4userus.UserWorkerParams{
					User: user,
				},
			}, nil
		}

		apicore.VerifyRequestAndCreateUserContext = func(w http.ResponseWriter, r *http.Request, options verify.RequestOptions) (facade.ContextWithUser, error) {
			return facade.NewContextWithUserID(r.Context(), "ordinary-allowed-user"), nil
		}

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(`{"email":"bob@example.com"}`))
		httpInitUserRecord(w, r)

		if callbackInvocations != 1 {
			t.Fatalf("expected 1 callback invocation on allowed actor UID, got %d", callbackInvocations)
		}
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", w.Code)
		}
	})
}
