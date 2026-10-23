package delays4userus

import (
	"context"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/delaying"
)

func TestDelays(t *testing.T) {
	InitDelays4userus(func(key string, i any) delaying.Delayer {
		return delaying.VoidWithLog(key, i)
	})

	ctx := context.Background()
	if err := DelaySetUserPreferredLocale(ctx, time.Second, "u1", "en"); err != nil {
		t.Fatalf("DelaySetUserPreferredLocale failed: %v", err)
	}

	orig := setUserPreferredLocale
	defer func() { setUserPreferredLocale = orig }()

	called := false
	setUserPreferredLocale = func(ctx facade.ContextWithUser, localeCode5 string) error {
		called = true
		return nil
	}

	if err := delayedSetUserPreferredLocale(ctx, "u1", "en"); err != nil {
		t.Fatalf("delayedSetUserPreferredLocale failed: %v", err)
	}
	if !called {
		t.Fatal("expected setUserPreferredLocale to be called")
	}
}
