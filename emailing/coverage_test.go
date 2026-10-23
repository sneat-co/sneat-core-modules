package emailing

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/delaying"
	"github.com/strongo/strongoapp/person"
)

func assertPanic(t *testing.T, name string, f func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic", name)
		}
	}()
	f()
}

func TestService_PanicsAndValidation(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	provider := func(context.Context) (emails.Client, error) { return &recordingEmailClient{}, nil }

	assertPanic(t, "WithDelaySendEmail nil", func() { WithDelaySendEmail(nil) })
	assertPanic(t, "WithNow nil", func() { WithNow(nil) })
	assertPanic(t, "NewService nil db", func() { NewService(nil, provider) })
	assertPanic(t, "NewService nil provider", func() { NewService(db, nil) })
	assertPanic(t, "NewService nil option", func() { NewService(db, provider, nil) })
	assertPanic(t, "WithEmailClient nil client", func() { WithEmailClient(ctx, nil) })
	assertPanic(t, "WithEmailClientProvider nil ctx", func() { WithEmailClientProvider(nil, provider) }) //nolint:staticcheck // nil context is the panic under test
	assertPanic(t, "WithEmailClientProvider nil provider", func() { WithEmailClientProvider(ctx, nil) })
	assertPanic(t, "SetDefaultEmailClientProvider nil", func() { SetDefaultEmailClientProvider(nil) })

	svc := NewService(db, provider)
	assertPanic(t, "SendEmail empty body", func() {
		_, _ = svc.SendEmail(ctx, emails.Email{})
	})
}

func TestSetDefaultEmailClientProvider(t *testing.T) {
	defaultEmailClientProviderMu.Lock()
	prev := defaultEmailClientProvider
	defaultEmailClientProviderMu.Unlock()
	t.Cleanup(func() {
		defaultEmailClientProviderMu.Lock()
		defaultEmailClientProvider = prev
		defaultEmailClientProviderMu.Unlock()
	})

	client := &recordingEmailClient{}
	SetDefaultEmailClientProvider(func(context.Context) (emails.Client, error) {
		return client, nil
	})

	c, err := GetEmailClient(context.Background())
	if err != nil || c != client {
		t.Fatalf("expected client, got %v, err=%v", c, err)
	}
}

func TestSendEmail_ErrorPaths(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	// Provider error
	errProvider := func(context.Context) (emails.Client, error) {
		return nil, errors.New("provider error")
	}
	svc := NewService(db, errProvider)
	if _, err := svc.SendEmail(ctx, emails.Email{Text: "hello"}); err == nil || err.Error() != "provider error" {
		t.Fatalf("expected provider error, got %v", err)
	}

	// Client send error
	sendErr := errors.New("client send error")
	client := &recordingEmailClient{err: sendErr}
	svc = NewService(db, func(context.Context) (emails.Client, error) { return client, nil })
	if _, err := svc.SendEmail(ctx, emails.Email{Text: "hello"}); !errors.Is(err, sendErr) {
		t.Fatalf("expected send error, got %v", err)
	}
}

func TestConfirmationEmail_Branches(t *testing.T) {
	installTestEmailDAL(t)
	db := sneatcoretesting.NewMemoryDB()

	user := dbo4userus.NewUserEntry("u1")
	user.Data.Names = &person.NameFields{FullName: "John Doe"}
	userEmail := models4auth.NewUserEmail("user@example.com", nil)

	// ServiceFromContext error
	ctxWithErr := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("db error")
	})
	if err := CreateConfirmationEmailAndQueueForSending(ctxWithErr, user, userEmail); err == nil {
		t.Fatal("expected error when DB is missing from context")
	}

	// Success with context
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return db, nil
	})
	ctx = WithEmailClient(ctx, &recordingEmailClient{})

	prevDelay := delayEmail
	t.Cleanup(func() { delayEmail = prevDelay })
	delayEmail = delaying.NewDelayer(
		"test",
		func() {},
		func(context.Context, delaying.Params, ...any) error { return nil },
		func(context.Context, delaying.Params, ...[]any) error { return nil },
	)

	if err := CreateConfirmationEmailAndQueueForSending(ctx, user, userEmail); err != nil {
		t.Fatalf("CreateConfirmationEmailAndQueueForSending: %v", err)
	}

	// Package-level CreateEmailRecordAndQueueForSending
	if _, err := CreateEmailRecordAndQueueForSending(ctx, validEmailData("another@example.com")); err != nil {
		t.Fatalf("CreateEmailRecordAndQueueForSending: %v", err)
	}
}

func TestDelayedSendEmail_Branches(t *testing.T) {
	installTestEmailDAL(t)
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	client := &recordingEmailClient{}
	svc := NewService(
		db,
		func(context.Context) (emails.Client, error) { return client, nil },
		WithDelaySendEmail(func(context.Context, string) error { return nil }),
	)

	// Not found
	if err := svc.delayedSendEmail(ctx, "nonexistent"); err != nil {
		t.Fatalf("expected nil on not found, got %v", err)
	}

	// Wrong status (not queued)
	id1, err := svc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("c@d.com"))
	if err != nil {
		t.Fatal(err)
	}
	// Update status to sent directly
	_ = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		r := models4auth.NewEmail(id1, nil)
		if err := tx.Get(ctx, r.Record); err != nil {
			return err
		}
		r.Data.Status = "sent"
		return tx.Set(ctx, r.Record)
	})
	if err := svc.delayedSendEmail(ctx, id1); err != nil {
		t.Fatalf("expected nil on wrong status, got %v", err)
	}

	// SendEmail error path in delayedSendEmail
	failingClient := &recordingEmailClient{err: errors.New("ses fail")}
	failingSvc := NewService(
		db,
		func(context.Context) (emails.Client, error) { return failingClient, nil },
		WithDelaySendEmail(func(context.Context, string) error { return nil }),
	)
	id2, err := failingSvc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("e2@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if err := failingSvc.delayedSendEmail(ctx, id2); err != nil {
		t.Fatalf("expected nil after handling send error, got %v", err)
	}

	// Check status is error
	stored := models4auth.NewEmail(id2, nil)
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatal(err)
	}
	if stored.Data.Status != "error" {
		t.Fatalf("expected status error, got %s", stored.Data.Status)
	}

	// DelayedSendEmail via package-level with context
	ctxWithDB := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return db, nil
	})
	ctxWithDB = WithEmailClient(ctxWithDB, client)
	prevDelay := delayEmail
	t.Cleanup(func() { delayEmail = prevDelay })
	delayEmail = delaying.NewDelayer(
		"test",
		func() {},
		func(context.Context, delaying.Params, ...any) error { return nil },
		func(context.Context, delaying.Params, ...[]any) error { return nil },
	)

	id3, err := CreateEmailRecordAndQueueForSending(ctxWithDB, validEmailData("e3@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if err := delayedSendEmail(ctxWithDB, id3); err != nil {
		t.Fatalf("delayedSendEmail: %v", err)
	}
}

func TestDelaySendEmail_Success(t *testing.T) {
	prev := delayEmail
	t.Cleanup(func() { delayEmail = prev })

	var enqueuedID string
	delayEmail = delaying.NewDelayer(
		"test",
		func() {},
		func(ctx context.Context, params delaying.Params, args ...any) error {
			if len(args) > 0 {
				enqueuedID = args[0].(string)
			}
			return nil
		},
		func(context.Context, delaying.Params, ...[]any) error { return nil },
	)

	if err := DelaySendEmail(context.Background(), "my-id"); err != nil {
		t.Fatalf("DelaySendEmail: %v", err)
	}
	if enqueuedID != "my-id" {
		t.Fatalf("expected my-id, got %q", enqueuedID)
	}
}

type mockEmailDal struct {
	common4all.EmailDal
	getEmailByIDFunc func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error)
	updateEmailFunc  func(ctx context.Context, tx dal.ReadwriteTransaction, email models4auth.Email) error
}

func (m *mockEmailDal) GetEmailByID(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
	if m.getEmailByIDFunc != nil {
		return m.getEmailByIDFunc(ctx, tx, id)
	}
	return m.EmailDal.GetEmailByID(ctx, tx, id)
}

func (m *mockEmailDal) UpdateEmail(ctx context.Context, tx dal.ReadwriteTransaction, email models4auth.Email) error {
	if m.updateEmailFunc != nil {
		return m.updateEmailFunc(ctx, tx, email)
	}
	return m.EmailDal.UpdateEmail(ctx, tx, email)
}

func TestDelayedSendEmail_TransactionFailures(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()

	mock := &mockEmailDal{EmailDal: common4all.NewEmailDal()}
	prev := common4all.Email
	common4all.Email = mock
	t.Cleanup(func() { common4all.Email = prev })

	// 1. First tx error (generic DB error)
	mock.getEmailByIDFunc = func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
		return models4auth.Email{}, errors.New("db error")
	}
	svc := NewService(
		db,
		func(context.Context) (emails.Client, error) { return &recordingEmailClient{}, nil },
		WithDelaySendEmail(func(context.Context, string) error { return nil }),
	)
	if err := svc.delayedSendEmail(ctx, "id1"); err == nil || !strings.Contains(err.Error(), "db error") {
		t.Fatalf("expected db error, got %v", err)
	}

	// 2. Second tx error when SendEmail fails
	failingClient := &recordingEmailClient{err: errors.New("send fail")}
	failingSvc := NewService(
		db,
		func(context.Context) (emails.Client, error) { return failingClient, nil },
		WithDelaySendEmail(func(context.Context, string) error { return nil }),
	)

	// 2a. Second tx: GetEmailByID fails
	id2, err := failingSvc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("fail2a@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	getCount := 0
	mock.getEmailByIDFunc = func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
		getCount++
		if getCount == 2 {
			return models4auth.Email{}, errors.New("get fail in send error tx")
		}
		return mock.EmailDal.GetEmailByID(ctx, tx, id)
	}
	if err := failingSvc.delayedSendEmail(ctx, id2); err != nil {
		t.Fatalf("expected nil even if error tx fails, got %v", err)
	}

	// 2b. Second tx: email status is not "sending"
	id2b, err := failingSvc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("fail2b@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	getCount = 0
	mock.getEmailByIDFunc = func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
		getCount++
		if getCount == 2 {
			e, err := mock.EmailDal.GetEmailByID(ctx, tx, id)
			e.Data.Status = "wrong"
			return e, err
		}
		return mock.EmailDal.GetEmailByID(ctx, tx, id)
	}
	if err := failingSvc.delayedSendEmail(ctx, id2b); err != nil {
		t.Fatalf("expected nil even if error tx has wrong status, got %v", err)
	}

	// 3. Third tx error when SendEmail succeeds
	client := &recordingEmailClient{}
	successSvc := NewService(
		db,
		func(context.Context) (emails.Client, error) { return client, nil },
		WithDelaySendEmail(func(context.Context, string) error { return nil }),
	)

	// 3a. Third tx: GetEmailByID fails
	id3a, err := successSvc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("succ3a@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	getCount = 0
	mock.getEmailByIDFunc = func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
		getCount++
		if getCount == 2 {
			return models4auth.Email{}, errors.New("get fail in success tx")
		}
		return mock.EmailDal.GetEmailByID(ctx, tx, id)
	}
	if err := successSvc.delayedSendEmail(ctx, id3a); err != nil {
		t.Fatalf("expected nil even if success tx fails, got %v", err)
	}

	// 3b. Third tx: email status is not "sending"
	id3b, err := successSvc.CreateEmailRecordAndQueueForSending(ctx, validEmailData("succ3b@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	getCount = 0
	mock.getEmailByIDFunc = func(ctx context.Context, tx dal.ReadSession, id string) (models4auth.Email, error) {
		getCount++
		if getCount == 2 {
			e, err := mock.EmailDal.GetEmailByID(ctx, tx, id)
			e.Data.Status = "wrong"
			return e, err
		}
		return mock.EmailDal.GetEmailByID(ctx, tx, id)
	}
	if err := successSvc.delayedSendEmail(ctx, id3b); err != nil {
		t.Fatalf("expected nil even if success tx has wrong status, got %v", err)
	}
}
