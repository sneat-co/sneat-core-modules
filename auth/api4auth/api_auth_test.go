package api4auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/token4auth"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func TestAuthOnlyWithUserLoadsVerifiedUser(t *testing.T) {
	previousAuth := apicore.GetAuthTokenFromHttpRequest
	previousGetUser := dal4userus.GetUserByID
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = previousAuth
		dal4userus.GetUserByID = previousGetUser
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "firebase-user"}, nil
	}
	loaded := false
	dal4userus.GetUserByID = func(_ context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		if tx != nil || userID != "firebase-user" {
			t.Fatalf("unexpected user lookup: tx=%v userID=%q", tx, userID)
		}
		loaded = true
		return dbo4userus.NewUserEntry(userID), nil
	}
	called := false
	handler := AuthOnlyWithUser(func(_ context.Context, _ http.ResponseWriter, _ *http.Request, _ token4auth.AuthInfo, user dbo4userus.UserEntry) {
		called = true
		if user.ID != "firebase-user" || user.Data == nil {
			t.Fatalf("handler got wrong user: %+v", user)
		}
	})
	handler(context.Background(), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if !loaded || !called {
		t.Fatalf("loaded=%v called=%v", loaded, called)
	}
}

func TestAuthOnlyWithUserDoesNotCallHandlerOnAuthOrUserFailure(t *testing.T) {
	previousAuth := apicore.GetAuthTokenFromHttpRequest
	previousGetUser := dal4userus.GetUserByID
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = previousAuth
		dal4userus.GetUserByID = previousGetUser
	})
	called := false
	handler := AuthOnlyWithUser(func(context.Context, http.ResponseWriter, *http.Request, token4auth.AuthInfo, dbo4userus.UserEntry) {
		called = true
	})

	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) { return nil, errors.New("invalid token") }
	handler(context.Background(), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if called {
		t.Fatal("handler called after authentication failure")
	}

	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) { return &sneatauth.Token{UID: "missing"}, nil }
	dal4userus.GetUserByID = func(context.Context, dal.ReadSession, string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, errors.New("user not found")
	}
	handler(context.Background(), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if called {
		t.Fatal("handler called after user lookup failure")
	}
}
