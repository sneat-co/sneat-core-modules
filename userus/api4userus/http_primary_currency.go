package api4userus

import (
	"net/http"

	"firebase.google.com/go/v4/auth"
	"github.com/sneat-co/sneat-core-modules/userus/dto4userus"
	"github.com/sneat-co/sneat-core-modules/userus/facade4userus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

func httpGetPrimaryCurrency(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, verify.NoContentAuthRequired)
	if err != nil {
		return
	}
	if err = requireNativeCurrencySession(ctx); err != nil {
		apicore.ReturnError(ctx, w, r, err)
		return
	}
	preference, err := facade4userus.GetCurrencyPreference(ctx)
	apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, preference)
}

func httpSetPrimaryCurrency(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var request dto4userus.SetPrimaryCurrencyRequest
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			if err := requireNativeCurrencySession(ctx); err != nil {
				return nil, err
			}
			return nil, facade4userus.SetPrimaryCurrency(ctx, request)
		})
}

func requireNativeCurrencySession(ctx facade.ContextWithUser) error {
	if ctx == nil || ctx.User() == nil {
		return facade.ErrUnauthorized
	}
	token := sneatauth.AuthTokenFromContext(ctx)
	if token == nil || token.UID == "" || token.UID != ctx.User().GetUserID() {
		return facade.ErrUnauthorized
	}
	firebaseToken, ok := token.Original.(*auth.Token)
	if !ok || firebaseToken == nil || firebaseToken.UID != token.UID {
		return facade.ErrForbidden
	}
	if _, delegated := firebaseToken.Claims["auth_grant_id"]; delegated {
		return facade.ErrForbidden
	}
	switch firebaseToken.Firebase.SignInProvider {
	case "", "anonymous", "custom":
		return facade.ErrForbidden
	}
	return nil
}
