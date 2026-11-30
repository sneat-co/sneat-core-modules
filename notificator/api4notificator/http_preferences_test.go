package api4notificator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// stubAuthNoBody swaps the body-less auth seam to inject an authenticated caller for
// GET handlers (no body to decode).
func stubAuthNoBody(t *testing.T, userID string) {
	t.Helper()
	orig := verifyAuthenticatedRequest
	verifyAuthenticatedRequest = func(_ http.ResponseWriter, r *http.Request, _ verify.RequestOptions) (facade.ContextWithUser, error) {
		return facade.NewContextWithUserID(r.Context(), userID), nil
	}
	t.Cleanup(func() { verifyAuthenticatedRequest = orig })
}

func stubGetPreferences(t *testing.T, capUserID *string, ret prefs4notificator.NotificationPreferences, retErr error) {
	t.Helper()
	orig := getNotificationPreferences
	getNotificationPreferences = func(_ context.Context, userID string) (prefs4notificator.NotificationPreferences, error) {
		if capUserID != nil {
			*capUserID = userID
		}
		return ret, retErr
	}
	t.Cleanup(func() { getNotificationPreferences = orig })
}

func stubSavePreferences(t *testing.T, capUserID *string, capPrefs *prefs4notificator.NotificationPreferences, retErr error) {
	t.Helper()
	orig := saveNotificationPreferences
	saveNotificationPreferences = func(_ context.Context, userID string, prefs prefs4notificator.NotificationPreferences) error {
		if capUserID != nil {
			*capUserID = userID
		}
		if capPrefs != nil {
			*capPrefs = prefs
		}
		return retErr
	}
	t.Cleanup(func() { saveNotificationPreferences = orig })
}

func TestHttpGetNotificationPreferences_OK(t *testing.T) {
	stubAuthNoBody(t, "u1")
	var gotUserID string
	stubGetPreferences(t, &gotUserID, prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelEmail},
	}, nil)

	req := httptest.NewRequest(http.MethodGet, "/v0/notificator/preferences", nil)
	w := httptest.NewRecorder()

	httpGetNotificationPreferences(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "u1" {
		t.Fatalf("facade called with userID=%q, want u1", gotUserID)
	}
	var resp notificationPreferencesBody
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.Preferences.DisabledChannels) != 1 || resp.Preferences.DisabledChannels[0] != const4notificator.ChannelEmail {
		t.Fatalf("response prefs mismatch: %+v", resp.Preferences)
	}
}

func TestHttpGetNotificationPreferences_ErrorPropagates(t *testing.T) {
	stubAuthNoBody(t, "u1")
	stubGetPreferences(t, nil, prefs4notificator.NotificationPreferences{}, errors.New("boom"))

	req := httptest.NewRequest(http.MethodGet, "/v0/notificator/preferences", nil)
	w := httptest.NewRecorder()

	httpGetNotificationPreferences(w, req)

	if w.Code == http.StatusOK {
		t.Fatalf("facade error must not return 200; body=%s", w.Body.String())
	}
}

func TestHttpPostNotificationPreferences_OK(t *testing.T) {
	stubAuth(t, "u1")
	var gotUserID string
	var gotPrefs prefs4notificator.NotificationPreferences
	stubSavePreferences(t, &gotUserID, &gotPrefs, nil)

	body, _ := json.Marshal(notificationPreferencesBody{
		Preferences: prefs4notificator.NotificationPreferences{
			MutedTypes: []string{"eventius/happening"},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/preferences", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostNotificationPreferences(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if gotUserID != "u1" {
		t.Fatalf("facade called with userID=%q, want u1", gotUserID)
	}
	if len(gotPrefs.MutedTypes) != 1 || gotPrefs.MutedTypes[0] != "eventius/happening" {
		t.Fatalf("facade called with prefs=%+v", gotPrefs)
	}
}

func TestHttpPostNotificationPreferences_ErrorPropagates(t *testing.T) {
	stubAuth(t, "u1")
	stubSavePreferences(t, nil, nil, facade.ErrUnauthorized)

	body, _ := json.Marshal(notificationPreferencesBody{})
	req := httptest.NewRequest(http.MethodPost, "/v0/notificator/preferences", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	httpPostNotificationPreferences(w, req)

	if w.Code == http.StatusOK {
		t.Fatalf("facade error must not return 200; body=%s", w.Body.String())
	}
}
