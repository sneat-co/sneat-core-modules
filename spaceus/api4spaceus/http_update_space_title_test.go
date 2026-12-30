package api4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

const updateSpaceTitlePath = "/v0/spaces/update_space_title"

func postUpdateSpaceTitle(ctx context.Context, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, updateSpaceTitlePath, strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	httpPostUpdateSpaceTitle(w, r)
	return w
}

func TestHttpPostUpdateSpaceTitle(t *testing.T) {
	orig := renameSpace
	t.Cleanup(func() { renameSpace = orig })

	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{name: "done", want: http.StatusNoContent},
		{name: "not_manager", err: dal4spaceus.ErrNotSpaceManager, want: http.StatusForbidden},
		{name: "personal", err: facade4spaceus.ErrRenamePersonalSpace, want: http.StatusBadRequest},
		{name: "archived", err: facade4spaceus.ErrRenameNotActiveSpace, want: http.StatusBadRequest},
		{name: "internal", err: errors.New("boom"), want: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockAuth(t, "u1")
			var got dto4spaceus.UpdateSpaceTitleRequest
			renameSpace = func(_ facade.ContextWithUser, request dto4spaceus.UpdateSpaceTitleRequest) error {
				got = request
				return tc.err
			}
			w := postUpdateSpaceTitle(context.Background(), `{"spaceID":"s1","title":"New name"}`)
			require.Equal(t, tc.want, w.Code, w.Body.String())
			require.Equal(t, coretypes.SpaceID("s1"), got.SpaceID)
			require.Equal(t, "New name", got.Title)
		})
	}
}

// The settings page shows the text after "bad request: " as the reason, so an
// invalid title and a refusal must both answer 400 in that shape.
func TestHttpPostUpdateSpaceTitle_InvalidTitle(t *testing.T) {
	mockAuth(t, "u1")
	ctx := facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB())
	for name, tc := range map[string]struct{ title, want string }{
		"blank":    {title: " ", want: "title"},
		"too_long": {title: strings.Repeat("a", facade4spaceus.MaxSpaceTitleLength+1), want: "bad request: a space title can not be longer than 100 characters"},
	} {
		t.Run(name, func(t *testing.T) {
			w := postUpdateSpaceTitle(ctx, `{"spaceID":"s1","title":"`+tc.title+`"}`)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			var body struct {
				Error struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
			require.Contains(t, body.Error.Message, tc.want)
		})
	}
}

// Through the real facade: whoever is not a member, and a Space that does not
// exist, get the same 403 as archive_space gives.
func TestHttpPostUpdateSpaceTitle_OutsiderAndMissingSpace(t *testing.T) {
	mockAuth(t, writeRouteOutsider)
	request := `{"spaceID":"` + string(writeRouteSpaceID) + `","title":"New name"}`
	var bodies []string
	for name, ctx := range map[string]context.Context{
		"outsider": facade.WithSneatDB(context.Background(), newWriteRouteFixture(t, coretypes.SpaceTypeSystem)),
		"missing":  facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()),
	} {
		w := postUpdateSpaceTitle(ctx, request)
		require.Equal(t, http.StatusForbidden, w.Code, "%s: %s", name, w.Body.String())
		bodies = append(bodies, w.Body.String())
	}
	require.Equal(t, bodies[0], bodies[1])
}
