package facade4auth

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
)

// N7 m3: the NoDefaultSpaces policy is enforced in the facade, not only in the HTTP handler. Callers
// that ask for default Spaces with appID "askstage" get none; any other app still gets both. Runs on the
// real in-memory database with the real Space creation.
func TestCreateUserRecordsEnforcesNoDefaultSpacesPolicy(t *testing.T) {
	request := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "google.com", ID: "resolver@example.test"},
		Email:       "resolver@example.test", EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	viaTxWorker := func(ctx facade.ContextWithUser, appID string) error {
		userInfo, err := sneatauth.GetUserInfo(ctx, ctx.User().GetUserID())
		if err != nil {
			return err
		}
		return dal4userus.RunUserWorker(ctx, false, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
			params := CreateUserWorkerParams{UserWorkerParams: p}
			if err := CreateUserRecordsTxWorkerForApp(ctx, tx, userInfo, request, &params, true, appID); err != nil {
				return err
			}
			return dal.ApplyChanges(ctx, tx, &params.Changes)
		})
	}
	for _, tc := range []struct {
		name       string
		appID      string
		wantSpaces int
		create     func(ctx facade.ContextWithUser, appID string) error
	}{
		{name: "for_app_askstage", appID: "askstage", wantSpaces: 0, create: func(ctx facade.ContextWithUser, appID string) error {
			_, err := CreateUserRecordsForApp(ctx, request, true, appID)
			return err
		}},
		{name: "from_client_askstage", appID: "askstage", wantSpaces: 0, create: func(ctx facade.ContextWithUser, appID string) error {
			_, err := CreateUserRecordsFromClient(ctx, request, true, appID)
			return err
		}},
		{name: "tx_worker_askstage", appID: "askstage", wantSpaces: 0, create: viaTxWorker},
		{name: "tx_worker_other_app", appID: "datatug", wantSpaces: 2, create: viaTxWorker},
		{name: "for_app_other_app", appID: "datatug", wantSpaces: 2, create: func(ctx facade.ContextWithUser, appID string) error {
			_, err := CreateUserRecordsForApp(ctx, request, true, appID)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, _ := personalResolverFixture(t)
			if err := tc.create(ctx, tc.appID); err != nil {
				t.Fatal(err)
			}
			user, err := dal4userus.GetUserByID(context.Background(), db, ctx.User().GetUserID())
			if err != nil {
				t.Fatal(err)
			}
			if len(user.Data.Spaces) != tc.wantSpaces || len(user.Data.SpaceIDs) != tc.wantSpaces {
				t.Fatalf("app %q: spaces=%v spaceIDs=%v, want %d", tc.appID, user.Data.Spaces, user.Data.SpaceIDs, tc.wantSpaces)
			}
		})
	}
}
