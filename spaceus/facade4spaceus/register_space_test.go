package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

const (
	registerTestUserID = "usr_register_1"
	gametableExtID     = coretypes.ExtID("gametable")
	gametableNamespace = "space"
)

// noopContactusContributor stands in for the contactus module, which registers
// the real one at startup. CreateSpace refuses to run without a contributor.
type noopContactusContributor struct{}

func (noopContactusContributor) BuildSpaceCreationRecords(
	coretypes.SpaceID, string, briefs4contactus.ContactBrief, time.Time, string,
) ([]record.Record, error) {
	return nil, nil
}

// setupRegisterSpace gives a test a memory DB holding one valid user, a
// registered contactus contributor, and a clean space-profile registry with
// gametable declared.
func setupRegisterSpace(t *testing.T) facade.ContextWithUser {
	t.Helper()

	previousContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(previousContributor) })

	extension.ResetSpaceProfilesForTest()
	t.Cleanup(extension.ResetSpaceProfilesForTest)
	extension.NewExtension(gametableExtID, extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{
		SpaceType: coretypes.SpaceTypeCompany,
		SlugKind:  gametableNamespace,
	}))

	db := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntry(registerTestUserID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Reg", LastName: "Istrar"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "gametable.space", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		}))

	return facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), registerTestUserID)
}

func venueRegistration() dto4spaceus.RegisterSpaceRequest {
	return dto4spaceus.RegisterSpaceRequest{
		ExtensionID: gametableExtID,
		Title:       "The Gathering",
		RequestID:   "gt-venue-11111111-2222-3333-4444-555555555555",
		CountryID:   "IE",
		Slug:        "the-gathering",
	}
}

type registrationRoleContributor struct {
	roles []string
}

func (v *registrationRoleContributor) BuildSpaceCreationRecords(
	_ coretypes.SpaceID, _ string, brief briefs4contactus.ContactBrief, _ time.Time, _ string,
) ([]record.Record, error) {
	v.roles = append([]string(nil), brief.Roles...)
	return nil, nil
}

func TestRegisterSpaceCreatorRolesAndRevocation(t *testing.T) {
	ctx := setupRegisterSpace(t)
	extension.ResetSpaceProfilesForTest()
	extension.NewExtension(gametableExtID, extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{
		SpaceType:    coretypes.SpaceTypeCompany,
		CreatorRoles: []string{"admin", "admin", "member"},
	}))
	contributor := new(registrationRoleContributor)
	RegisterContactusSpaceContributor(contributor)
	request := venueRegistration()
	request.Slug = ""
	registered, err := RegisterSpace(ctx, request)
	require.NoError(t, err)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	user := dbo4userus.NewUserEntry(registerTestUserID)
	require.NoError(t, db.Get(ctx, user.Record))
	require.ElementsMatch(t, []string{"member", "creator", "owner", "contributor", "admin"}, user.Data.Spaces[string(registered.SpaceID)].Roles)
	require.ElementsMatch(t, user.Data.Spaces[string(registered.SpaceID)].Roles, contributor.roles)
	authority := NewCurrentSpaceAccessAuthority()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return authority.AuthorizeCurrentRolesInSession(ctx, tx, registered.SpaceID, string(gametableExtID), registerTestUserID, []string{"admin"})
	}))

	// A retry must never restore a role revoked after the initial creation.
	roles := []string{"member", "creator", "owner", "contributor"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, user.Key, []update.Update{update.ByFieldPath([]string{"spaces", string(registered.SpaceID), "roles"}, roles)})
	}))
	replayed, err := RegisterSpace(ctx, request)
	require.NoError(t, err)
	require.Equal(t, registered.SpaceID, replayed.SpaceID)
	require.ErrorIs(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return authority.AuthorizeCurrentRolesInSession(ctx, tx, registered.SpaceID, string(gametableExtID), registerTestUserID, []string{"admin"})
	}), facade.ErrUnauthorized)
}

func TestRegisterSpaceRejectsInvalidCreatorRoleBeforeCreation(t *testing.T) {
	ctx := setupRegisterSpace(t)
	extension.ResetSpaceProfilesForTest()
	extension.NewExtension(gametableExtID, extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{
		SpaceType:    coretypes.SpaceTypeCompany,
		CreatorRoles: []string{"made-up-admin"},
	}))
	_, err := RegisterSpace(ctx, venueRegistration())
	require.ErrorContains(t, err, "invalid registration creator role")
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	user := dbo4userus.NewUserEntry(registerTestUserID)
	require.NoError(t, db.Get(ctx, user.Record))
	require.Empty(t, user.Data.SpaceIDs)
	require.Empty(t, user.Data.Spaces)
}

func TestRegisterSpace(t *testing.T) {
	t.Run("registers the space with the profile's type, the module marker, the country and the slug", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		got, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)
		require.NotEmpty(t, got.SpaceID)

		// The extension id is the marker every module-scoped authorization
		// check reads — registering without it is the bug decision 0006 fixes.
		assert.Contains(t, got.Modules, string(gametableExtID))
		assert.Equal(t, "the-gathering", got.PublicSlug)

		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		space := dbo4spaceus.NewSpaceEntry(got.SpaceID)
		require.NoError(t, db.Get(ctx, space.Record))

		// A venue is a company: staff are members, players are customers.
		assert.Equal(t, coretypes.SpaceTypeCompany, space.Data.Type)
		assert.Equal(t, "The Gathering", space.Data.Title)
		assert.Contains(t, space.Data.Modules, string(gametableExtID))
		assert.Equal(t, "IE", space.Data.CountryID)
		require.NotNil(t, space.Data.PublicSlug)
		assert.Equal(t, slugs.Namespace{ExtensionID: gametableExtID, Kind: gametableNamespace}, space.Data.PublicSlug.Scope)
	})

	t.Run("replaying the same RequestID resolves to the same space", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		first, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)

		second, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)

		// This is what makes a retry after a network error safe, and why the
		// registration client mints the id when the form opens.
		assert.Equal(t, first.SpaceID, second.SpaceID)
		assert.Equal(t, first.PublicSlug, second.PublicSlug)
		// The marker is appended once, not once per attempt.
		assert.Len(t, second.Modules, 1)
	})

	t.Run("a different RequestID registers a second space", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		first, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)

		other := venueRegistration()
		other.Title = "Dice & Slice"
		other.RequestID = "gt-venue-99999999-8888-7777-6666-555555555555"
		other.Slug = "dice-and-slice"

		second, err := RegisterSpace(ctx, other)
		require.NoError(t, err)
		assert.NotEqual(t, first.SpaceID, second.SpaceID)
	})

	t.Run("an extension that registers no spaces is refused", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		request := venueRegistration()
		request.ExtensionID = "schoolus"

		_, err := RegisterSpace(ctx, request)
		require.Error(t, err)
		assert.True(t, errors.Is(err, ErrExtensionRegistersNoSpaces))
	})

	t.Run("no slug is claimed when none was asked for", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		request := venueRegistration()
		request.Slug = ""

		got, err := RegisterSpace(ctx, request)
		require.NoError(t, err)
		assert.Empty(t, got.PublicSlug)
		assert.Contains(t, got.Modules, string(gametableExtID))
	})

	t.Run("no slug is claimed when the extension has no namespace", func(t *testing.T) {
		ctx := setupRegisterSpace(t)
		extension.ResetSpaceProfilesForTest()
		extension.NewExtension(gametableExtID, extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{
			SpaceType: coretypes.SpaceTypeCompany,
		}))

		got, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)
		// A product with no public URL scheme has nothing to claim; supplying a
		// slug anyway is ignored rather than an error.
		assert.Empty(t, got.PublicSlug)
	})

	t.Run("a slug already taken by another space fails the registration", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		_, err := RegisterSpace(ctx, venueRegistration())
		require.NoError(t, err)

		clash := venueRegistration()
		clash.RequestID = "gt-venue-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		clash.Title = "Another Venue"
		// Same slug as the venue registered above.
		_, err = RegisterSpace(ctx, clash)
		require.Error(t, err)
	})

	t.Run("the country is left alone when the request omits it", func(t *testing.T) {
		ctx := setupRegisterSpace(t)

		request := venueRegistration()
		request.CountryID = ""

		got, err := RegisterSpace(ctx, request)
		require.NoError(t, err)

		db, err := facade.GetSneatDB(ctx)
		require.NoError(t, err)
		space := dbo4spaceus.NewSpaceEntry(got.SpaceID)
		require.NoError(t, db.Get(ctx, space.Record))
		// CreateSpace copies the registering user's country.
		assert.Equal(t, "--", space.Data.CountryID)
	})
}

func TestRegisterSpaceRequest_Validate(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*dto4spaceus.RegisterSpaceRequest)
		wantErr bool
	}{
		{name: "valid", mutate: func(*dto4spaceus.RegisterSpaceRequest) {}},
		{name: "no request id is allowed", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.RequestID = "" }},
		{name: "missing extension id", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.ExtensionID = "" }, wantErr: true},
		{name: "blank extension id", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.ExtensionID = "  " }, wantErr: true},
		{name: "missing title", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.Title = "" }, wantErr: true},
		{name: "padded request id", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.RequestID = " retry " }, wantErr: true},
		{name: "over-long request id", mutate: func(r *dto4spaceus.RegisterSpaceRequest) { r.RequestID = string(make([]byte, 101)) }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := venueRegistration()
			tt.mutate(&request)
			err := request.Validate()
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestIsOrdinarySpaceType(t *testing.T) {
	extension.ResetSpaceProfilesForTest()
	t.Cleanup(extension.ResetSpaceProfilesForTest)

	// Base types hold with an empty registry, so a process that registered no
	// extensions still authorizes ordinary spaces.
	assert.True(t, isOrdinarySpaceType(coretypes.SpaceTypeFamily))
	assert.True(t, isOrdinarySpaceType(coretypes.SpaceTypeCompany))
	assert.True(t, isOrdinarySpaceType(coretypes.SpaceTypeClub))
	assert.False(t, isOrdinarySpaceType(coretypes.SpaceTypePersonal))
	assert.False(t, isOrdinarySpaceType(coretypes.SpaceTypeSystem))
	assert.False(t, isOrdinarySpaceType(coretypes.SpaceTypeSpot))
	assert.False(t, isOrdinarySpaceType("something-else"))
}

func TestRegisterSpaceRejectsForeignSlugOnReplay(t *testing.T) {
	ctx := setupRegisterSpace(t)
	first, err := RegisterSpace(ctx, venueRegistration())
	require.NoError(t, err)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	space := dbo4spaceus.NewSpaceEntry(first.SpaceID)
	require.NoError(t, db.Get(ctx, space.Record))
	space.Data.PublicSlug.Scope = slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
	_, err = RegisterSpace(ctx, venueRegistration())
	require.ErrorIs(t, err, facade.ErrBadRequest)
}

func TestRegisterSpaceNoSlugProfileRejectsForeignReplay(t *testing.T) {
	ctx := setupRegisterSpace(t)
	request := venueRegistration()
	first, err := RegisterSpace(ctx, request)
	require.NoError(t, err)
	extension.NewExtension("nourl", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany}))
	request.ExtensionID = "nourl"
	request.CountryID = "FR"
	_, err = RegisterSpace(ctx, request)
	require.ErrorIs(t, err, facade.ErrBadRequest)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	space := dbo4spaceus.NewSpaceEntry(first.SpaceID)
	require.NoError(t, db.Get(ctx, space.Record))
	require.NotContains(t, space.Data.Modules, "nourl")
	require.Equal(t, "IE", space.Data.CountryID)
	require.Equal(t, slugs.Namespace{ExtensionID: gametableExtID, Kind: gametableNamespace}, space.Data.PublicSlug.Scope)
}

func TestRegisterSpaceRetainedSlugWithoutScopeFailsClosed(t *testing.T) {
	ctx := setupRegisterSpace(t)
	request := venueRegistration()
	first, err := RegisterSpace(ctx, request)
	require.NoError(t, err)
	db, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)
	space := dbo4spaceus.NewSpaceEntry(first.SpaceID)
	require.NoError(t, db.Get(ctx, space.Record))
	space.Data.PublicSlug.Scope = slugs.Namespace{}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
	request.CountryID = "FR"
	_, err = RegisterSpace(ctx, request)
	require.ErrorIs(t, err, facade.ErrBadRequest)
	reloaded := dbo4spaceus.NewSpaceEntry(first.SpaceID)
	require.NoError(t, db.Get(ctx, reloaded.Record))
	require.Equal(t, "IE", reloaded.Data.CountryID)
	require.Equal(t, space.Data.Modules, reloaded.Data.Modules)
	require.Equal(t, slugs.Namespace{}, reloaded.Data.PublicSlug.Scope)
	require.Equal(t, space.Data.PublicSlug.Slug, reloaded.Data.PublicSlug.Slug)
}
