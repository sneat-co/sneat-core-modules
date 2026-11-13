//go:build integration

package emailing

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-go-core/emails"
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
//
// Before the fix the insert targeted the unapproved root "EmailAddress" and
// was refused with access.ErrAccessDenied. The record now lives at
// ext/emailing/emails/{id}.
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
	protected, err := facade.GetSneatDB(ctx)
	require.NoError(t, err)

	mailer := &recordingEmailClient{}
	var queued []string
	service := NewService(protected, func(context.Context) (emails.Client, error) { return mailer, nil },
		WithDelaySendEmail(func(_ context.Context, id string) error {
			queued = append(queued, id)
			return nil
		}))

	subject := "placement-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	data := validEmailData("recipient@example.com")
	data.Subject = subject

	id, err := service.CreateEmailRecordAndQueueForSending(ctx, data)
	require.NoError(t, err)
	require.NotEmpty(t, id)
	require.Equal(t, []string{id}, queued)

	doc := client.Collection("ext").Doc(models4auth.EmailingExtensionID).Collection(models4auth.EmailsCollection).Doc(id)
	t.Cleanup(func() { _, _ = doc.Delete(context.Background()) })
	snapshot, err := doc.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, "queued", snapshot.Data()["Status"])
	require.Equal(t, subject, snapshot.Data()["Subject"])

	require.NoError(t, service.delayedSendEmail(ctx, id))
	require.Len(t, mailer.sentEmails(), 1)
	snapshot, err = doc.Get(ctx)
	require.NoError(t, err)
	require.Equal(t, "sent", snapshot.Data()["Status"])
	require.Equal(t, "message-id", snapshot.Data()["AwsSesMessageID"])

	// Nothing reached the former, unapproved root.
	docs := client.Collection("EmailAddress").Where("Subject", "==", subject).Documents(ctx)
	defer docs.Stop()
	_, err = docs.Next()
	require.ErrorIs(t, err, iterator.Done)
}
