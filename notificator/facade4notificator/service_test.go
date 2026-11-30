// Copyright 2026 Sneat.app

package facade4notificator

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestNewService_NilDBPanics(t *testing.T) {
	t.Parallel()

	defer func() {
		if recover() == nil {
			t.Fatal("NewService(nil) did not panic")
		}
	}()
	NewService(nil)
}

func TestService_ExplicitDBsAreIsolated(t *testing.T) {
	for _, userID := range []string{"parallel-user-1", "parallel-user-2"} {
		userID := userID
		t.Run(userID, func(t *testing.T) {
			t.Parallel()

			service := NewService(sneatcoretesting.NewMemoryDB())
			ctx := context.Background()
			want := prefs4notificator.NotificationPreferences{MutedTypes: []string{userID}}
			if err := service.SaveNotificationPreferences(ctx, userID, want); err != nil {
				t.Fatalf("SaveNotificationPreferences: %v", err)
			}

			got, err := service.GetNotificationPreferences(ctx, userID)
			if err != nil {
				t.Fatalf("GetNotificationPreferences: %v", err)
			}
			if len(got.MutedTypes) != 1 || got.MutedTypes[0] != userID {
				t.Fatalf("preferences = %+v, want MutedTypes [%s]", got, userID)
			}
		})
	}
}

func TestCompatibilityWrappers_ContextDBsAreIsolated(t *testing.T) {
	for _, userID := range []string{"context-user-1", "context-user-2"} {
		userID := userID
		t.Run(userID, func(t *testing.T) {
			t.Parallel()

			ctx, _ := sneatcoretesting.SetupMemoryDB(t)
			want := prefs4notificator.NotificationPreferences{MutedTypes: []string{userID}}
			if err := SaveNotificationPreferences(ctx, userID, want); err != nil {
				t.Fatalf("SaveNotificationPreferences: %v", err)
			}

			got, err := GetNotificationPreferences(ctx, userID)
			if err != nil {
				t.Fatalf("GetNotificationPreferences: %v", err)
			}
			if len(got.MutedTypes) != 1 || got.MutedTypes[0] != userID {
				t.Fatalf("preferences = %+v, want MutedTypes [%s]", got, userID)
			}
		})
	}
}

func TestSaveNotificationPreferences_WrapperResolvesDBOnce(t *testing.T) {
	t.Parallel()

	db := sneatcoretesting.NewMemoryDB()
	var calls atomic.Int32
	ctx := facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		if call := calls.Add(1); call > 1 {
			return nil, fmt.Errorf("DB provider called %d times", call)
		}
		return db, nil
	})

	if err := SaveNotificationPreferences(ctx, "provider-once", prefs4notificator.NotificationPreferences{}); err != nil {
		t.Fatalf("SaveNotificationPreferences: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("DB provider calls = %d, want 1", got)
	}
}
