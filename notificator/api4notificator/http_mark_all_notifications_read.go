package api4notificator

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
)

// markAllNotificationsRead is a seam over the facade so the handler can be unit-tested
// without a DB.
var markAllNotificationsRead = facade4notificator.MarkAllNotificationsRead

// httpPostMarkAllNotificationsRead marks EVERY unread in-app inbox notification read
// for the authenticated caller (the bulk counterpart of mark_notification_read).
//
// Request:  POST /v0/notificator/mark_all_notifications_read
//
//	Authorization: Bearer <firebase-id-token>   (auth REQUIRED)
//	Content-Type: application/json
//	Body: {"spaceID":"<spaceID>"}   // spaceID optional; {} = caller's own user-level inbox
//
// When spaceID is set the target is that space's inbox and the caller must be a member
// of the space; when omitted the target is the caller's own user-level inbox. Returns
// 200 {"ok":true} (idempotent — an empty/missing inbox is still a success). AuthZ
// failures return the standard forbidden/unauthorized error envelope.
func httpPostMarkAllNotificationsRead(w http.ResponseWriter, r *http.Request) {
	var request facade4notificator.MarkAllNotificationsReadRequest
	ctx, err := verifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}
	if err = markAllNotificationsRead(ctx, ctx.User().GetUserID(), request); err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, nil, markNotificationReadResponse{OK: true})
}
