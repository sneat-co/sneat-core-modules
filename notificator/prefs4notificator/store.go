package prefs4notificator

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/strongo/validation"
)

// PreferencesCollection is the sub-collection holding one preferences document per
// user, stored at ext/notificator/preferences/{userID} — mirroring the existing
// ext/notificator/users/{userID} placement (entries4notificator), so prefs live in
// a notificator-owned subtree and no change to the userus user doc is needed.
const PreferencesCollection = "preferences"

// PreferencesDbo is the persisted form of NotificationPreferences. It is a thin
// wrapper so the model itself stays storage-agnostic.
type PreferencesDbo struct {
	NotificationPreferences
}

// Validate satisfies the dalgo record data contract.
func (v *PreferencesDbo) Validate() error {
	return v.NotificationPreferences.Validate()
}

// newPreferencesKey builds the ext/notificator/preferences/{userID} key.
func newPreferencesKey(userID string) *record.Key {
	extKey := record.NewKeyWithID("ext", const4notificator.ExtensionID)
	return record.NewKeyWithParentAndID(extKey, PreferencesCollection, userID)
}

// GetPreferences loads a user's preferences. A missing document is NOT an error:
// it returns the zero value (all channels allowed, nothing muted, no quiet hours),
// which is the whole point — absence must be safe and behavior-identical to today.
func GetPreferences(ctx context.Context, db dal.DB, userID string) (NotificationPreferences, error) {
	if userID == "" {
		return NotificationPreferences{}, validation.NewErrRequestIsMissingRequiredField("userID")
	}
	dbo := new(PreferencesDbo)
	rec := record.NewRecordWithData(newPreferencesKey(userID), dbo)
	if err := db.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return NotificationPreferences{}, nil // zero value = all allowed
		}
		return NotificationPreferences{}, err
	}
	return dbo.NotificationPreferences, nil
}

// SavePreferences persists a user's preferences (overwriting any existing doc).
func SavePreferences(ctx context.Context, db dal.DB, userID string, prefs NotificationPreferences) error {
	if userID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID")
	}
	if err := prefs.Validate(); err != nil {
		return err
	}
	dbo := &PreferencesDbo{NotificationPreferences: prefs}
	rec := record.NewRecordWithData(newPreferencesKey(userID), dbo)
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, rec)
	})
}
