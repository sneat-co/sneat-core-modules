package models4notificator

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/strongo/strongoapp/with"
)

func createdAt(t time.Time) with.CreatedAtField {
	return with.CreatedAtField{CreatedAt: t}
}

func TestNotificationError_Validate(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		err     NotificationError
		wantErr bool
	}{
		{name: "empty type", err: NotificationError{Message: "m", CreatedAtField: createdAt(now)}, wantErr: true},
		{name: "empty message", err: NotificationError{Type: "t", CreatedAtField: createdAt(now)}, wantErr: true},
		{name: "lastAt before createdAt", err: NotificationError{Type: "t", Message: "m", LastAt: now.Add(-time.Hour), CreatedAtField: createdAt(now)}, wantErr: true},
		{name: "zero createdAt", err: NotificationError{Type: "t", Message: "m"}, wantErr: true},
		{name: "valid no lastAt", err: NotificationError{Type: "t", Message: "m", CreatedAtField: createdAt(now)}, wantErr: false},
		{name: "valid lastAt after createdAt", err: NotificationError{Type: "t", Message: "m", LastAt: now.Add(time.Hour), CreatedAtField: createdAt(now)}, wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if gotErr := tt.err.Validate() != nil; gotErr != tt.wantErr {
				t.Errorf("Validate() error presence = %v, want %v", gotErr, tt.wantErr)
			}
		})
	}
}

func TestNotificationEvent_Validate(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		event   NotificationEvent
		wantErr bool
	}{
		{name: "empty status", event: NotificationEvent{CreatedOn: "bot@telegram", CreatedAtField: createdAt(now)}, wantErr: true},
		{name: "empty createdOn", event: NotificationEvent{Status: const4notificator.NotificationStatusQueued, CreatedAtField: createdAt(now)}, wantErr: true},
		{name: "invalid error", event: NotificationEvent{Status: const4notificator.NotificationStatusQueued, CreatedOn: "bot@telegram", CreatedAtField: createdAt(now), Error: &NotificationError{}}, wantErr: true},
		{name: "zero createdAt", event: NotificationEvent{Status: const4notificator.NotificationStatusQueued, CreatedOn: "bot@telegram"}, wantErr: true},
		{name: "valid no error", event: NotificationEvent{Status: const4notificator.NotificationStatusQueued, CreatedOn: "bot@telegram", CreatedAtField: createdAt(now)}, wantErr: false},
		{name: "valid with error", event: NotificationEvent{Status: const4notificator.NotificationStatusQueued, CreatedOn: "bot@telegram", CreatedAtField: createdAt(now), Error: &NotificationError{Type: "t", Message: "m", CreatedAtField: createdAt(now)}}, wantErr: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if gotErr := tt.event.Validate() != nil; gotErr != tt.wantErr {
				t.Errorf("Validate() error presence = %v, want %v", gotErr, tt.wantErr)
			}
		})
	}
}

func validEvent(now time.Time, notBefore time.Time) *NotificationEvent {
	return &NotificationEvent{
		Status:         const4notificator.NotificationStatusQueued,
		CreatedOn:      "bot@telegram",
		CreatedAtField: createdAt(now),
		NotBefore:      notBefore,
	}
}

func TestNotificatorUserDbo_UpdateEarliestSendAt(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	notBefore := time.Date(2024, 2, 2, 8, 0, 0, 0, time.UTC)

	t.Run("no extensions zero earliest sets now", func(t *testing.T) {
		v := &NotificatorUserDbo{}
		updates := v.UpdateEarliestSendAt()
		if len(updates) != 1 {
			t.Fatalf("expected 1 update, got %d", len(updates))
		}
		if v.EarliestSendAt.IsZero() {
			t.Error("EarliestSendAt should be set")
		}
	})

	t.Run("no extensions non-zero earliest returns empty", func(t *testing.T) {
		v := &NotificatorUserDbo{EarliestSendAt: now}
		updates := v.UpdateEarliestSendAt()
		if len(updates) != 0 {
			t.Fatalf("expected 0 updates, got %d", len(updates))
		}
	})

	t.Run("extensions with queued NotBefore event", func(t *testing.T) {
		v := &NotificatorUserDbo{
			Extensions: map[string]SubjectsByType{
				"ext1": {"typeA": {"subj1": {"ev1": validEvent(now, notBefore)}}},
			},
		}
		v.UpdateEarliestSendAt()
		if !v.EarliestSendAt.Equal(notBefore) {
			t.Errorf("EarliestSendAt = %v, want %v", v.EarliestSendAt, notBefore)
		}
	})

	t.Run("extensions with event without NotBefore", func(t *testing.T) {
		v := &NotificatorUserDbo{
			Extensions: map[string]SubjectsByType{
				"ext1": {"typeA": {"subj1": {"ev1": validEvent(now, time.Time{})}}},
			},
		}
		v.UpdateEarliestSendAt()
		if !v.EarliestSendAt.IsZero() {
			t.Errorf("EarliestSendAt = %v, want zero", v.EarliestSendAt)
		}
	})
}

func TestNotificatorUserDbo_Validate(t *testing.T) {
	now := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		dbo     NotificatorUserDbo
		wantErr bool
	}{
		{name: "empty valid", dbo: NotificatorUserDbo{}, wantErr: false},
		{name: "no extensions but earliest set", dbo: NotificatorUserDbo{EarliestSendAt: now}, wantErr: true},
		{
			name:    "empty extension key",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"  ": {"t": {"s": {"e": validEvent(now, now)}}}}},
			wantErr: true,
		},
		{
			name:    "extension with no types",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {}}},
			wantErr: true,
		},
		{
			name:    "empty subjType key",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"  ": {"s": {"e": validEvent(now, now)}}}}},
			wantErr: true,
		},
		{
			name:    "subjType with no subjects",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {}}}},
			wantErr: true,
		},
		{
			name:    "empty subjID key",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {"  ": {"e": validEvent(now, now)}}}}},
			wantErr: true,
		},
		{
			name:    "empty eventID key",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {"s": {"  ": validEvent(now, now)}}}}},
			wantErr: true,
		},
		{
			name:    "invalid event",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {"s": {"e": {}}}}}},
			wantErr: true,
		},
		{
			name:    "valid nested",
			dbo:     NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {"s": {"e": validEvent(now, now)}}}}},
			wantErr: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dbo := tt.dbo
			if gotErr := dbo.Validate() != nil; gotErr != tt.wantErr {
				t.Errorf("Validate() error presence = %v, want %v", gotErr, tt.wantErr)
			}
		})
	}

	t.Run("valid nested sets earliest if zero", func(t *testing.T) {
		dbo := NotificatorUserDbo{Extensions: map[string]SubjectsByType{"ext": {"t": {"s": {"e": validEvent(now, now)}}}}}
		if err := dbo.Validate(); err != nil {
			t.Fatal(err)
		}
		if dbo.EarliestSendAt.IsZero() {
			t.Error("EarliestSendAt should be set after Validate")
		}
	})
}
