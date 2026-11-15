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
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// TestInitEnsuresMissingDefaultSpacesFirestoreEmulator runs runEnsureDefaultSpacesCases through
// dalgo2firestore against the test-owned Firestore emulator. Each run uses fresh user IDs.
func TestInitEnsuresMissingDefaultSpacesFirestoreEmulator(t *testing.T) {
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
	run := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	runEnsureDefaultSpacesCases(t, "ensure-"+run+"-", func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
		return facade.NewContextWithUserID(facade.WithSneatDB(baseCtx, db), userID), db
	})
}

// TestInitEnsureDefaultSpacesEdgeCasesFirestoreEmulator runs runEnsureDefaultSpacesEdgeCases on the emulator.
func TestInitEnsureDefaultSpacesEdgeCasesFirestoreEmulator(t *testing.T) {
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
	run := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	runEnsureDefaultSpacesEdgeCases(t, "edge-"+run+"-", func(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
		return facade.NewContextWithUserID(facade.WithSneatDB(baseCtx, db), userID), db
	})
}
