//go:build integration

package facade4auth

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/strongoapp/person"
	"google.golang.org/api/option"
)

// TestInitUserFirestoreEmulatorLinksDefaultSpaces runs user init through dalgo2firestore against the
// test-owned Firestore emulator. The memory DB accepts update lists Firestore refuses (a repeated field
// path, a dotted field name), so only this proves the existing-user init path works in production.
//
// Each case signs a user up without default Spaces, then repeats init with default Spaces three times.
// Every init must succeed and the user must end with exactly one linked family and personal Space, a
// valid record, and no orphan Space records.
func TestInitUserFirestoreEmulatorLinksDefaultSpaces(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	baseCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := firestore.NewClient(baseCtx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	db := dalgo2firestore.NewDatabase("(default)", client)
	facade4spaceus.RegisterContactusSpaceContributor(fakeContactusSpaceContributor{})
	previousAuth := sneatauth.GetUserInfo
	t.Cleanup(func() { sneatauth.GetUserInfo = previousAuth })

	for _, tc := range []struct {
		name     string
		names    person.NameFields
		timezone string
	}{
		{name: "names_and_timezone", names: person.NameFields{FirstName: "Test", LastName: "Person"}, timezone: "Europe/Dublin"},
		{name: "names_only", names: person.NameFields{FirstName: "Test"}},
		{name: "timezone_only", timezone: "Europe/Dublin"},
		{name: "neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID := "fs-init-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
			email := userID + "@example.test"
			sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
				return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
					UID: userID, ProviderID: "firebase", Email: email,
				}, EmailVerified: true}, nil
			}
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(baseCtx, db), userID)
			request := dto4auth.DataToCreateUser{
				AuthAccount: appuser.AccountKey{Provider: "password", ID: email},
				Email:       email, EmailIsVerified: true,
				RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
			}
			_, err := CreateUserRecords(ctx, request, false)
			require.NoError(t, err, "sign-up without default Spaces")
			request.Names, request.IanaTimezone = tc.names, tc.timezone
			for i := 0; i < 3; i++ {
				_, err = CreateUserRecords(ctx, request, true)
				require.NoErrorf(t, err, "init %d", i)
				if i == 0 {
					// Later inits rewrite the names alone and would hide an update lost beside the Spaces.
					first, err := dal4userus.GetUserByID(ctx, db, userID)
					require.NoError(t, err)
					require.NoError(t, checkInitData(first.Data, tc.names, tc.timezone), "after the first init")
				}
			}

			user, err := dal4userus.GetUserByID(ctx, db, userID)
			require.NoError(t, err)
			require.NoError(t, user.Data.Validate(), "user record after repeated init")
			require.Len(t, user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily), 1, "family briefs")
			require.Len(t, user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal), 1, "personal briefs")
			require.Len(t, user.Data.SpaceIDs, 2, "spaceIDs")
			if tc.timezone != "" {
				require.NotNil(t, user.Data.Timezone)
				require.Equal(t, tc.timezone, user.Data.Timezone.Iana)
			}
			if !tc.names.IsEmpty() {
				require.NotNil(t, user.Data.Names)
				require.Equal(t, tc.names.FirstName, user.Data.Names.FirstName)
			}

			spaces, err := client.Collection(dbo4spaceus.SpacesCollection).Where("createdBy", "==", userID).Documents(ctx).GetAll()
			require.NoError(t, err)
			require.Len(t, spaces, 2, "space records created by the user (no orphans)")
			for _, space := range spaces {
				_, linked := user.Data.Spaces[space.Ref.ID]
				require.Truef(t, linked, "orphan space record %s", space.Ref.ID)
			}
			// Space creation sets gender only in memory; the whole-record save must persist it.
			require.EqualValues(t, "unknown", user.Data.Gender)
		})
	}

	// A user who already has Spaces and lacks a timezone is saved with a partial TxUpdateUser that carries
	// the nested timezone.iana path. dalgo2firestore refuses a dotted plain field name, so the path must
	// reach Firestore as a FieldPath.
	t.Run("existing_spaces_then_timezone", func(t *testing.T) {
		userID := "fs-init-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		email := userID + "@example.test"
		sneatauth.GetUserInfo = func(context.Context, string) (*sneatauth.AuthUserInfo, error) {
			return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{
				UID: userID, ProviderID: "firebase", Email: email,
			}, EmailVerified: true}, nil
		}
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(baseCtx, db), userID)
		request := dto4auth.DataToCreateUser{
			AuthAccount: appuser.AccountKey{Provider: "password", ID: email},
			Email:       email, EmailIsVerified: true,
			RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		}
		_, err := CreateUserRecords(ctx, request, true)
		require.NoError(t, err, "sign-up with default Spaces")
		request.IanaTimezone = "Europe/Dublin"
		_, err = CreateUserRecords(ctx, request, true)
		require.NoError(t, err, "init with a timezone")
		user, err := dal4userus.GetUserByID(ctx, db, userID)
		require.NoError(t, err)
		require.NoError(t, user.Data.Validate())
		require.NotNil(t, user.Data.Timezone)
		require.Equal(t, "Europe/Dublin", user.Data.Timezone.Iana)
		require.Len(t, user.Data.SpaceIDs, 2)
	})
}
