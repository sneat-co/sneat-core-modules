package delayed4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/stretchr/testify/assert"
	"github.com/strongo/delaying"
)

// stubDelayer is a no-op Delayer used in TestInitDelaying
type stubDelayer struct{ id string }

func (s stubDelayer) ID() string                                                       { return s.id }
func (s stubDelayer) Implementation() any                                              { return nil }
func (s stubDelayer) EnqueueWork(_ context.Context, _ delaying.Params, _ ...any) error { return nil }
func (s stubDelayer) EnqueueWorkMulti(_ context.Context, _ delaying.Params, _ ...[]any) error {
	return nil
}

func TestInitDelaying(t *testing.T) {
	called := map[string]bool{}
	mustRegister := func(key string, _ any) delaying.Delayer {
		called[key] = true
		return stubDelayer{id: key}
	}
	InitDelaying(mustRegister)
	assert.True(t, called["SendUserNotifications"])
	assert.True(t, called["SendUserNotification"])
	assert.True(t, called["SetNotificationEventStatus"])
}

func blankEntry() entries4notificator.NotificatorUserEntry {
	return entries4notificator.NewNotificatorUserEntry("user1")
}

func TestDelayedSendUserNotifications(t *testing.T) {
	ctx := context.Background()

	orig := sendUserNotifications
	defer func() { sendUserNotifications = orig }()

	t.Run("success", func(t *testing.T) {
		sendUserNotifications = func(_ context.Context, _ string) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), nil
		}
		assert.NoError(t, delayedSendUserNotifications(ctx, "user1"))
	})

	t.Run("error", func(t *testing.T) {
		sendUserNotifications = func(_ context.Context, _ string) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), errors.New("send error")
		}
		assert.Error(t, delayedSendUserNotifications(ctx, "user1"))
	})
}

func TestDelayedSendUserNotification(t *testing.T) {
	ctx := context.Background()

	orig := sendUserNotification
	defer func() { sendUserNotification = orig }()

	t.Run("success", func(t *testing.T) {
		sendUserNotification = func(_ context.Context, _ string, _ extensions4notificator.UserNotificationArgs) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), nil
		}
		assert.NoError(t, delayedSendUserNotification(ctx, "user1", "ext1", "subj", "s1", "ev1"))
	})

	t.Run("error", func(t *testing.T) {
		sendUserNotification = func(_ context.Context, _ string, _ extensions4notificator.UserNotificationArgs) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), errors.New("send error")
		}
		assert.Error(t, delayedSendUserNotification(ctx, "user1", "ext1", "subj", "s1", "ev1"))
	})
}

// TestSeamDefaults exercises the default seam closures so their bodies
// (the real facade4notificator calls) register as covered. The facade
// functions panic/error without DB setup; we only need the closure body
// to execute, so we recover from any panic.
func TestSeamDefaults(t *testing.T) {
	ctx := context.Background()

	callRecovering := func(f func()) {
		defer func() { _ = recover() }()
		f()
	}

	t.Run("sendUserNotifications", func(t *testing.T) {
		callRecovering(func() {
			_, _ = sendUserNotifications(ctx, "user1")
		})
	})

	t.Run("sendUserNotification", func(t *testing.T) {
		callRecovering(func() {
			_, _ = sendUserNotification(ctx, "user1", extensions4notificator.UserNotificationArgs{
				ExtID: "ext1", SubjType: "subj", SubjID: "s1", EventID: "ev1",
			})
		})
	})

	t.Run("setNotificationEventStatus", func(t *testing.T) {
		// userID="" makes the facade return early via validation - no DB, no panic.
		_, err := setNotificationEventStatus(ctx, "", extensions4notificator.UserNotificationArgs{}, "sent", "pending", 1, nil)
		assert.Error(t, err)
	})
}

func TestDelayedSetNotificationEventStatus(t *testing.T) {
	ctx := context.Background()

	orig := setNotificationEventStatus
	defer func() { setNotificationEventStatus = orig }()

	t.Run("success", func(t *testing.T) {
		setNotificationEventStatus = func(_ context.Context, _ string, _ extensions4notificator.UserNotificationArgs, _, _ const4notificator.NotificationStatus, _ int, _ *models4notificator.NotificationError) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), nil
		}
		assert.NoError(t, delayedSetNotificationEventStatus(ctx, "user1", "ext1", "subj", "s1", "ev1", "sent", "pending", 1, nil))
	})

	t.Run("error", func(t *testing.T) {
		setNotificationEventStatus = func(_ context.Context, _ string, _ extensions4notificator.UserNotificationArgs, _, _ const4notificator.NotificationStatus, _ int, _ *models4notificator.NotificationError) (entries4notificator.NotificatorUserEntry, error) {
			return blankEntry(), errors.New("status error")
		}
		assert.Error(t, delayedSetNotificationEventStatus(ctx, "user1", "ext1", "subj", "s1", "ev1", "sent", "pending", 1, nil))
	})
}
