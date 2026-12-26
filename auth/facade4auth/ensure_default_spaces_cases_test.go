package facade4auth

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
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
// NoDefaultSpaces (QnAStage), and keeps an existing timezone. It runs on the strict memory DB and, under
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
		archive  bool // archive the existing Spaces before the init
		want     want
	}{
		{name: "no_spaces", want: want{family: 1, personal: 1}},
		{name: "group_only", existing: []coretypes.SpaceType{coretypes.SpaceTypeGroup}, want: want{family: 1, personal: 1, group: 1}},
		{name: "personal_only", existing: []coretypes.SpaceType{coretypes.SpaceTypePersonal}, want: want{family: 1, personal: 1}},
		{name: "family_only", existing: []coretypes.SpaceType{coretypes.SpaceTypeFamily}, want: want{family: 1, personal: 1}},
		{name: "archived_family", existing: []coretypes.SpaceType{coretypes.SpaceTypeFamily}, archive: true, want: want{family: 1, personal: 1}},
		{name: "both_present", existing: []coretypes.SpaceType{coretypes.SpaceTypeFamily, coretypes.SpaceTypePersonal}, want: want{family: 1, personal: 1}},
		{name: "qnastage_no_spaces", appID: "qnastage"},
		{name: "qnastage_group_only", appID: "qnastage", existing: []coretypes.SpaceType{coretypes.SpaceTypeGroup}, want: want{group: 1}},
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
				if tc.archive {
					if err = facade4spaceus.ArchiveSpace(ctx, dto4spaceus.SpaceRequest{SpaceID: created.Space.ID}); err != nil {
						t.Fatalf("archive existing %s Space: %v", spaceType, err)
					}
					continue
				}
				existingIDs[spaceType] = created.Space.ID
			}
			// A field UserDbo does not model, as legacy writers leave on user documents (TxUpdateUser's
			// "timestamp", the legacy inline "datatug" project index). Init must not erase it.
			if err := seedUnmodeledUserField(ctx, db, userID); err != nil {
				t.Fatalf("seed unmodeled user field: %v", err)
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
			if err = assertUnmodeledUserFieldKept(ctx, db, userID); err != nil {
				t.Error(err)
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

const unmodeledUserField, unmodeledUserFieldValue = "legacyUnmodeled", "kept"

// seedUnmodeledUserField writes a field UserDbo does not model to the existing user document.
func seedUnmodeledUserField(ctx context.Context, db dal.DB, userID string) error {
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, dbo4userus.NewUserKey(userID), []update.Update{
			update.ByFieldName(unmodeledUserField, unmodeledUserFieldValue),
		})
	})
}

// assertUnmodeledUserFieldKept reads the raw user document and checks the seeded field is still there.
func assertUnmodeledUserFieldKept(ctx context.Context, db dal.DB, userID string) error {
	raw := make(map[string]any)
	r := record.NewRecordWithData(dbo4userus.NewUserKey(userID), &raw)
	if err := db.Get(ctx, r); err != nil {
		return fmt.Errorf("read raw user document: %w", err)
	}
	if got := raw[unmodeledUserField]; got != unmodeledUserFieldValue {
		return fmt.Errorf("unmodeled user field %q = %v after init, want %q kept", unmodeledUserField, got, unmodeledUserFieldValue)
	}
	return nil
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

// runEnsureDefaultSpacesEdgeCases pins who init must not give new Spaces to:
//   - foreign_family: a member of someone else's family keeps that family and gets only a personal Space
//     (a family Space is a shared household; a second, empty one would break GetFamilySpaceID callers).
//   - merged_away: a tombstone left by an account merge gets nothing, as ResolvePersonalSpace refuses it.
//   - unowned_personal: a user whose only personal brief is a Space they do not own gets nothing. The
//     resolver refuses that record too, and a second personal brief would make it refuse it for good.
func runEnsureDefaultSpacesEdgeCases(t *testing.T, userIDPrefix string, setup ensureDefaultSpacesSetup) {
	previousAuth := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previousAuth })
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
			UID: uid, ProviderID: "firebase", Email: uid + "@example.test",
		}, EmailVerified: true}, nil
	}
	signUp := func(t *testing.T, ctx facade.ContextWithUser, isCreateDefaultSpaces bool) {
		t.Helper()
		email := ctx.User().GetUserID() + "@example.test"
		request := dto4auth.DataToCreateUser{
			AuthAccount: appuser.AccountKey{Provider: "password", ID: email},
			Email:       email, EmailIsVerified: true,
			RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}
		if _, err := CreateUserRecords(ctx, request, isCreateDefaultSpaces); err != nil {
			t.Fatalf("init user %s (default Spaces %v): %v", ctx.User().GetUserID(), isCreateDefaultSpaces, err)
		}
	}
	// linkForeignSpace gives the user a member brief for a Space someone else owns.
	linkForeignSpace := func(t *testing.T, ctx context.Context, db dal.DB, userID string, space dbo4spaceus.SpaceEntry) {
		t.Helper()
		err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(userID)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			updates := user.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
				SpaceBrief:    space.Data.SpaceBrief,
				UserContactID: "member-" + userID,
				Roles:         []string{const4contactus.SpaceMemberRoleMember},
			})
			return tx.Update(ctx, user.Key, updates)
		})
		if err != nil {
			t.Fatalf("link %s to Space %s: %v", userID, space.ID, err)
		}
	}
	type want struct{ family, personal, created int }
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser) (keptSpaceID coretypes.SpaceID)
		want    want
	}{
		{
			name: "foreign_family",
			prepare: func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser) coretypes.SpaceID {
				family, err := facade4spaceus.CreateSpace(owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeFamily})
				if err != nil {
					t.Fatalf("create the owner's family Space: %v", err)
				}
				linkForeignSpace(t, ctx, db, ctx.User().GetUserID(), family.Space)
				return family.Space.ID
			},
			want: want{family: 1, personal: 1, created: 1},
		},
		{
			name: "merged_away",
			prepare: func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, _ facade.ContextWithUser) coretypes.SpaceID {
				userKey := dbo4userus.NewUserKey(ctx.User().GetUserID())
				err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, userKey, []update.Update{
						update.ByFieldName("mergedIntoUserID", "survivor-user"),
					})
				})
				if err != nil {
					t.Fatalf("tombstone the user: %v", err)
				}
				return ""
			},
		},
		{
			name: "unowned_personal",
			prepare: func(t *testing.T, ctx facade.ContextWithUser, db dal.DB, owner facade.ContextWithUser) coretypes.SpaceID {
				personal, err := facade4spaceus.CreateSpace(owner, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal})
				if err != nil {
					t.Fatalf("create the owner's personal Space: %v", err)
				}
				linkForeignSpace(t, ctx, db, ctx.User().GetUserID(), personal.Space)
				return personal.Space.ID
			},
			want: want{personal: 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := userIDPrefix + tc.name
			ctx, db := setup(t, userID)
			owner := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), userID+"-owner")
			signUp(t, owner, false)
			signUp(t, ctx, false)
			keptSpaceID := tc.prepare(t, ctx, db, owner)
			for i := 0; i < 3; i++ {
				signUp(t, ctx, true)
			}
			user, err := dal4userus.GetUserByID(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			records, err := userSpaceRecords(ctx, db, userID)
			if err != nil {
				t.Fatal(err)
			}
			got := want{
				family:   len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)),
				personal: len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal)),
				created:  len(records),
			}
			if got != tc.want {
				t.Fatalf("after init: %+v, want %+v", got, tc.want)
			}
			if _, linked := user.Data.Spaces[string(keptSpaceID)]; keptSpaceID != "" && !linked {
				t.Errorf("the foreign Space %s is no longer linked", keptSpaceID)
			}
		})
	}
}

func TestInitEnsureDefaultSpacesEdgeCases(t *testing.T) {
	runEnsureDefaultSpacesEdgeCases(t, "edge-", func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
		fixtureCtx, memoryDB, _ := personalResolverFixture(t)
		db := strictUpdateDB{DB: memoryDB}
		return facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, db), userID), db
	})
}
