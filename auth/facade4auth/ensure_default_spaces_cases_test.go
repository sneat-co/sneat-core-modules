package facade4auth

import (
	"context"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/strongoapp/appuser"
)

// ensureDefaultSpacesSetup returns a context for userID whose Sneat DB is the database under test.
type ensureDefaultSpacesSetup func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB)

// runEnsureDefaultSpacesCases pins the owner's ruling for init with default Spaces ("A": a general app
// creates both missing default Spaces on open). Init creates only the missing family and personal
// Spaces, links them in the same write, is idempotent over repeated inits, never runs for an app marked
// NoDefaultSpaces (AskStage), and keeps an existing timezone. It runs on the strict memory DB and, under
// the integration tag, on the Firestore emulator.
func runEnsureDefaultSpacesCases(t *testing.T, userIDPrefix string, setup ensureDefaultSpacesSetup) {
	previousAuth := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previousAuth })
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})

	type want struct{ family, personal, group int }
	for _, tc := range []struct {
		name     string
		appID    string
		existing []coretypes.SpaceType
		want     want
	}{
		{name: "no_spaces", want: want{family: 1, personal: 1}},
		{name: "group_only", existing: []coretypes.SpaceType{coretypes.SpaceTypeGroup}, want: want{family: 1, personal: 1, group: 1}},
		{name: "personal_only", existing: []coretypes.SpaceType{coretypes.SpaceTypePersonal}, want: want{family: 1, personal: 1}},
		{name: "family_only", existing: []coretypes.SpaceType{coretypes.SpaceTypeFamily}, want: want{family: 1, personal: 1}},
		{name: "both_present", existing: []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypePersonal}, want: want{family: 1, personal: 1}},
		{name: "askstage_no_spaces", appID: "askstage"},
		{name: "askstage_group_only", appID: "askstage", existing: []coretypes.SpaceType{coretypes.SpaceTypeGroup}, want: want{group: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := userIDPrefix + tc.name
			email := userID + "@example.test"
			ctx, db := setup(t, userID)
			sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: userID, ProviderID: "firebase", Email: email,
				}, EmailVerified: true}, nil
			}
			request := dto4auth.DataToCreateUser{
				AuthAccount: appuser.AccountKey{Provider: "password", ID: email},
				Email:       email, EmailIsVerified: true, IanaTimezone: "Europe/Dublin",
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			}
			if _, err := CreateUserRecords(ctx, request, false); err != nil {
				t.Fatalf("sign-up without default Spaces: %v", err)
			}
			existingIDs := make(map[coretypes.SpaceType]coretypes.SpaceID)
			for _, spaceType := range tc.existing {
				created, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: spaceType, Title: "Existing " + string(spaceType)})
				if err != nil {
					t.Fatalf("create existing %s Space: %v", spaceType, err)
				}
				existingIDs[spaceType] = created.Space.ID
			}
			// A different timezone in the request must not replace the one the user already has.
			request.IanaTimezone = "America/New_York"
			for i := 0; i < 3; i++ {
				var err error
				if tc.appID == "" {
					_, err = CreateUserRecords(ctx, request, true)
				} else {
					_, err = CreateUserRecordsForApp(ctx, request, true, tc.appID)
				}
				if err != nil {
					t.Fatalf("init %d: %v", i, err)
				}
			}

			user, err := dal4userus.GetUserByID(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			if err = user.Data.Validate(); err != nil {
				t.Fatalf("user record after repeated init: %v", err)
			}
			got := want{
				family:   len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)),
				personal: len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)),
				group:    len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeGroup)),
			}
			if got != tc.want {
				t.Fatalf("linked Spaces = %+v, want %+v", got, tc.want)
			}
			total := tc.want.family + tc.want.personal + tc.want.group
			if len(user.Data.Spaces) != total || len(user.Data.SpaceIDs) != total {
				t.Fatalf("spaces=%d spaceIDs=%v, want %d each", len(user.Data.Spaces), user.Data.SpaceIDs, total)
			}
			for spaceType, id := range existingIDs {
				if first, _ := user.Data.GetFirstSpaceBriefBySpaceType(spaceType); first != id {
					t.Errorf("existing %s Space %q replaced by %q", spaceType, id, first)
				}
			}
			if user.Data.Timezone == nil || user.Data.Timezone.Iana != "Europe/Dublin" {
				t.Errorf("timezone = %+v, want the existing Europe/Dublin kept", user.Data.Timezone)
			}
			records, err := userSpaceRecords(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			if len(records) != total {
				t.Fatalf("space records created by the user = %d, want %d (no orphans)", len(records), total)
			}
			for _, id := range records {
				if _, linked := user.Data.Spaces[id]; !linked {
					t.Errorf("orphan space record %s", id)
				}
			}
		})
	}
}

// userSpaceRecords returns the IDs of the Space records the user created.
func userSpaceRecords(ctx context.Context, db dal.DB, userID string) (ids []string, err error) {
	q := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).NewQuery().
		WhereField("createdBy", dal.Equal, userID).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, new(dbo4spaceus.SpaceDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
	for _, r := range records {
		ids = append(ids, r.Key().ID.(string))
	}
	return ids, err
}

func TestInitEnsuresMissingDefaultSpaces(t *testing.T) {
	runEnsureDefaultSpacesCases(t, "ensure-", func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
		fixtureCtx, memoryDB, _ := personalResolverFixture(t)
		db := strictUpdateDB{DB: memoryDB}
		return facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, db), userID), db
	})
}
