package emailing

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/delaying"
)

func TestInitDelaying_RegistersContextBoundaryHandler(t *testing.T) {
	previous := delayEmail
	t.Cleanup(func() { delayEmail = previous })

	var registeredKey string
	var registeredImplementation any
	delayer := delaying.NewDelayer(
		"test-email-delayer",
		func() {},
		func(context.Context, delaying.Params, ...any) error { return nil },
		func(context.Context, delaying.Params, ...[]any) error { return nil },
	)
	InitDelaying(func(key string, implementation any) delaying.Delayer {
		registeredKey = key
		registeredImplementation = implementation
		return delayer
	})

	if registeredKey != SendEmailTaskCode {
		t.Fatalf("registered key = %q, want %q", registeredKey, SendEmailTaskCode)
	}
	handler, ok := registeredImplementation.(func(context.Context, string) error)
	if !ok {
		t.Fatalf("registered implementation has type %T", registeredImplementation)
	}
	wantErr := errors.New("DB provider unavailable")
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, wantErr
	})
	if err := handler(ctx, "email-id"); !errors.Is(err, wantErr) {
		t.Fatalf("handler error = %v, want %v", err, wantErr)
	}
}

func TestDelaySendEmail_UnregisteredSchedulerReturnsError(t *testing.T) {
	previous := delayEmail
	delayEmail = nil
	t.Cleanup(func() { delayEmail = previous })

	err := DelaySendEmail(context.Background(), "email-id")
	if !errors.Is(err, ErrDelaySendEmailNotInitialized) {
		t.Fatalf("DelaySendEmail error = %v, want %v", err, ErrDelaySendEmailNotInitialized)
	}
}
