package emailing

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type testEmailDAL struct{}

func (testEmailDAL) InsertEmail(ctx context.Context, tx dal.ReadwriteTransaction, data *models4auth.EmailData) (models4auth.Email, error) {
	email := models4auth.NewEmail(1, data)
	return email, tx.Insert(ctx, email.Record)
}

func (testEmailDAL) UpdateEmail(ctx context.Context, tx dal.ReadwriteTransaction, email models4auth.Email) error {
	return tx.Set(ctx, email.Record)
}

func (testEmailDAL) GetEmailByID(ctx context.Context, tx dal.ReadSession, id int64) (models4auth.Email, error) {
	email := models4auth.NewEmail(id, nil)
	return email, tx.Get(ctx, email.Record)
}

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
	common4all.Email = testEmailDAL{}
	t.Cleanup(func() {
		common4all.Email = previous
	})
}

func TestService_CreateEmail_ParallelDBIsolation(t *testing.T) {
	installTestEmailDAL(t)

	for _, recipient := range []string{"one@example.com", "two@example.com"} {
		recipient := recipient
		t.Run(recipient, func(t *testing.T) {
			t.Parallel()

			db := sneatcoretesting.NewMemoryDB()
			var delayedID int64
			service := NewService(
				db,
				func(context.Context) (emails.Client, error) {
					t.Fatal("email client provider should not be called while queueing")
					return nil, nil
				},
				WithDelaySendEmail(func(_ context.Context, id int64) error {
					delayedID = id
					return nil
				}),
			)

			id, err := service.CreateEmailRecordAndQueueForSending(context.Background(), validEmailData(recipient))
			if err != nil {
				t.Fatalf("CreateEmailRecordAndQueueForSending: %v", err)
			}
			if id != 1 || delayedID != id {
				t.Fatalf("id=%d delayedID=%d, want both 1", id, delayedID)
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

func TestService_DelayedSendUsesInjectedClientAndClock(t *testing.T) {
	installTestEmailDAL(t)

	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	queued := validEmailData("recipient@example.com")
	queued.Status = "queued"
	if err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := common4all.Email.InsertEmail(ctx, tx, queued)
		return err
	}); err != nil {
		t.Fatalf("seed queued email: %v", err)
	}

	client := &recordingEmailClient{}
	sentAt := time.Date(2026, time.July, 20, 12, 30, 0, 0, time.UTC)
	service := NewService(
		db,
		func(context.Context) (emails.Client, error) { return client, nil },
		WithNow(func() time.Time { return sentAt }),
	)
	if err := service.delayedSendEmail(ctx, 1); err != nil {
		t.Fatalf("delayedSendEmail: %v", err)
	}

	if sent := client.sentEmails(); len(sent) != 1 || sent[0].To[0] != queued.To {
		t.Fatalf("sent emails = %+v", sent)
	}
	stored := models4auth.NewEmail(1, nil)
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatalf("load sent email: %v", err)
	}
	if stored.Data.Status != "sent" || stored.Data.AwsSesMessageID != "message-id" || !stored.Data.DtSent.Equal(sentAt) {
		t.Fatalf("stored sent email = %+v", stored.Data)
	}
}
