package api4auth

import (
	"net/http"

	"github.com/sneat-co/sneat-core-modules/auth/token4auth"
	"github.com/sneat-co/sneat-core-modules/common4all"
	"github.com/strongo/logus"

	"context"
)

func handleSignedWithFacebook(ctx context.Context, w http.ResponseWriter, r *http.Request, authInfo token4auth.AuthInfo) {
	logus.Debugf(ctx, "api4debtus.handleSignedWithFacebook()")
	fbUserID := r.PostFormValue("fbUserID")
	fbAppID := r.PostFormValue("fbAppID")
	if fbUserID == "" {
		common4all.BadRequestMessage(ctx, w, "fbUserID is missed")
		return
	}
	if fbAppID == "" {
		common4all.BadRequestMessage(ctx, w, "fbAppID is missed")
		return
	}
	// SA4023: signInFbUser is an unfinished stub whose real branches all panic("not imlemented"), so every reachable return currently sets err; keep this check for when it's implemented.
	user, isNewUser, _, _, _, err := signInFbUser(ctx, fbAppID, fbUserID, r, authInfo) //nolint:staticcheck
	if err != nil {                                                                    //nolint:staticcheck
		authWriteResponseForAuthFailed(ctx, w, err)
		return
	}
	authWriteResponseForUser(ctx, w, r, user, "facebook", isNewUser)
}
