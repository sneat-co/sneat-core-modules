package api4notificator

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
)

// getNotificationPreferences / saveNotificationPreferences are seams over the facade
// so the handlers can be unit-tested without a DB.
var getNotificationPreferences = facade4notificator.GetNotificationPreferences
var saveNotificationPreferences = facade4notificator.SaveNotificationPreferences

// notificationPreferencesBody is the shared request/response envelope so the GET
// response and the POST request use an identical shape ({"preferences": {...}}).
type notificationPreferencesBody struct {
	Preferences prefs4notificator.NotificationPreferences `json:"preferences"`
}

// Validate satisfies facade.Request for the POST decode path. The preferences model
// validates itself (channel ids, muted entries, quiet-hours window).
func (b notificationPreferencesBody) Validate() error {
	return b.Preferences.Validate()
}

// httpGetNotificationPreferences returns the authenticated caller's
// NotificationPreferences (design §2.3). A caller with no saved preferences gets the
// zero value ({} — all channels allowed, nothing muted, no quiet hours).
//
// Request:  GET /v0/notificator/preferences
//
//	Authorization: Bearer <firebase-id-token>   (auth REQUIRED, no body)
//
// Response: 200 {"preferences":{...}}
func httpGetNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	ctx, err := verifyAuthenticatedRequest(w, r, verify.NoContentAuthRequired)
	if err != nil {
		return
	}
	prefs, err := getNotificationPreferences(ctx, ctx.User().GetUserID())
	if err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, nil, notificationPreferencesBody{Preferences: prefs})
}

// httpPostNotificationPreferences validates and saves the authenticated caller's
// NotificationPreferences (design §2.3), overwriting any existing doc.
//
// Request:  POST /v0/notificator/preferences
//
//	Authorization: Bearer <firebase-id-token>   (auth REQUIRED)
//	Content-Type: application/json
//	Body: {"preferences":{"disabledChannels":[...],"mutedTypes":[...],"quietHours":{...}}}
//
// Response: 200 {"ok":true}. AuthZ/validation failures return the standard error envelope.
func httpPostNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	var request notificationPreferencesBody
	ctx, err := verifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}
	if err = saveNotificationPreferences(ctx, ctx.User().GetUserID(), request.Preferences); err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, nil, markNotificationReadResponse{OK: true})
}
