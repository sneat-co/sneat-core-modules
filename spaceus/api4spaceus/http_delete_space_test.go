package api4spaceus

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestHttpPostDeleteSpace(t *testing.T) {
	origDelete := deleteSpace
	t.Cleanup(func() { deleteSpace = origDelete })

	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/v0/spaces/delete_space", strings.NewReader(`{"spaceID":"s1"}`))
		httpPostDeleteSpace(w, r)
		return w
	}

	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{name: "deleted", want: http.StatusNoContent},
		{name: "not_owner", err: facade4spaceus.ErrDeleteSpaceNotOwner, want: http.StatusForbidden},
		{name: "pending_invites", err: facade4spaceus.ErrDeleteSpacePendingInvites, want: http.StatusBadRequest},
		{name: "internal", err: errors.New("boom"), want: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockVerifyAndDecode(t, "u1")
			var got dto4spaceus.SpaceRequest
			deleteSpace = func(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest) error {
				got = request
				return tc.err
			}
			w := post()
			if w.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
			if got.SpaceID != "s1" {
				t.Fatalf("expected spaceID s1, got %q", got.SpaceID)
			}
			if tc.err != nil && !strings.Contains(w.Body.String(), tc.err.Error()) && tc.want != http.StatusInternalServerError {
				t.Fatalf("expected body to carry the refusal code, got %s", w.Body.String())
			}
		})
	}
}
