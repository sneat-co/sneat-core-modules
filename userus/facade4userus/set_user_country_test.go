package facade4userus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// fakeContactusCountryUpdater is a test double for ContactusCountryUpdater so
// that this test stays decoupled from the contactus module.
type fakeContactusCountryUpdater struct {
	collectedForSpaceIDs []coretypes.SpaceID
	appliedCalls         int
}

func (f *fakeContactusCountryUpdater) CollectUserContactCountryUpdates(
	_ facade.ContextWithUser,
	_ dal.ReadwriteTransaction,
	spaceID coretypes.SpaceID,
	_ string,
	countryID string,
) ([]ContactusCountryPendingUpdate, error) {
	f.collectedForSpaceIDs = append(f.collectedForSpaceIDs, spaceID)
	// Return a pending update so the test can also assert Apply is called
	// exactly once, in a single batched write phase across all spaces.
	return []ContactusCountryPendingUpdate{{
		Key:     dalrecord.NewKeyWithID("fakeSpaceContacts", string(spaceID)),
		Updates: []update.Update{update.ByFieldName("countryID", countryID)},
	}}, nil
}

func (f *fakeContactusCountryUpdater) ApplyUserContactCountryUpdates(
	_ facade.ContextWithUser,
	_ dal.ReadwriteTransaction,
	_ []ContactusCountryPendingUpdate,
) error {
	f.appliedCalls++
	return nil
}

// A user's space brief can predate the "private" -> "personal" rename (see
// coretypes.CanonicalSpaceType). SetUserCountry must still treat that legacy
// brief as a personal space and give it the user's country - this is the
// second bug found alongside the production 500 in SpaceBrief.Validate:
// fixing only the crash would leave a legacy-private user's personal space
// silently without a country forever.
func TestSetUserCountry_LegacyPrivateSpaceGetsCountry(t *testing.T) {
	const userID = "user-1"
	const legacyPersonalSpaceID = "legacy-personal-space"
	const familySpaceID = "family-space"
	const companySpaceID = "company-space"

	userData := &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   dbmodels.GenderMale,
				AgeGroup: dbmodels.AgeGroupAdult,
				Names:    &person.NameFields{FirstName: "Legacy"},
			},
			Status: dbmodels.StatusActive,
		},
		Created: dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
		},
		SpaceIDs: []string{legacyPersonalSpaceID, familySpaceID, companySpaceID},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			legacyPersonalSpaceID: {
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:   coretypes.SpaceType("private"), // legacy value, renamed to "personal"
					Status: dbmodels.StatusActive,
				},
				UserContactID: "personal-contact",
				Roles:         []string{"member"},
			},
			familySpaceID: {
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:   coretypes.SpaceTypeFamily,
					Status: dbmodels.StatusActive,
				},
				UserContactID: "family-contact",
				Roles:         []string{"member"},
			},
			companySpaceID: {
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:   coretypes.SpaceTypeCompany,
					Title:  "Acme",
					Status: dbmodels.StatusActive,
				},
				UserContactID: "company-contact",
				Roles:         []string{"member"},
			},
		},
	}
	userData.CountryID = with.UnknownCountryID

	user := dbo4userus.NewUserEntryWithDbo(userID, userData)

	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		},
	))

	updater := &fakeContactusCountryUpdater{}
	RegisterContactusCountryUpdater(updater)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	err := SetUserCountry(ctx, SetUserCountryRequest{CountryID: "GB"})
	require.NoError(t, err)

	// Every space is visited regardless of type.
	require.ElementsMatch(t, []coretypes.SpaceID{legacyPersonalSpaceID, familySpaceID, companySpaceID}, updater.collectedForSpaceIDs)
	// Updates are applied once, in a single batched write phase - not once per space.
	require.Equal(t, 1, updater.appliedCalls)

	updated := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Get(ctx, updated.Record)
		},
	))

	require.Equal(t, "GB", updated.Data.CountryID)
	require.Equal(t, "GB", updated.Data.Spaces[legacyPersonalSpaceID].CountryID,
		"legacy 'private' space brief must be treated as personal and receive the country")
	require.Equal(t, "GB", updated.Data.Spaces[familySpaceID].CountryID)
	require.Empty(t, updated.Data.Spaces[companySpaceID].CountryID,
		"a non-family/personal space must not have its country set by this flow")
}
