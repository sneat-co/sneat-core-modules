package notificator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/sneat-co/sneat-core-modules/core/queues"
	"github.com/sneat-co/sneat-core-modules/emailing"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-go-core/emails"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/delaying"
)

func TestExtension_RegisteredEmailWorkerPersistsUnavailableDeliveryError(t *testing.T) {
	previousEmailDAL := common4all.Email
	common4all.Email = common4all.NewEmailDal()
	t.Cleanup(func() { common4all.Email = previousEmailDAL })

	db := sneatcoretesting.NewMemoryDB()
	deliveryErr := errors.New("email delivery provider unavailable")
	ctx := emailing.WithEmailClientProvider(facade.WithSneatDB(context.Background(), db), func(context.Context) (emails.Client, error) {
		return nil, deliveryErr
	})
	registered := make(map[string]any)
	var enqueuedID string

	mustRegister := func(key string, implementation any) delaying.Delayer {
		registered[key] = implementation
		return delaying.NewDelayer(
			key,
			implementation,
			func(ctx context.Context, params delaying.Params, args ...any) error {
				if key != emailing.SendEmailTaskCode {
					return nil
				}
				if params.Queue() != queues.QueueEmails || params.Path() != emailing.SendEmailTaskCode {
					return fmt.Errorf("email delay params queue=%q path=%q", params.Queue(), params.Path())
				}
				if len(args) != 1 {
					return fmt.Errorf("email delay args count=%d, want 1", len(args))
				}
				id, ok := args[0].(string)
				if !ok || id == "" {
					return fmt.Errorf("email delay ID = %T(%v), want non-empty string", args[0], args[0])
				}
				stored := models4auth.NewEmail(id, nil)
				if err := db.Get(ctx, stored.Record); err != nil {
					return fmt.Errorf("scheduler cannot read committed email %q: %w", id, err)
				}
				if stored.Data.Status != "queued" {
					return fmt.Errorf("committed email status=%q, want queued", stored.Data.Status)
				}
				enqueuedID = id
				handler, ok := implementation.(func(context.Context, string) error)
				if !ok {
					return fmt.Errorf("email worker has type %T", implementation)
				}
				return handler(ctx, id)
			},
			func(context.Context, delaying.Params, ...[]any) error { return nil },
		)
	}

	Extension().Register(extension.NewModuleRegistrationArgs(
		func(string, string, http.HandlerFunc) {},
		mustRegister,
	))

	handler, ok := registered[emailing.SendEmailTaskCode].(func(context.Context, string) error)
	if !ok {
		t.Fatalf("registered email handler has type %T", registered[emailing.SendEmailTaskCode])
	}
	if handler == nil {
		t.Fatal("registered email handler is nil")
	}

	receipt, err := channels4notificator.NewEmailSender("").Send(
		ctx,
		channels4notificator.RecipientAddress{Address: "housemate@example.test"},
		channels4notificator.RenderedMessage{Subject: "Housemate invite", Text: "Join the Space"},
	)
	if err != nil {
		t.Fatalf("send through registered host email pipeline: %v", err)
	}
	if enqueuedID == "" {
		t.Fatal("host email scheduler did not enqueue the generated ID")
	}
	if receipt.MessageID != "email:"+enqueuedID {
		t.Fatalf("receipt message ID=%q, want email:%s", receipt.MessageID, enqueuedID)
	}

	stored := models4auth.NewEmail(enqueuedID, nil)
	if err := db.Get(ctx, stored.Record); err != nil {
		t.Fatalf("load queued email: %v", err)
	}
	if stored.Data.To != "housemate@example.test" {
		t.Fatalf("queued email recipient=%q", stored.Data.To)
	}
	if stored.Data.Status != "error" {
		t.Fatalf("email status=%q, want error", stored.Data.Status)
	}
	if stored.Data.Error != deliveryErr.Error() {
		t.Fatalf("email delivery error=%q, want %q", stored.Data.Error, deliveryErr)
	}
}

func TestExtension_WithTwilioEnv(t *testing.T) {
	t.Setenv("TWILIO_ACCOUNT_SID", "AC123")
	t.Setenv("TWILIO_AUTH_TOKEN", "secret")
	t.Setenv("TWILIO_FROM_NUMBER", "+15551234567")

	ext := Extension()
	if string(ext.ID()) != const4notificator.ExtensionID {
		t.Fatalf("expected extension ID %q, got %q", const4notificator.ExtensionID, ext.ID())
	}
}
