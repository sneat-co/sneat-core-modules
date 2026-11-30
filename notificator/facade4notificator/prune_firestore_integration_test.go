//go:build integration

package facade4notificator

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// Real Firestore field-path deletes, which the memory DAL does not fully model:
// pruning finished events removes nested map entries (and emptied parents) in
// the same single update as the queue-state changes.
func TestSendUserNotificationsPruneFirestoreEmulator(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	db := dalgo2firestore.NewDatabase("(default)", client)
	setupDelayers(t)

	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-36 * 24 * time.Hour)
	fresh := now.Add(-time.Hour)
	userID := "prune-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]

	entry := entries4notificator.NewNotificatorUserEntry(userID)
	entry.Data.Extensions = map[string]models4notificator.SubjectsByType{
		"extGone": {"t": {"s": {"a": finishedAt(const4notificator.NotificationStatusSent, old, old)}}},
		"extKept": {"t": {
			"s":    {"old": finishedAt(const4notificator.NotificationStatusError, old, old), "fresh": finishedAt(const4notificator.NotificationStatusSent, fresh, fresh), "open": finishedAt(const4notificator.NotificationStatusDelayed, old, old)},
			"sGon": {"old": finishedAt(const4notificator.NotificationStatusMuted, old, old)},
		}},
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, entry.Record)
	}))

	_, err = NewService(db).SendUserNotifications(ctx, userID)
	require.NoError(t, err)

	got := entries4notificator.NewNotificatorUserEntry(userID)
	require.NoError(t, db.Get(ctx, got.Record))
	require.NotContains(t, got.Data.Extensions, "extGone")
	subjects := got.Data.Extensions["extKept"]["t"]
	require.NotContains(t, subjects, "sGon")
	require.Len(t, subjects["s"], 2)
	require.Contains(t, subjects["s"], "fresh")
	require.Equal(t, const4notificator.NotificationStatusQueued, subjects["s"]["open"].Status)
}
