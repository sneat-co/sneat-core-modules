package api4spaceus

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
)

func TestHttpPostArchiveAndRestoreSpace(t *testing.T) {
	origArchive, origRestore := archiveSpace, restoreSpace
	t.Cleanup(func() { archiveSpace, restoreSpace = origArchive, origRestore })

	for _, route := range []struct {
		path    string
		handler http.HandlerFunc
		seam    *func(facade.ContextWithUser, dto4spaceus.SpaceRequest) error
	}{
		{path: "/v0/spaces/archive_space", handler: httpPostArchiveSpace, seam: &archiveSpace},
		{path: "/v0/spaces/restore_space", handler: httpPostRestoreSpace, seam: &restoreSpace},
	} {
		for _, tc := range []struct {
			name string
			err  error
			want int
		}{
			{name: "done", want: http.StatusNoContent},
			{name: "not_manager", err: dal4spaceus.ErrNotSpaceManager, want: http.StatusForbidden},
			{name: "personal", err: facade4spaceus.ErrArchivePersonalSpace, want: http.StatusBadRequest},
			{name: "internal", err: errors.New("boom"), want: http.StatusInternalServerError},
		} {
			t.Run(route.path+"/"+tc.name, func(t *testing.T) {
				mockVerifyAndDecode(t, "u1")
				var got dto4spaceus.SpaceRequest
				*route.seam = func(_ facade.ContextWithUser, request dto4spaceus.SpaceRequest) error {
					got = request
					return tc.err
				}
				w := httptest.NewRecorder()
				route.handler(w, httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(`{"spaceID":"s1"}`)))
				if w.Code != tc.want {
					t.Fatalf("expected %d, got %d: %s", tc.want, w.Code, w.Body.String())
				}
				if got.SpaceID != "s1" {
					t.Fatalf("expected spaceID s1, got %q", got.SpaceID)
				}
			})
		}
	}
}
