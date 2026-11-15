package facade4auth

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
)

// TestInitExistingUserWithInitDataLinksDefaultSpaces runs against the real in-memory database and the
// real CreateSpaceTxWorker. An existing user with no Spaces whose init request carries names or a
// timezone the user lacks takes the partial-update path (TxUpdateUser) instead of tx.Set, so the Space
// briefs must travel in params.UserUpdates. Repeated inits must link exactly one family and one personal
// Space and must not write orphan Space records.
func TestInitExistingUserWithInitDataLinksDefaultSpaces(t *testing.T) {
	for _, tc := range []struct {
		name     string
		names    person.NameFields
		timezone string
	}{
		{name: "names_and_timezone", names: person.NameFields{FirstName: "Test", LastName: "Person"}, timezone: "Europe/Dublin"},
		{name: "names_only", names: person.NameFields{FirstName: "Test"}},
		{name: "timezone_only", timezone: "Europe/Dublin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, db, _ := personalResolverFixture(t)
			userID := ctx.User().GetUserID()
			sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: userID, ProviderID: "firebase", Email: "orphan@example.test",
				}, EmailVerified: true}, nil
			}
			request := dto4auth.DataToCreateUser{
				AuthAccount: appuser.AccountKey{Provider: "password", ID: "orphan@example.test"},
				Email:       "orphan@example.test", EmailIsVerified: true,
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			}
			// Sign-up without default Spaces leaves an existing user with zero Spaces.
			if _, err := CreateUserRecords(ctx, request, false); err != nil {
				t.Fatalf("sign-up: %v", err)
			}
			request.Names, request.IanaTimezone = tc.names, tc.timezone
			for i := 0; i < 3; i++ {
				if _, err := CreateUserRecords(ctx, request, true); err != nil {
					t.Fatalf("init %d: %v", i, err)
				}
			}
			user, err := dal4userus.GetUserByID(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			family := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)
			personal := user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)
			if len(family) != 1 || len(personal) != 1 || len(user.Data.SpaceIDs) != 2 {
				t.Fatalf("linked spaces: family=%d personal=%d spaceIDs=%v, want 1, 1 and 2 IDs", len(family), len(personal), user.Data.SpaceIDs)
			}
			spaces, err := dal.ExecuteQueryAndReadAllToRecords(ctx,
				dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).NewQuery().
					SelectIntoRecord(func() record.Record {
						return record.NewRecordWithIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, new(dbo4spaceus.SpaceDbo))
					}), db)
			if err != nil {
				t.Fatal(err)
			}
			if len(spaces) != 2 {
				t.Fatalf("space records = %d, want 2 (no orphans)", len(spaces))
			}
			for _, space := range spaces {
				if _, linked := user.Data.Spaces[fmt.Sprint(space.Key().ID)]; !linked {
					t.Errorf("orphan space record %v is not linked to the user", space.Key())
				}
			}
		})
	}
}
