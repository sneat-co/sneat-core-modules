package api4invitus

import (
	"net/http"
	"strings"

	"firebase.google.com/go/v4/auth"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/strongo/validation"
)

// MaxReferralProductIDLength bounds my_referral_link's productID.
const MaxReferralProductIDLength = 32

// MintReferralLink returns the caller's referral code for a product
// (referral4invitus.NewMint).
type MintReferralLink = func(ctx facade.ContextWithUser, productID string, remote func() dbmodels.RemoteClientInfo) (code string, err error)

// MyReferralLinkRequest is POST my_referral_link's body.
type MyReferralLinkRequest struct {
	ProductID string `json:"productID"`
}

// Validate checks the product ID's presence and length.
func (v *MyReferralLinkRequest) Validate() error {
	if strings.TrimSpace(v.ProductID) == "" {
		return validation.NewErrRequestIsMissingRequiredField("productID")
	}
	if len(v.ProductID) > MaxReferralProductIDLength {
		return validation.NewErrBadRequestFieldValue("productID", "too long")
	}
	return nil
}

// MyReferralLinkResponse is my_referral_link's answer: the public code the
// app puts in its link as ?ref={code}.
type MyReferralLinkResponse struct {
	Code string `json:"code"`
}

// referralMint, when set, mounts POST /v0/invites/my_referral_link with the
// other invites routes. nil, the default, mounts nothing.
var referralMint MintReferralLink

// SetReferralMint configures the my_referral_link route. A host calls it at
// startup, before routes are registered, only when the referral mechanism is
// on; nil removes the route.
func SetReferralMint(mint MintReferralLink) {
	referralMint = mint
}

// FullReferralSignIn recognizes a personal account from the host-verified Firebase token.
// Guests also have a Firebase UID, so the UID alone does not qualify them.
func FullReferralSignIn(token *sneatauth.Token) bool {
	if token == nil || token.UID == "" {
		return false
	}
	original, ok := token.Original.(*auth.Token)
	if !ok || original == nil || original.UID != token.UID {
		return false
	}
	provider := original.Firebase.SignInProvider
	return strings.TrimSpace(provider) != "" && strings.TrimSpace(provider) == provider && provider != "anonymous"
}

// registerReferralRoute mounts the route when a mint is configured.
func registerReferralRoute(handle func(method, path string, handler http.HandlerFunc)) {
	mint := referralMint
	if mint == nil {
		return
	}
	handle(http.MethodPost, "/v0/invites/my_referral_link", func(w http.ResponseWriter, r *http.Request) {
		var request MyReferralLinkRequest
		ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &request)
		if err != nil {
			return
		}
		token := sneatauth.AuthTokenFromContext(ctx)
		if !FullReferralSignIn(token) || token.UID != ctx.User().GetUserID() {
			apicore.ReturnJSON(ctx, w, r, http.StatusForbidden, facade.ErrForbidden, nil)
			return
		}
		code, err := mint(ctx, request.ProductID, func() dbmodels.RemoteClientInfo { return apicore.GetRemoteClientInfo(r) })
		apicore.ReturnJSON(ctx, w, r, http.StatusOK, err, MyReferralLinkResponse{Code: code})
	})
}
