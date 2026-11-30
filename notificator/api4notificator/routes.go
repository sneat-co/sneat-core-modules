// Package api4notificator exposes the notificator module's authenticated HTTP API.
// Today that is the in-app inbox mark-read endpoint (design §5 item 8); the read
// (bell + list) path is served by the frontend reading Firestore directly.
package api4notificator

import (
	"net/http"

	"github.com/sneat-co/sneat-go-core/extension"
)

// RegisterHttpRoutes registers the notificator HTTP routes. Wired into the
// notificator extension via extension.RegisterRoutes (see pkg/notificator/module.go).
func RegisterHttpRoutes(handle extension.HTTPHandleFunc) {
	handle(http.MethodPost, "/v0/notificator/mark_notification_read", httpPostMarkNotificationRead)
	handle(http.MethodPost, "/v0/notificator/mark_all_notifications_read", httpPostMarkAllNotificationsRead)
	handle(http.MethodGet, "/v0/notificator/preferences", httpGetNotificationPreferences)
	handle(http.MethodPost, "/v0/notificator/preferences", httpPostNotificationPreferences)
}
