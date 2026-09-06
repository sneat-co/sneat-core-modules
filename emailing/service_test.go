package emailing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type testSent string

func (sent testSent) MessageID() string { return string(sent) }

type recordingEmailClient struct {
	mu     sync.Mutex
	emails []emails.Email
	err    error
}

func (client *recordingEmailClient) Send(_ context.Context, email emails.Email) (emails.Sent, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.emails = append(client.emails, email)
	if client.err != nil {
		return nil, client.err
	}
	return testSent("message-id"), nil
}

func (client *recordingEmailClient) sentEmails() []emails.Email {
	client.mu.Lock()
	defer client.mu.Unlock()
	return append([]emails.Email(nil), client.emails...)
}

func validEmailData(to string) *models4auth.EmailData {
	return &models4auth.EmailData{
		From:     "sender@example.com",
		To:       to,
		Subject:  "Test subject",
		BodyText: "Test body",
	}
}

func installTestEmailDAL(t *testing.T) {
	t.Helper()
	previous := common4all.Email
	common4all.Email = common4all.NewEmailDal()
	t.Cleanup(func() {
		common4all.Email = previous
	})
}

type failAfterInsertEmailDAL struct {
	common4all.EmailDal
	err        error
	insertedID string
}

func (d *failAfterInsertEmailDAL) InsertEmail(ctx context.Context, tx dal.ReadwriteTransaction, data *models4auth.EmailData) (models4auth.Email, error) {
	email, err := d.EmailDal.InsertEmail(ctx, tx, data)
	if err != nil {
		return email, err
	}
	d.insertedID = email.ID
	return email, d.err
}

func TestService_CreateEmail_GeneratedIDIsVisibleToSchedulerAfterCommit(t *testing.T) {
	installTestEmailDAL(t)

	for _, recipient := range []string{"one@example.com", "two@example.com"} {
		recipient := recipient
		t.Run(recipient, func(t *testing.T) {
			t.Parallel()

			db := sneatcoretesting.NewMemoryDB()
			var delayedID string
			service := NewService(
				db,
				func(context.Context) (emails.Client, error) {
					t.Fatal("email client provider should not be called while queueing")
					return nil, nil
				},
				WithDelaySendEmail(func(ctx context.Context, id string) error {
					delayedID = id
					stored := models4auth.NewEmail(id, nil)
					return db.Get(ctx, stored.Record)
				}),
			)

			id, err := service.CreateEmailRecordAndQueueForSending(context.Background(), validEmailData(recipient))
			if err != nil {
				t.Fatalf("CreateEmailRecordAndQueueForSending: %v", err)
			}
			if id == "" || delayedID != id {
				t.Fatalf("id=%q delayedID=%q, want the same generated string ID", id, delayedID)
			}

			stored := models4auth.NewEmail(id, nil)
			if err := db.Get(context.Background(), stored.Record); err != nil {
				t.Fatalf("load queued email: %v", err)
			}
			if stored.Data.To != recipient || stored.Data.Status != "queued" {
				t.Fatalf("stored email = %+v", stored.Data)
			}
		})
	}
}

func TestSendEmail_ContextProvidersAreIsolated(t *testing.T) {
	for _, messageID := range []string{"message-1", "message-2"} {
		messageID := messageID
		t.Run(messageID, func(t *testing.T) {
			t.Parallel()

			client := &clientWithMessageID{messageID: messageID}
			ctx := WithEmailClient(context.Background(), client)
			got, err := SendEmail(ctx, emails.Email{Text: "body"})
			if err != nil {
				t.Fatalf("SendEmail: %v", err)
			}
			if got != messageID {
				t.Fatalf("message ID = %q, want %q", got, messageID)
			}
		})
	}
}

type clientWithMessageID struct {
	messageID string
}

func (client *clientWithMessageID) Send(context.Context, emails.Email) (emails.Sent, error) {
	return testSent(client.messageID), nil
}

func TestService_SendEmail_ProviderError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("email provider unavailable")
	service := NewService(sneatcoretesting.NewMemoryDB(), func(context.Context) (emails.Client, error) {
		return nil, wantErr
	})
	_, err := service.SendEmail(context.Background(), emails.Email{Text: "body"})
	if !errors.Is(err, wantErr) {
		t.Fatalf("SendEmail error = %v, want %v", err, wantErr)
	}
}

func TestUninitializedEmailClientProvider_ReturnsError(t *testing.T) {
	client, err := uninitializedEmailClientProvider(context.Background())
	if client != nil {
		t.Fatalf("uninitialized email client = %T, want nil", client)
	}
	if !errors.Is(err, ErrEmailClientNotInitialized) {
		t.Fatalf("uninitialized provider error = %v, want %v", err, ErrEmailClientNotInitialized)
	}
}

func TestCreateEmailRecordAndQueueForSending_DBProviderError(t *testing.T) {
	t.Parallel()

	wantErr := errors.New("DB provider unavailable")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, wantErr
	})
	_, err := CreateEmailRecordAndQueueForSending(ctx, validEmailData("user@example.com"))
	if !errors.Is(err, wantErr) {
		t.Fatalf("CreateEmailRecordAndQueueForSending error = %v, want %v", err, wantErr)
	}
}

func TestService_InsertTransactionErrorNeverEnqueuesOrCommits(t *testing.T) {
	wantErr := errors.New("insert transaction callback failed")
	dalWithFailure := &failAfterInsertEmailDAL{
		EmailDal: common4all.NewEmailDal(),
		err:      wantErr,
	}
	previous := common4all.Email
	common4all.Email = dalWithFailure
	t.Cleanup(func() { common4all.Email = previous })

	db := sneatcoretesting.NewMemoryDB()
	enqueued := false
	service := NewService(
		db,
		func(context.Context) (emails.Client, error) { return &recordingEmailClient{}, nil },
		WithDelaySendEmail(func(context.Context, string) error {
			enqueued = true
			return nil
		}),
	)
	_, err := service.CreateEmailRecordAndQueueForSending(context.Background(), validEmailData("rollback@example.com"))
	if !errors.Is(err, wantErr) {
		t.Fatalf("CreateEmailRecordAndQueueForSending error = %v, want %v", err, wantErr)
	}
	if enqueued {
		t.Fatal("failed transaction enqueued an email")
	}
	if dalWithFailure.insertedID == "" {
		t.Fatal("test did not reach generated-ID insertion")
	}
	rolledBack := models4auth.NewEmail(dalWithFailure.insertedID, nil)
	if err := db.Get(context.Background(), rolledBack.Record); !record.IsNotFound(err) {
		t.Fatalf("rolled-back email lookup error = %v, want not found", err)
	}
}

func TestService_EnqueueFailureLeavesQueuedRecord(t *testing.T) {
	installTestEmailDAL(t)

	wantErr := errors.New("queue unavailable")
	db := sneatcoretesting.NewMemoryDB()
	service := NewService(
		db,
		func(context.Context) (emails.Client, error) { return &recordingEmailClient{}, nil },
		WithDelaySendEmail(func(context.Context, string) error { return wantErr }),
	)
	id, err := service.CreateEmailRecordAndQueueForSending(context.Background(), validEmailData("queued@example.com"))
	if !errors.Is(err, wantErr) {
		t.Fatalf("CreateEmailRecordAndQueueForSending error = %v, want %v", err, wantErr)
	}
	if id == "" {
		t.Fatal("enqueue failure lost the committed email ID")
	}
	stored := models4auth.NewEmail(id, nil)
	if err := db.Get(context.Background(), stored.Record); err != nil {
		t.Fatalf("load queued email after enqueue failure: %v", err)
	}
	if stored.Data.Status != "queued" {
		t.Fatalf("status after enqueue failure = %q, want queued", stored.Data.Status)
	}
}

func TestService_GeneratedStringIDFlowsThroughDelayedSendLifecycle(t *testing.T) {
	installTestEmailDAL(t)

	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	queued := validEmailData("recipient@example.com")

	client := &recordingEmailClient{}
	sentAt := time.Date(2026, time.July, 20, 12, 30, 0, 0, time.UTC)
	var delayedID string
	service := NewService(
		db,
		func(context.Context) (emails.Client, error) { return client, nil },
		WithDelaySendEmail(func(_ context.Context, id string) error {
			delayedID = id
			return nil
		}),
		WithNow(func() time.Time { return sentAt }),
	)
	id, err := service.CreateEmailRecordAndQueueForSending(ctx, queued)
	if err != nil {
		t.Fatalf("CreateEmailRecordAndQueueForSending: %v", err)
	}
	if id == "" || delayedID != id {
		t.Fatalf("id=%q delayedID=%q, want the same generated string ID", id, delayedID)
	}
	stored := models4auth.NewEmail(id, nil)
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatalf("load queued email: %v", err)
	}
	if stored.Data.Status != "queued" {
		t.Fatalf("status before delayed send = %q, want queued", stored.Data.Status)
	}

	if err := service.delayedSendEmail(ctx, id); err != nil {
		t.Fatalf("delayedSendEmail: %v", err)
	}

	if sent := client.sentEmails(); len(sent) != 1 || sent[0].To[0] != queued.To {
		t.Fatalf("sent emails = %+v", sent)
	}
	stored = models4auth.NewEmail(id, nil)
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatalf("load sent email: %v", err)
	}
	if stored.Data.Status != "sent" || stored.Data.AwsSesMessageID != "message-id" || !stored.Data.DtSent.Equal(sentAt) {
		t.Fatalf("stored sent email = %+v", stored.Data)
	}
}
