package facade4auth

import (
	"context"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
)

// Issue #394: a new user record that fails validation reports fields, never the email address.
// The token's email parses as two addresses; net/mail quotes the second one in its error.
func TestCreateUserRecordsInvalidNewUserErrorHasNoUserValues(t *testing.T) {
	const (
		malformed = "first.private@example.test,second.private@example.test"
		second    = "second.private@example.test"
	)
	fixtureCtx, memoryDB, _ := personalResolverFixture(t)
	userID := fixtureCtx.User().GetUserID()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, memoryDB), userID)
	sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID: userID, ProviderID: "firebase", Email: malformed,
		}, EmailVerified: true}, nil
	}
	_, err := CreateUserRecords(ctx, dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: malformed},
		Email:       malformed, EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}, false)
	if err == nil {
		t.Fatal("expected the user validation error")
	}
	text := err.Error()
	if strings.Contains(text, malformed) || strings.Contains(text, second) || strings.Contains(text, "first.private") ||
		!strings.Contains(text, "user record prepared for insert is not valid") || !strings.Contains(text, "userID="+userID) {
		t.Errorf("error = %s, want the user ID and field names without the address", text)
	}
}
