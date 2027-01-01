package api4invitus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHttpPostRevokeSpaceInvites(t *testing.T) {
	prevAuth := apicore.GetAuthTokenFromHttpRequest
	prevFacade := revokeSpaceInvites
	t.Cleanup(func() {
		apicore.GetAuthTokenFromHttpRequest = prevAuth
		revokeSpaceInvites = prevFacade
	})
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "owner"}, nil
	}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/invites/revoke_space_invites", strings.NewReader(body))
		httpPostRevokeSpaceInvites(w, r)
		return w
	}

	var got facade4invitus.RevokeSpaceInvitesRequest
	revokeSpaceInvites = func(ctx facade.ContextWithUser, request facade4invitus.RevokeSpaceInvitesRequest) (facade4invitus.RevokeSpaceInvitesResponse, error) {
		got = request
		return facade4invitus.RevokeSpaceInvitesResponse{RevokedCount: 2}, nil
	}
	w := post(`{"spaceID":"space1","inviteID":"inv1"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "space1", string(got.SpaceID))
	assert.Equal(t, "inv1", got.InviteID)
	var response facade4invitus.RevokeSpaceInvitesResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, 2, response.RevokedCount)

	revokeSpaceInvites = func(facade.ContextWithUser, facade4invitus.RevokeSpaceInvitesRequest) (facade4invitus.RevokeSpaceInvitesResponse, error) {
		return facade4invitus.RevokeSpaceInvitesResponse{}, facade.ErrForbidden
	}
	assert.Equal(t, http.StatusForbidden, post(`{"spaceID":"space1"}`).Code)

	revokeSpaceInvites = func(facade.ContextWithUser, facade4invitus.RevokeSpaceInvitesRequest) (facade4invitus.RevokeSpaceInvitesResponse, error) {
		return facade4invitus.RevokeSpaceInvitesResponse{}, errors.New("boom")
	}
	assert.Equal(t, http.StatusInternalServerError, post(`{"spaceID":"space1"}`).Code)
	assert.Equal(t, http.StatusBadRequest, post(`{`).Code)
}

func TestRoutesAnswerTheLimit(t *testing.T) {
	limited := limitedError(t)
	previousAuth, previousRevoke := apicore.GetAuthTokenFromHttpRequest, revokeSpaceInvites
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest, revokeSpaceInvites = previousAuth, previousRevoke })
	apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
		return &sneatauth.Token{UID: "buyer"}, nil
	}
	revokeSpaceInvites = func(facade.ContextWithUser, facade4invitus.RevokeSpaceInvitesRequest) (response facade4invitus.RevokeSpaceInvitesResponse, err error) {
		return response, limited
	}
	routes := map[string]http.HandlerFunc{`{"spaceID":"space1","inviteID":"inv1"}`: httpPostRevokeSpaceInvites}
	RegisterAccountReferralRoute(func(_, _ string, handler http.HandlerFunc) {
		routes[`{"expectedUserID":"buyer","productID":"qnastage","codes":[]}`] = handler
	}, sneatcoretesting.NewMemoryDB(), func(*sneatauth.Token) bool { return true },
		func(context.Context, dal.ReadSession, string, string, referral4invitus.ReferralCodes, time.Time) (referral4invitus.Writer, error) {
			return nil, limited
		})
	for body, route := range routes {
		w := httptest.NewRecorder()
		route(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}

func limitedError(t *testing.T) error {
	t.Helper()
	limiter := tries4invitus.New(nil)
	for i := range tries4invitus.WrongPerCaller + 1 {
		try, err := limiter.Begin(facade.NewContextWithUserID(context.Background(), "buyer"), strings.Repeat("2", i+1), "")
		if err != nil {
			return err
		}
		try.End(tries4invitus.NoSuchCode)
	}
	t.Fatal("no limit")
	return nil
}
