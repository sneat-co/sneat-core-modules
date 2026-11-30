// Copyright 2026 Sneat
package prefs4notificator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

func TestQuietHoursDeferral_NonNil(t *testing.T) {
	p := NotificationPreferences{
		QuietHours: &QuietHours{
			StartMinute: 60,
			EndMinute:   120,
			TimeZone:    "UTC",
		},
	}
	now := time.Date(2026, 1, 1, 1, 30, 0, 0, time.UTC)
	deferNow, until := p.QuietHoursDeferral(now)
	if !deferNow || until.IsZero() {
		t.Fatalf("expected deferNow=true, got %v, %v", deferNow, until)
	}
}

func TestPreferencesDbo_Validate(t *testing.T) {
	dbo := &PreferencesDbo{}
	if err := dbo.Validate(); err != nil {
		t.Fatalf("expected valid dbo, got %v", err)
	}

	dboInvalid := &PreferencesDbo{
		NotificationPreferences: NotificationPreferences{
			QuietHours: &QuietHours{StartMinute: 2000},
		},
	}
	if err := dboInvalid.Validate(); err == nil {
		t.Fatal("expected validation error for invalid quiet hours")
	}
}

type fakePrefsDB struct {
	dal.DB
	getErr error
	data   any
}

func (f fakePrefsDB) Get(_ context.Context, record record.Record) error {
	if f.getErr != nil {
		return f.getErr
	}
	if f.data != nil {
		if dbo, ok := record.Data().(*PreferencesDbo); ok {
			*dbo = *(f.data.(*PreferencesDbo))
		}
	}
	return nil
}

func (f fakePrefsDB) RunReadwriteTransaction(ctx context.Context, fn func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return fn(ctx, fakeTx{})
}

type fakeTx struct {
	dal.ReadwriteTransaction
}

func (fakeTx) Set(context.Context, record.Record) error {
	return nil
}

func TestGetPreferences(t *testing.T) {
	ctx := context.Background()

	// Missing userID
	if _, err := GetPreferences(ctx, fakePrefsDB{}, ""); err == nil {
		t.Fatal("expected error on empty userID")
	}

	// Not found -> zero value, nil error
	prefs, err := GetPreferences(ctx, fakePrefsDB{getErr: record.ErrRecordNotFound}, "u1")
	if err != nil {
		t.Fatalf("expected nil error on not found, got %v", err)
	}
	if len(prefs.DisabledChannels) != 0 {
		t.Fatalf("expected empty preferences")
	}

	// Store error
	_, err = GetPreferences(ctx, fakePrefsDB{getErr: errors.New("read error")}, "u1")
	if err == nil {
		t.Fatal("expected error on read error")
	}

	// Success
	expected := NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelEmail},
	}
	prefs, err = GetPreferences(ctx, fakePrefsDB{data: &PreferencesDbo{NotificationPreferences: expected}}, "u1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(prefs.DisabledChannels) != 1 || prefs.DisabledChannels[0] != const4notificator.ChannelEmail {
		t.Fatalf("unexpected preferences: %+v", prefs)
	}
}

func TestSavePreferences(t *testing.T) {
	ctx := context.Background()

	// Empty userID
	if err := SavePreferences(ctx, fakePrefsDB{}, "", NotificationPreferences{}); err == nil {
		t.Fatal("expected error on empty userID")
	}

	// Validation error
	invalid := NotificationPreferences{
		QuietHours: &QuietHours{StartMinute: 3000},
	}
	if err := SavePreferences(ctx, fakePrefsDB{}, "u1", invalid); err == nil {
		t.Fatal("expected error on invalid preferences")
	}

	// Success
	valid := NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelSMS},
	}
	if err := SavePreferences(ctx, fakePrefsDB{}, "u1", valid); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
