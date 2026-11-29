package api4invitus

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestRecordAccountReferralRoute(t *testing.T) {
	_, db := sneatcoretesting.ContextWithMemoryDB(t.Context())
	var h http.HandlerFunc
	mount := func(method, path string, handler http.HandlerFunc) {
		require.Equal(t, "POST", method)
		require.Equal(t, "/v0/invites/record_referral_codes", path)
		h = handler
	}
	var captured, changes int
	var failure, captureErr error
	var nilWriter bool
	record := func(_ context.Context, tx dal.ReadSession, product, uid string, codes referral4invitus.ReferralCodes, now time.Time) (referral4invitus.Writer, error) {
		captured++
		if captureErr != nil {
			return nil, captureErr
		}
		if nilWriter {
			return nil, nil
		}
		require.NotNil(t, tx)
		require.Equal(t, "buyer", uid)
		require.Equal(t, "qnastage", product)
		require.Len(t, codes, 1)
		require.True(t, now.After(codes[0].At))
		return func(context.Context, dal.ReadwriteTransaction) error { changes++; return failure }, nil
	}
	full := func(token *sneatauth.Token) bool { return token.Original == "full" }
	RegisterAccountReferralRoute(mount, db, nil, record)
	require.Nil(t, h)
	RegisterAccountReferralRoute(mount, db, full, record)
	require.NotNil(t, h)
	var token *sneatauth.Token
	previous := apicore.GetAuthTokenFromHttpRequest
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest = previous })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		if token == nil {
			return nil, errors.New("no credential")
		}
		return token, nil
	}
	post := func(owner string) int {
		req := httptest.NewRequest(http.MethodPost, "/v0/invites/record_referral_codes", strings.NewReader(`{"expectedUserID":"`+owner+`","productID":"qnastage","codes":[{"code":"mi_`+strings.Repeat("a", 32)+`","at":"2020-01-01T00:00:00Z"}]}`))
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h(w, req)
		return w.Code
	}
	token = nil
	require.NotEqual(t, 204, post("buyer"))
	token = &sneatauth.Token{UID: "buyer", Original: "anonymous"}
	require.Equal(t, 403, post("buyer"))
	token.Original = "full"
	require.Equal(t, 403, post("other"))
	require.Zero(t, captured)
	require.Equal(t, 204, post("buyer"))
	require.Equal(t, 1, changes)
	failure = errors.New("transaction aborted")
	require.Equal(t, 503, post("buyer"))
	failure = nil
	nilWriter = true
	require.Equal(t, 204, post("buyer"), "no write needed")
	nilWriter = false
	captureErr = errors.New("capture failed")
	require.Equal(t, 503, post("buyer"))
}

func TestRecordReferralCodesRequest_Validate_RefusesBadProduct(t *testing.T) {
	require.Error(t, (&RecordReferralCodesRequest{ProductID: ""}).Validate())
}
