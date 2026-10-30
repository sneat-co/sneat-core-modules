//go:build integration

package facade4invitus

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	dalrecord "github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// Real Firestore semantics that the memory DAL lacks: a query sees only the
// collection it names, and an equality filter never matches a missing field.
func TestRevokeSpaceInvitesFirestoreEmulatorFindsStoredInvites(t *testing.T) {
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

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	spaceID := coretypes.SpaceID("revoke" + suffix)
	ownerID := revokeOwnerID + suffix
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, revokeTestSpace(ownerID, revokeMemberID).Data)
	owner := revokeTestUser(ownerID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.SetMulti(ctx, []dalrecord.Record{space.Record, owner.Record})
	}))

	invites := client.Collection("ext").Doc("invitus").Collection(InvitesCollection)
	stored := func(id string, fields map[string]any) string {
		t.Helper()
		id += suffix
		fields["spaceID"] = string(spaceID)
		_, err := invites.Doc(id).Set(ctx, fields)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = invites.Doc(id).Delete(context.Background()) })
		return id
	}
	pending := stored("pending", map[string]any{"status": "pending"})
	noStatus := stored("nostatus", map[string]any{"pin": "1234"})
	emptyStatus := stored("emptystatus", map[string]any{"status": ""})
	accepted := stored("accepted", map[string]any{"status": "accepted"})
	// A decoy at the wrong root is never touched.
	decoy := client.Collection(InvitesCollection).Doc("decoy" + suffix)
	_, err = decoy.Set(ctx, map[string]any{"spaceID": string(spaceID), "status": "pending"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = decoy.Delete(context.Background()) })

	port := NewSpaceInvites()
	has, err := port.HasPendingSpaceInvitesInSession(ctx, db, spaceID)
	require.NoError(t, err)
	require.True(t, has)

	userCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctx, db), owner.ID)
	revoked, err := port.RevokePendingSpaceInvites(userCtx, spaceID)
	require.NoError(t, err)
	require.Equal(t, 3, revoked)
	status := func(ref *firestore.DocumentRef) any {
		t.Helper()
		snapshot, err := ref.Get(ctx)
		require.NoError(t, err)
		return snapshot.Data()["status"]
	}
	for _, id := range []string{pending, noStatus, emptyStatus} {
		require.Equal(t, string(dbo4invitus.InviteStatusRevoked), status(invites.Doc(id)), id)
	}
	require.Equal(t, "accepted", status(invites.Doc(accepted)))
	require.Equal(t, "pending", status(decoy))

	has, err = port.HasPendingSpaceInvitesInSession(ctx, db, spaceID)
	require.NoError(t, err)
	require.False(t, has)
}
