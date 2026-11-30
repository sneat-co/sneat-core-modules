package delayers4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/models4notificator"
	"github.com/strongo/delaying"
)

func newFakeDelayer(err error) delaying.Delayer {
	return delaying.NewDelayer(
		"fake",
		struct{}{}, // non-nil implementation
		func(c context.Context, params delaying.Params, args ...any) error { return err },
		func(c context.Context, params delaying.Params, args ...[]any) error { return err },
	)
}

func TestDelaySendUserNotifications(t *testing.T) {
	orig := SendUserNotificationsDelayer
	defer func() { SendUserNotificationsDelayer = orig }()

	t.Run("nil_delayer_panics", func(t *testing.T) {
		SendUserNotificationsDelayer = nil
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic for nil delayer")
			}
		}()
		_ = DelaySendUserNotifications(context.Background(), "u1", 0)
	})

	t.Run("success", func(t *testing.T) {
		SendUserNotificationsDelayer = newFakeDelayer(nil)
		if err := DelaySendUserNotifications(context.Background(), "u1", 0); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("enqueue_error", func(t *testing.T) {
		SendUserNotificationsDelayer = newFakeDelayer(errors.New("enqueue failed"))
		err := DelaySendUserNotifications(context.Background(), "u1", 0)
		if err == nil {
			t.Fatal("expected error")
			return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
		}
	})
}

func TestDelaySendUserNotification_nilDelayerPanics(t *testing.T) {
	orig := SendUserNotificationDelayer
	SendUserNotificationDelayer = nil
	defer func() {
		SendUserNotificationDelayer = orig
		if r := recover(); r == nil {
			t.Fatal("expected panic for nil delayer")
		}
	}()
	_ = DelaySendUserNotification(context.Background(), 0, "u1", "ext", "type", "subj", "ev")
}

func TestDelaySendUserNotification(t *testing.T) {
	orig := SendUserNotificationDelayer
	defer func() { SendUserNotificationDelayer = orig }()

	tests := []struct {
		name     string
		userID   string
		extID    string
		subjType string
		subjID   string
		eventID  string
		delayErr error
		wantErr  bool
	}{
		{"missing userID", "", "ext", "type", "subj", "ev", nil, true},
		{"missing extID", "u1", "", "type", "subj", "ev", nil, true},
		{"missing subjType", "u1", "ext", "", "subj", "ev", nil, true},
		{"missing subjID", "u1", "ext", "type", "", "ev", nil, true},
		{"missing eventID", "u1", "ext", "type", "subj", "", nil, true},
		{"enqueue error", "u1", "ext", "type", "subj", "ev", errors.New("fail"), true},
		{"success", "u1", "ext", "type", "subj", "ev", nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.userID != "" { // only set delayer when we'll reach it
				SendUserNotificationDelayer = newFakeDelayer(tt.delayErr)
			}
			err := DelaySendUserNotification(context.Background(), 0, tt.userID, tt.extID, tt.subjType, tt.subjID, tt.eventID)
			if (err != nil) != tt.wantErr {
				t.Fatalf("wantErr=%v got %v", tt.wantErr, err)
			}
		})
	}
}

func TestDelaySetUserNotificationEventStatus_nilDelayerPanics(t *testing.T) {
	orig := SetNotificationEventStatusDelayer
	SetNotificationEventStatusDelayer = nil
	defer func() {
		SetNotificationEventStatusDelayer = orig
		if r := recover(); r == nil {
			t.Fatal("expected panic for nil delayer")
		}
	}()
	validArgs := extensions4notificator.UserNotificationArgs{
		ExtID: "ext", SubjType: "type", SubjID: "subj", EventID: "ev",
	}
	_ = DelaySetUserNotificationEventStatus(context.Background(), 0, "u1", validArgs, "sent", "queued", nil)
}

func TestDelaySetUserNotificationEventStatus(t *testing.T) {
	orig := SetNotificationEventStatusDelayer
	defer func() { SetNotificationEventStatusDelayer = orig }()

	validArgs := extensions4notificator.UserNotificationArgs{
		ExtID: "ext", SubjType: "type", SubjID: "subj", EventID: "ev",
	}
	invalidArgs := extensions4notificator.UserNotificationArgs{} // fails Validate

	tests := []struct {
		name           string
		userID         string
		args           extensions4notificator.UserNotificationArgs
		status         const4notificator.NotificationStatus
		expectedStatus const4notificator.NotificationStatus
		notifErr       *models4notificator.NotificationError
		delayErr       error
		wantErr        bool
	}{
		{"missing userID", "", validArgs, "sent", "queued", nil, nil, true},
		{"invalid args", "u1", invalidArgs, "sent", "queued", nil, nil, true},
		{"missing status", "u1", validArgs, "", "queued", nil, nil, true},
		{"missing expectedStatus", "u1", validArgs, "sent", "", nil, nil, true},
		{"invalid notifErr", "u1", validArgs, "sent", "queued",
			&models4notificator.NotificationError{}, // empty type+message → invalid
			nil, true},
		{"enqueue error", "u1", validArgs, "sent", "queued", nil, errors.New("fail"), true},
		{"success", "u1", validArgs, "sent", "queued", nil, nil, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set delayer for cases that reach it
			if tt.userID != "" && tt.args.ExtID != "" && tt.status != "" && tt.expectedStatus != "" && tt.notifErr == nil {
				SetNotificationEventStatusDelayer = newFakeDelayer(tt.delayErr)
			}
			err := DelaySetUserNotificationEventStatus(
				context.Background(), 0,
				tt.userID, tt.args,
				tt.status, tt.expectedStatus,
				tt.notifErr,
			)
			if (err != nil) != tt.wantErr {
				t.Fatalf("wantErr=%v got %v", tt.wantErr, err)
			}
		})
	}
}
