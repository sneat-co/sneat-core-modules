package facade4auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/const4userus"
)

// Collection IDs below are children of ext/auth, never root collections.
const (
	RegistrationMarkerCollection = "user_app_registration_markers"
	RegistrationOutboxCollection = "user_app_registration_outbox"
)

// RegistrationMarkerKey owns global auth coordination, rather than tenant data.
// Both registration records share ext/auth and the existing opaque event ID.
func RegistrationMarkerKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), RegistrationMarkerCollection, id)
}

// RegistrationOutboxKey is the durable server-only registration event key.
func RegistrationOutboxKey(id string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), RegistrationOutboxCollection, id)
}

var ErrUnknownRegistrationApp = errors.New("unknown registration app")

// RegistrationApp describes a stable, server-known app identity. The label is
// safe for private operator notifications and is not an authorization grant.
type RegistrationApp = const4userus.RegistrationApp

// LookupRegistrationApp returns an app from the closed server catalog.
func LookupRegistrationApp(id string) (RegistrationApp, bool) {
	return const4userus.LookupRegistrationApp(id)
}

// RegistrationApps returns a copy of the currently supported closed catalog.
func RegistrationApps() []RegistrationApp {
	return const4userus.RegistrationApps()
}

// UserAppRegistration is a minimal durable registration event. It deliberately
// contains no email, display name, authentication data, or request metadata.
type UserAppRegistration struct {
	EventID   string    `json:"eventId"`
	UserID    string    `json:"userId"`
	AppID     string    `json:"appId"`
	CreatedAt time.Time `json:"createdAt"`
}

type userAppRegistrationMarker struct {
	EventID string `json:"eventId"`
}

// RecordUserAppRegistrationTx adds the once-per-user/app marker and minimal
// outbox event in the caller's transaction. userID must come from the verified
// Firebase context; appID must come from a closed catalog selection or trusted
// host composition, never Origin/Host/request labels.
func RecordUserAppRegistrationTx(ctx context.Context, tx dal.ReadwriteTransaction, userID, appID string, now time.Time) (created bool, event UserAppRegistration, err error) {
	if tx == nil || strings.TrimSpace(userID) == "" {
		return false, UserAppRegistration{}, fmt.Errorf("registration event requires a transaction and verified user")
	}
	app, ok := LookupRegistrationApp(appID)
	if !ok {
		return false, UserAppRegistration{}, fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	id := registrationEventID(userID, app.ID)
	marker := record.NewRecordWithData(RegistrationMarkerKey(id), &userAppRegistrationMarker{EventID: id})
	if err = tx.Get(ctx, marker); err == nil {
		return false, UserAppRegistration{}, nil
	} else if !record.IsNotFound(err) {
		return false, UserAppRegistration{}, fmt.Errorf("failed to read registration marker: %w", err)
	}
	event = UserAppRegistration{EventID: id, UserID: userID, AppID: app.ID, CreatedAt: now}
	outbox := record.NewRecordWithData(RegistrationOutboxKey(id), &event)
	if err = tx.Insert(ctx, marker); err != nil {
		return false, UserAppRegistration{}, fmt.Errorf("failed to insert registration marker: %w", err)
	}
	if err = tx.Insert(ctx, outbox); err != nil {
		return false, UserAppRegistration{}, fmt.Errorf("failed to insert registration outbox event: %w", err)
	}
	return true, event, nil
}

func registrationEventID(userID, appID string) string {
	sum := sha256.Sum256([]byte(userID + "\x00" + appID))
	return hex.EncodeToString(sum[:])
}

// RegistrationMarkerID returns the opaque server-side marker key for a known
// user/app pair. It does not expose the user ID in the document key.
func RegistrationMarkerID(userID, appID string) (string, error) {
	if strings.TrimSpace(userID) == "" {
		return "", fmt.Errorf("registration marker requires a user ID")
	}
	if _, ok := LookupRegistrationApp(appID); !ok {
		return "", fmt.Errorf("%w: %q", ErrUnknownRegistrationApp, appID)
	}
	return registrationEventID(userID, appID), nil
}
