package api4invitus

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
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
}
