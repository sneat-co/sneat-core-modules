package facade4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// stubSavePreferences overrides the save seam so the test asserts the wiring (userID +
// prefs pass-through) without a DB round-trip.
func stubSavePreferences(t *testing.T, capUserID *string, capPrefs *prefs4notificator.NotificationPreferences, retErr error) {
	t.Helper()
	orig := savePreferencesFunc
	savePreferencesFunc = func(_ context.Context, _ dal.DB, userID string, prefs prefs4notificator.NotificationPreferences) error {
		if capUserID != nil {
			*capUserID = userID
		}
		if capPrefs != nil {
			*capPrefs = prefs
		}
		return retErr
	}
	t.Cleanup(func() { savePreferencesFunc = orig })
}

// GetNotificationPreferences returns the caller's saved preferences.
func TestGetNotificationPreferences_ReturnsSaved(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := contextWithDB(t, db)

	want := prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelEmail},
		MutedTypes:       []string{"eventius/happening"},
	}
	if err := SaveNotificationPreferences(ctx, "u1", want); err != nil {
		t.Fatalf("SaveNotificationPreferences: %v", err)
	}

	got, err := GetNotificationPreferences(ctx, "u1")
	if err != nil {
		t.Fatalf("GetNotificationPreferences: %v", err)
	}
	if len(got.DisabledChannels) != 1 || got.DisabledChannels[0] != const4notificator.ChannelEmail {
		t.Fatalf("DisabledChannels mismatch: %+v", got)
	}
	if len(got.MutedTypes) != 1 || got.MutedTypes[0] != "eventius/happening" {
		t.Fatalf("MutedTypes mismatch: %+v", got)
	}
}

// A caller with no saved preferences gets the zero value (all allowed), not an error.
func TestGetNotificationPreferences_MissingIsZeroValue(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	got, err := GetNotificationPreferences(ctx, "newbie")
	if err != nil {
		t.Fatalf("GetNotificationPreferences: %v", err)
	}
	if len(got.DisabledChannels) != 0 || len(got.MutedTypes) != 0 || got.QuietHours != nil {
		t.Fatalf("missing prefs must be the zero value, got %+v", got)
	}
}

// AuthZ: an empty userID is rejected with ErrUnauthorized on both read and write —
// preferences are always the caller's own, never addressable by userID.
func TestNotificationPreferences_EmptyUserIDUnauthorized(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	if _, err := GetNotificationPreferences(ctx, ""); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("GET empty userID: expected ErrUnauthorized, got %v", err)
	}
	if err := SaveNotificationPreferences(ctx, "", prefs4notificator.NotificationPreferences{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("SAVE empty userID: expected ErrUnauthorized, got %v", err)
	}
}

// Save scopes strictly to the passed (authenticated) userID — never another user.
func TestSaveNotificationPreferences_ScopesToCaller(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	var gotUserID string
	var gotPrefs prefs4notificator.NotificationPreferences
	stubSavePreferences(t, &gotUserID, &gotPrefs, nil)

	prefs := prefs4notificator.NotificationPreferences{MutedTypes: []string{"debtus"}}
	if err := SaveNotificationPreferences(ctx, "caller1", prefs); err != nil {
		t.Fatalf("SaveNotificationPreferences: %v", err)
	}
	if gotUserID != "caller1" {
		t.Fatalf("save must scope to caller1, got %q", gotUserID)
	}
	if len(gotPrefs.MutedTypes) != 1 || gotPrefs.MutedTypes[0] != "debtus" {
		t.Fatalf("prefs pass-through mismatch: %+v", gotPrefs)
	}
}

// Save rejects invalid preferences (calls Validate before the store) — and the store
// seam is never reached.
func TestSaveNotificationPreferences_ValidatesBeforeSaving(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	called := false
	orig := savePreferencesFunc
	savePreferencesFunc = func(context.Context, dal.DB, string, prefs4notificator.NotificationPreferences) error {
		called = true
		return nil
	}
	t.Cleanup(func() { savePreferencesFunc = orig })

	// An empty channel id is invalid (NotificationPreferences.Validate).
	bad := prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{""},
	}
	if err := SaveNotificationPreferences(ctx, "u1", bad); err == nil {
		t.Fatal("expected validation error for empty channel id")
	}
	if called {
		t.Fatal("store must not be called when validation fails")
	}
}
