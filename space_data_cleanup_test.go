package sneat_core_modules

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestCoreSpaceDataCleanupParticipantsCoverEveryCoreModule(t *testing.T) {
	participants := coreSpaceDataCleanupParticipants()
	for _, id := range []coretypes.ExtID{"auth", "oauth", "sso", "generic", "invitus", "linkage", "spaceus", "userus", "windows"} {
		assert.NotNil(t, participants[id], "module %s has no space data cleanup participant", id)
	}
	configs, err := CoreExtensionsWithOptions(CoreExtensionsOptions{})
	require.NoError(t, err)
	for _, config := range configs {
		assert.NotNil(t, participants[config.ID()], "core extension %s has no space data cleanup participant", config.ID())
	}
}

func newCoreDeleteFixture(t *testing.T, extra ...dalrecord.Record) (dal.DB, facade.ContextWithUser) {
	t.Helper()
	const ownerID = "owner"
	now := time.Now()
	space := dbo4spaceus.NewSpaceEntry("coregroup")
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Status = dbmodels.StatusActive
	space.Data.UserIDs = []string{ownerID}
	space.Data.CreatedBy, space.Data.CreatedAt = ownerID, now
	space.Data.UpdatedBy, space.Data.UpdatedAt = ownerID, now
	space.Data.Version = 1

	user := dbo4userus.NewUserEntry(ownerID)
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = dbmodels.StatusActive
	user.Data.Names = &person.NameFields{FirstName: "Owner", LastName: "User"}
	user.Data.Gender, user.Data.AgeGroup = "unknown", "unknown"
	user.Data.CountryID = with.UnknownCountryID
	user.Data.CreatedAt, user.Data.CreatedBy = now, ownerID
	user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}}
	user.Data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
		SpaceBrief: space.Data.SpaceBrief, UserContactID: "c1", Roles: []string{const4contactus.SpaceMemberRoleOwner},
	})

	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, append([]dalrecord.Record{space.Record, user.Record}, extra...))
	}))
	return db, facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), ownerID)
}

// TestCoreHostDeletesAnEmptyGroupSpace composes the core extensions the way a
// host does and deletes a Space end to end. It also shows the fail-safe: data
// of a module this host does not know refuses the deletion.
func TestCoreHostDeletesAnEmptyGroupSpace(t *testing.T) {
	configs, err := CoreExtensionsWithOptions(CoreExtensionsOptions{})
	require.NoError(t, err)

	contactusExt := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey("coregroup", const4contactus.ExtensionID), &map[string]any{"x": 1})
	_, ctx := newCoreDeleteFixture(t, contactusExt)
	facade4spaceus.DeclareHostExtensions(configs...)
	err = facade4spaceus.DeleteSpace(ctx, dto4spaceus.SpaceRequest{SpaceID: "coregroup"})
	require.ErrorIs(t, err, facade4spaceus.ErrDeleteSpaceNoCleanup, "contactus data without a contactus participant")

	db, ctx := newCoreDeleteFixture(t)
	require.NoError(t, facade4spaceus.DeleteSpace(ctx, dto4spaceus.SpaceRequest{SpaceID: "coregroup"}))
	space := dbo4spaceus.NewSpaceEntry("coregroup")
	err = db.Get(context.Background(), space.Record)
	assert.True(t, dalrecord.IsNotFound(err), "space deleted, got %v", err)
}
