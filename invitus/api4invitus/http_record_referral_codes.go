package api4invitus

import (
	"context"
	"net/http"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// RecordReferralCodesRequest carries device observations only. The original
// recording time and user identity come from the server.
type RecordReferralCodesRequest struct {
	ExpectedUserID string                         `json:"expectedUserID"`
	ProductID      string                         `json:"productID"`
	Codes          referral4invitus.ReferralCodes `json:"codes"`
}

func (r *RecordReferralCodesRequest) Validate() error {
	if err := (&MyReferralLinkRequest{ProductID: r.ProductID}).Validate(); err != nil {
		return err
	}
	return r.Codes.Validate()
}

// RegisterAccountReferralRoute installs only the configured account-capture
// route. It returns no referrer identity or financial information to the client.
func RegisterAccountReferralRoute(handle func(string, string, http.HandlerFunc), db dal.TransactionCoordinator, full func(*sneatauth.Token) bool, capture referral4invitus.AccountCodes) {
	if db == nil || full == nil || capture == nil {
		return
	}
	handle(http.MethodPost, "/v0/invites/record_referral_codes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		var q RecordReferralCodesRequest
		ctx, err := apicore.VerifyAuthenticatedRequestAndDecodeBody(w, r, verify.DefaultJsonWithAuthRequired, &q)
		if err != nil {
			return
		}
		tok := sneatauth.AuthTokenFromContext(ctx)
		if tok == nil || tok.UID == "" || tok.UID != ctx.User().GetUserID() || tok.UID != q.ExpectedUserID {
			http.Error(w, "full account required", http.StatusForbidden)
			return
		}
		verified := *tok
		if !full(&verified) {
			http.Error(w, "full account required", http.StatusForbidden)
			return
		}
		err = db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			write, e := capture(txCtx, tx, q.ProductID, tok.UID, q.Codes, time.Now().UTC().Truncate(time.Microsecond))
			if e != nil || write == nil {
				return e
			}
			return write(txCtx, tx)
		})
		if tries4invitus.Refuse(w, err) {
			return
		}
		if err != nil {
			http.Error(w, "referral recording unavailable", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}
