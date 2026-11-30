package facade4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
)

// savePreferencesFunc is a seam over the prefs store write (like
// getPreferencesFunc, the latter declared in send_user_notifications.go) so the
// facade's authZ + validation wiring is unit-testable without a DB round-trip.
var savePreferencesFunc = prefs4notificator.SavePreferences

// GetNotificationPreferences returns the AUTHENTICATED caller's NotificationPreferences.
// A missing document is NOT an error — it yields the zero value (all channels
// allowed, nothing muted, no quiet hours), matching prefs4notificator.GetPreferences.
//
// AuthZ: preferences are always the caller's own — there is deliberately no userID
// parameter on the request, so a caller can never read another user's preferences.
// An empty userID is rejected with facade.ErrUnauthorized.
func GetNotificationPreferences(ctx context.Context, userID string) (prefs4notificator.NotificationPreferences, error) {
	if userID == "" {
		return prefs4notificator.NotificationPreferences{}, fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return prefs4notificator.NotificationPreferences{}, err
	}
	return service.GetNotificationPreferences(ctx, userID)
}

// GetNotificationPreferences returns a user's preferences using the service DB.
func (s *Service) GetNotificationPreferences(ctx context.Context, userID string) (prefs4notificator.NotificationPreferences, error) {
	if userID == "" {
		return prefs4notificator.NotificationPreferences{}, fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	return getPreferencesFunc(ctx, s.db, userID)
}

// SaveNotificationPreferences validates and persists the AUTHENTICATED caller's
// NotificationPreferences (overwriting any existing doc). It calls prefs.Validate()
// before touching the DB and rejects an empty userID with facade.ErrUnauthorized.
//
// AuthZ: the write target is always the caller's own preferences doc (no userID on
// the request), so a caller can never overwrite another user's preferences.
func SaveNotificationPreferences(ctx context.Context, userID string, prefs prefs4notificator.NotificationPreferences) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	if err := prefs.Validate(); err != nil {
		return err
	}
	service, err := serviceFromContext(ctx)
	if err != nil {
		return err
	}
	return service.SaveNotificationPreferences(ctx, userID, prefs)
}

// SaveNotificationPreferences validates and saves preferences using the service DB.
func (s *Service) SaveNotificationPreferences(ctx context.Context, userID string, prefs prefs4notificator.NotificationPreferences) error {
	if userID == "" {
		return fmt.Errorf("%w: no authenticated user", facade.ErrUnauthorized)
	}
	if err := prefs.Validate(); err != nil {
		return err
	}
	return savePreferencesFunc(ctx, s.db, userID, prefs)
}
