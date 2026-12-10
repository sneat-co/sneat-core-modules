//go:build integration

package facade4spaceus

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
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

func TestCapabilityReservationFirestoreEmulatorRoundtrip(t *testing.T) {
	spaceID := coretypes.SpaceID("precision_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20])
	require.NoError(t, dbo4spaceus.ValidateSpaceID(spaceID), "fixture must obey Core Space ID limits even without an emulator")
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	db := dalgo2firestore.NewDatabase("(default)", client)
	// Unique per run, like the space: a run that died before cleanup must not
	// make the next one's user insert fail.
	actorID := "precision_member_" + string(spaceID)
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	// The member's brief of the space, which the reservation's new marker
	// must reach through real Firestore field-path writes.
	insertBriefUser(t, db, actorID, map[string]*dbo4userus.UserSpaceBrief{string(spaceID): companyBrief(nil, "")})
	userCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), actorID)
	clock := time.Date(2026, time.October, 6, 12, 0, 0, 123456789, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	request := capabilityRequest(spaceID)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cleanupCancel()
		space := client.Collection(dbo4spaceus.SpacesCollection).Doc(string(spaceID))
		_, cleanupErr := space.Collection(dbo4spaceus.CapabilityReservationsCollection).Doc(digest(request.CommandID)).Delete(cleanupCtx)
		require.NoError(t, cleanupErr)
		_, cleanupErr = space.Delete(cleanupCtx)
		require.NoError(t, cleanupErr)
		_, cleanupErr = client.Collection(dbo4userus.UsersCollection).Doc(actorID).Delete(cleanupCtx)
		require.NoError(t, cleanupErr)
	})
	first, err := authority.Reserve(userCtx, request)
	require.NoError(t, err)
	require.Equal(t, []string{"games"}, loadBrief(t, db, actorID, spaceID).Modules)
	assertUserValid(t, db, actorID)
	// Read through the actual SDK/DAL, without a test truncation update.
	snapshot, err := client.Collection(dbo4spaceus.SpacesCollection).Doc(string(spaceID)).Collection(dbo4spaceus.CapabilityReservationsCollection).Doc(first.CommandDigest).Get(ctx)
	require.NoError(t, err)
	var stored dbo4spaceus.CapabilityReservationDbo
	require.NoError(t, snapshot.DataTo(&stored))
	require.NoError(t, stored.Validate())
	require.Equal(t, clock.Truncate(time.Microsecond), stored.IssuedAt)
	require.Equal(t, first, reservationFromDbo(spaceID, stored))
	require.NoError(t, authority.ValidateReservation(userCtx, first))
	replay, err := authority.Reserve(userCtx, request)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	clock = first.ExpiresAt.Add(-time.Nanosecond)
	require.NoError(t, authority.ValidateReservation(userCtx, first))
	clock = first.ExpiresAt
	require.ErrorIs(t, authority.ValidateReservation(userCtx, first), ErrCapabilityReservationExpired)
	clock = clock.Add(789 * time.Nanosecond)
	renewed, err := authority.Reserve(userCtx, request)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, renewed.ID)
	require.NoError(t, authority.ValidateReservation(userCtx, renewed))
	require.ErrorIs(t, authority.ValidateReservation(userCtx, first), ErrCapabilityReservationNotFound)
	setSpaceModules(t, db, spaceID)
	require.ErrorIs(t, authority.ValidateReservation(userCtx, renewed), facade.ErrUnauthorized)
}
