//go:build integration

package facade4auth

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
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// TestAbandonedWalletProfileFirestoreRoundtrip stores a raw profile that still
// carries the abandoned users/{uid}.wallet field (founder ruling 2026-12-05,
// "Hard cut over - no migration") in the real Firestore codec, then loads,
// validates and fully saves it through dalgo2firestore. The field is ignored
// on read and dropped by the full Set; every modelled field survives.
func TestAbandonedWalletProfileFirestoreRoundtrip(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	db := dalgo2firestore.NewDatabase("(default)", client)
	userID := "abandoned-wallet-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	doc := client.Collection(dbo4userus.UsersCollection).Doc(userID)

	_, err = doc.Set(ctx, map[string]any{
		"type":     "person",
		"gender":   "unknown",
		"ageGroup": "unknown",
		"status":   "active",
		"names": map[string]any{
			"firstName": "Firstname",
			"lastName":  "Lastname",
			"fullName":  "Firstname Lastname",
		},
		"createdAt":       time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		"createdBy":       "user",
		"created":         map[string]any{"client": map[string]any{"hostOrApp": "integration-test", "remoteAddr": "127.0.0.1"}},
		"preferredLocale": "en-US",
		"primaryCurrency": "EUR",
		"countryID":       "IE",
		"wallet": map[string]any{
			// Refused by the old model: an unregistered product and a negative balance.
			"askstage:EUR": map[string]any{"balance": -1, "held": 5, "lastTransaction": map[string]any{}},
		},
	})
	require.NoError(t, err)

	loaded := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := dal4userus.GetUser(ctx, tx, loaded); err != nil {
			return err
		}
		if err := loaded.Data.Validate(); err != nil {
			return err
		}
		return tx.Set(ctx, loaded.Record)
	}), "a profile carrying an abandoned wallet loads, validates and saves")

	snapshot, err := doc.Get(ctx)
	require.NoError(t, err)
	raw := snapshot.Data()
	assert.NotContains(t, raw, "wallet", "the full Set drops the abandoned field")
	assert.Equal(t, "EUR", raw["primaryCurrency"])
	assert.Equal(t, "IE", raw["countryID"])

	reloaded := dbo4userus.NewUserEntry(userID)
	require.NoError(t, db.Get(ctx, reloaded.Record))
	require.NoError(t, reloaded.Data.Validate())
	assert.Equal(t, "Firstname Lastname", reloaded.Data.Names.FullName)
}
