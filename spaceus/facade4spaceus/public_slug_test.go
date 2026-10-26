package facade4spaceus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

var publicSlugNamespace = slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}

func registerPublicSlugProfile() {
	extension.NewExtension("communitycentrum", extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{SpaceType: coretypes.SpaceTypeCompany, SlugKind: "space"}))
}

func newSpaceForPublicSlug(spaceID coretypes.SpaceID, userIDs ...string) dbo4spaceus.SpaceEntry {
	registerPublicSlugProfile()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo(userIDs))
	space.Data.Modules = []string{"communitycentrum"}
	return space
}

func insertPublicSlugFixtures(t *testing.T, db dal.DB, records ...record.Record) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(
		context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.InsertMulti(ctx, records)
		},
	))
}

// TestClaimPublicSlug_ClaimSucceedsAndResolves verifies requirement 1 (claim
// alongside the space record) and requirement 4 (resolve).
func TestClaimPublicSlug_ClaimSucceedsAndResolves(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	got, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "St Mary's Village Hall",
	})
	require.NoError(t, err)
	require.NotNil(t, got.Data.PublicSlug)
	// Hyphens are kept — unlike getUniqueSpaceID, which strips them.
	require.Equal(t, slugs.Slug("st-mary-s-village-hall"), got.Data.PublicSlug.Slug)
	require.Equal(t, publicSlugNamespace, got.Data.PublicSlug.Namespace)

	// The record was updated in the same transaction as the claim.
	reloaded := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), reloaded.Record))
	require.NotNil(t, reloaded.Data.PublicSlug)
	require.Equal(t, got.Data.PublicSlug.Slug, reloaded.Data.PublicSlug.Slug)

	resolved, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "st-mary-s-village-hall")
	require.NoError(t, err)
	require.False(t, resolved.Tombstoned)
	require.True(t, resolved.Space.Record.Exists())
	require.Equal(t, spaceID, resolved.Space.ID)
}

// TestClaimPublicSlug_DuplicateIsRefused verifies requirement 2 (global
// uniqueness): a second space cannot claim a slug already held by another.
func TestClaimPublicSlug_DuplicateIsRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID1 := coretypes.SpaceID("space1")
	spaceID2 := coretypes.SpaceID("space2")
	space1 := newSpaceForPublicSlug(spaceID1, testUserID)
	space2 := newSpaceForPublicSlug(spaceID2, testUserID)
	insertPublicSlugFixtures(t, db, space1.Record, space2.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID1},
		Namespace:    publicSlugNamespace,
		Slug:         "main-hall",
	})
	require.NoError(t, err)

	_, err = ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID2},
		Namespace:    publicSlugNamespace,
		Slug:         "main-hall",
	})
	require.Error(t, err)
	require.True(t, slugs.IsSlugTaken(err), "expected ErrSlugTaken, got %v", err)

	// The losing space's record must be unaffected by the failed attempt.
	reloaded := dbo4spaceus.NewSpaceEntry(spaceID2)
	require.NoError(t, db.Get(context.Background(), reloaded.Record))
	require.Nil(t, reloaded.Data.PublicSlug)
}

// TestClaimPublicSlug_SecondClaimOnSameSpaceIsRefused guards against
// orphaning the first claim: a space that already has a live public slug
// must be pointed at RenamePublicSlug instead of claiming again.
func TestClaimPublicSlug_SecondClaimOnSameSpaceIsRefused(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "main-hall",
	})
	require.NoError(t, err)

	_, err = ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "another-hall",
	})
	require.ErrorIs(t, err, ErrPublicSlugAlreadyClaimed)
}

// TestSpaceWithoutPublicSlugIsUnaffected verifies requirement 6: claiming a
// public slug is purely additive, and a space that never claims one keeps
// working exactly as today.
func TestSpaceWithoutPublicSlugIsUnaffected(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	reloaded := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), reloaded.Record))
	require.Nil(t, reloaded.Data.PublicSlug)

	_, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "never-claimed")
	require.Error(t, err)
	require.True(t, slugs.IsSlugNotFound(err))
}

// TestRenamePublicSlug_TombstonesOldAndResolvesToSuccessor verifies
// requirement 5: rename is atomic, and the old slug keeps resolving (as a
// tombstone naming the successor) rather than disappearing.
func TestRenamePublicSlug_TombstonesOldAndResolvesToSuccessor(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "st-marys-village-hall",
	})
	require.NoError(t, err)

	got, err := RenamePublicSlug(ctx, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "st-marys-hall",
	})
	require.NoError(t, err)
	require.Equal(t, slugs.Slug("st-marys-hall"), got.Data.PublicSlug.Slug)

	// New slug resolves to the space.
	resolvedNew, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "st-marys-hall")
	require.NoError(t, err)
	require.False(t, resolvedNew.Tombstoned)
	require.Equal(t, spaceID, resolvedNew.Space.ID)

	// Old slug resolves as a tombstone naming the successor.
	resolvedOld, err := ResolvePublicSlug(context.Background(), db, publicSlugNamespace, "st-marys-village-hall")
	require.NoError(t, err)
	require.True(t, resolvedOld.Tombstoned)
	require.Equal(t, slugs.Slug("st-marys-hall"), resolvedOld.SuccessorSlug)

	// The old slug can never be claimed by a different target.
	otherSpaceID := coretypes.SpaceID("space2")
	otherSpace := newSpaceForPublicSlug(otherSpaceID, testUserID)
	insertPublicSlugFixtures(t, db, otherSpace.Record)
	_, err = ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: otherSpaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "st-marys-village-hall",
	})
	require.Error(t, err)
	require.True(t, slugs.IsSlugTaken(err), "expected ErrSlugTaken, got %v", err)
}

// TestRenamePublicSlug_RequiresExistingClaim verifies that renaming without
// a prior claim is refused with a distinct error pointing at ClaimPublicSlug.
func TestRenamePublicSlug_RequiresExistingClaim(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space1")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := RenamePublicSlug(ctx, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "st-marys-hall",
	})
	require.ErrorIs(t, err, ErrNoPublicSlugToRename)
}

// Invalid scopes must fail before any claim is written, and ordinary membership
// does not let a caller claim a product namespace its space does not own.
func TestPublicSlugOwnerBinding(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForPublicSlug("ownedspace", testUserID)
	insertPublicSlugFixtures(t, db, space.Record)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	for _, namespace := range []slugs.Namespace{
		{ExtensionID: "communitycentrum", Kind: "space", SpaceID: "ownedspace"},
		{ExtensionID: "communitycentrum", Kind: "other"},
		{ExtensionID: "unknown", Kind: "space"},
	} {
		_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "ownedspace"}, Namespace: namespace, Slug: "hall"})
		require.Error(t, err)
		_, err = ResolvePublicSlug(context.Background(), db, namespace, "hall")
		require.Error(t, err)
	}
	space.Data.Modules = nil
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, space.Record) }))
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "ownedspace"}, Namespace: publicSlugNamespace, Slug: "hall"})
	require.ErrorIs(t, err, facade.ErrBadRequest)
	rows, err := slugs.Enumerate(ctx, db, publicSlugNamespace)
	require.NoError(t, err)
	require.Empty(t, rows)
}
