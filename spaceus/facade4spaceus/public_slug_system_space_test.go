package facade4spaceus

import (
	"context"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

// ClaimPublicSlug and RenamePublicSlug write the Space record (its public
// slug) through the same RunSpaceWorkerWithUserContext + GetRecords pattern as
// the routes of issue #412, so a NON-member could claim or rename the public
// slug of a system Space. Same one-line fix, same refusal.

func newSystemSpaceForPublicSlug(t *testing.T, spaceID coretypes.SpaceID) *tzWriteCountingDB {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	space := newSpaceForPublicSlug(spaceID, testUserID)
	space.Data.Type = coretypes.SpaceTypeSystem
	space.Data.Title = "System slug space"
	insertPublicSlugFixtures(t, db, space.Record)
	return &tzWriteCountingDB{DB: db}
}

func storedPublicSlug(t *testing.T, db *tzWriteCountingDB, spaceID coretypes.SpaceID) *dbo4spaceus.PublicSlugInfo {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	return space.Data.PublicSlug
}

func TestClaimPublicSlug_SystemSpaceRequiresMembership(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_slug_claim")
	db := newSystemSpaceForPublicSlug(t, spaceID)
	request := dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "system-hall",
	}

	outsider := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "slug_outsider")
	_, err := ClaimPublicSlug(outsider, request)
	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Zero(t, db.writes)
	require.Nil(t, storedPublicSlug(t, db, spaceID))

	member := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err = ClaimPublicSlug(member, request)
	require.NoError(t, err)
	require.NotZero(t, db.writes)
	require.Equal(t, slugs.Slug("system-hall"), storedPublicSlug(t, db, spaceID).Slug)
}

func TestRenamePublicSlug_SystemSpaceRequiresMembership(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_slug_rename")
	db := newSystemSpaceForPublicSlug(t, spaceID)
	member := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(member, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "system-hall-a",
	})
	require.NoError(t, err)
	request := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "system-hall-b",
	}

	db.writes = 0
	outsider := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "slug_outsider")
	_, err = RenamePublicSlug(outsider, request)
	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Zero(t, db.writes)
	require.Equal(t, slugs.Slug("system-hall-a"), storedPublicSlug(t, db, spaceID).Slug)

	_, err = RenamePublicSlug(member, request)
	require.NoError(t, err)
	require.NotZero(t, db.writes)
	require.Equal(t, slugs.Slug("system-hall-b"), storedPublicSlug(t, db, spaceID).Slug)
}

// Carbon review F5.1 on sneat-co/sneat-core-modules#413, for ClaimPublicSlug:
// a member evicted between attempts gets the refusal and a zero Space.
func TestClaimPublicSlug_RetryAfterEvictionReturnsZeroSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_slug_claim_retry")
	retrying := evictMemberBeforeRetry(t, newSystemSpaceForPublicSlug(t, spaceID).DB, spaceID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), retrying), testUserID)

	space, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "system-hall-retry",
	})

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Equal(t, dbo4spaceus.SpaceEntry{}, space, "a refused call must not return attempt 1's Space")
}

// The same for RenamePublicSlug.
func TestRenamePublicSlug_RetryAfterEvictionReturnsZeroSpace(t *testing.T) {
	const spaceID = coretypes.SpaceID("sys_slug_rename_retry")
	db := newSystemSpaceForPublicSlug(t, spaceID).DB
	member := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(member, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "system-hall-retry-a",
	})
	require.NoError(t, err)
	retrying := evictMemberBeforeRetry(t, db, spaceID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), retrying), testUserID)

	space, err := RenamePublicSlug(ctx, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "system-hall-retry-b",
	})

	require.ErrorIs(t, err, dal4spaceus.ErrNotSpaceMember)
	require.Same(t, dal4spaceus.ErrNotSpaceMember, err, "the refusal must come back unwrapped")
	require.Equal(t, dbo4spaceus.SpaceEntry{}, space, "a refused call must not return attempt 1's Space")
}
