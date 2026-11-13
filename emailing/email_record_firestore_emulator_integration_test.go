//go:build integration

package emailing

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/access"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
)

// The queued-email record is written through the database exactly as
// production resolves it: a dalgo2firestore handle registered as the Sneat DB
// and wrapped by facade.GetSneatDB with the mandatory root placement policy.
// A memory adapter cannot prove this, because ProtectSneatDB skips
// non-Firestore adapters.
func TestEmailRecordFirestoreEmulatorPlacement(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	installTestEmailDAL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	raw := dalgo2firestore.NewDatabase("(default)", client)
	ctx = facade.WithSneatDB(ctx, raw)

	subject := "placement-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	data := validEmailData("recipient@example.com")
	data.Subject = subject

	_, err = CreateEmailRecordAndQueueForSending(ctx, data)
	require.Error(t, err)
	require.True(t, errors.Is(err, access.ErrAccessDenied), "expected placement refusal, got: %v", err)
	t.Logf("refused as expected: %v", err)

	// Nothing reached the unapproved root.
	docs := client.Collection(models4auth.EmailKind).Where("Subject", "==", subject).Documents(ctx)
	defer docs.Stop()
	_, err = docs.Next()
	require.ErrorIs(t, err, iterator.Done)
}
