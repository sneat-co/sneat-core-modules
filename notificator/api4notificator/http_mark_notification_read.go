package api4notificator

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/notificator/facade4notificator"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
)

// markNotificationRead is a seam over the facade so the handler can be unit-tested
// without a DB.
var markNotificationRead = facade4notificator.MarkNotificationRead

// httpPostMarkNotificationRead marks one in-app inbox notification read for the
// authenticated caller (design §5 item 8).
//
// Request:  POST /v0/notificator/mark_notification_read
//
//	Authorization: Bearer <firebase-id-token>   (auth REQUIRED)
//	Content-Type: application/json
//	Body: {"id":"<inbox-doc-id>","spaceID":"<spaceID>"}  // spaceID optional
//
// When spaceID is set the target is the space-scoped doc and the caller must be a
// member of that space; when spaceID is omitted the target is the caller's own
// user-level doc. Returns 200 with {"ok":true} on success (idempotent — a missing
// doc is still a success). AuthZ failures return the standard forbidden/unauthorized
// error envelope.
func httpPostMarkNotificationRead(w http.ResponseWriter, r *http.Request) {
	var request facade4notificator.MarkNotificationReadRequest
	ctx, err := verifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
	if err != nil {
		return
	}
	if err = markNotificationRead(ctx, ctx.User().GetUserID(), request); err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, nil, markNotificationReadResponse{OK: true})
}

// markNotificationReadResponse is the success body.
type markNotificationReadResponse struct {
	OK bool `json:"ok"`
}
