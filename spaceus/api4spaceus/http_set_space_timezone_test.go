package api4spaceus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func postSetSpaceTimezone(ctx context.Context, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/v0/spaces/set_space_timezone", strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	httpPostSetSpaceTimezone(w, r)
	return w
}

func TestHttpPostSetSpaceTimezone(t *testing.T) {
	const body = `{"spaceID":"` + string(writeRouteSpaceID) + `","timezone":"Europe/Dublin"}`

	t.Run("member_sets_and_changes_it", func(t *testing.T) {
		mockAuth(t, writeRouteMember)
		db := newWriteRouteFixture(t, coretypes.SpaceTypeGroup)
		ctx := facade.WithSneatDB(context.Background(), db)
		w := postSetSpaceTimezone(ctx, body)
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		require.Equal(t, "Europe/Dublin", loadWriteRouteSpace(t, db).Timezone.Iana)
		w = postSetSpaceTimezone(ctx, strings.Replace(body, "Europe/Dublin", "Asia/Tokyo", 1))
		require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		require.Equal(t, "Asia/Tokyo", loadWriteRouteSpace(t, db).Timezone.Iana)
	})
	t.Run("outsider_is_refused_also_in_a_system_space", func(t *testing.T) {
		mockAuth(t, writeRouteOutsider)
		for _, spaceType := range []coretypes.SpaceType{coretypes.SpaceTypeGroup, coretypes.SpaceTypeSystem} {
			db := newWriteRouteFixture(t, spaceType)
			w := postSetSpaceTimezone(facade.WithSneatDB(context.Background(), db), body)
			require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
			require.Nil(t, loadWriteRouteSpace(t, db).Timezone)
		}
	})
	t.Run("signed_out", func(t *testing.T) {
		mockAuth(t, "")
		require.Equal(t, http.StatusUnauthorized, postSetSpaceTimezone(context.Background(), body).Code)
	})
	t.Run("unknown_zone", func(t *testing.T) {
		mockAuth(t, writeRouteMember)
		db := newWriteRouteFixture(t, coretypes.SpaceTypeGroup)
		w := postSetSpaceTimezone(facade.WithSneatDB(context.Background(), db), strings.Replace(body, "Dublin", "Nowhere", 1))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Nil(t, loadWriteRouteSpace(t, db).Timezone)
	})
	t.Run("only_if_unset_never_replaces_another_zone", func(t *testing.T) {
		mockAuth(t, writeRouteMember)
		db := newWriteRouteFixture(t, coretypes.SpaceTypeGroup)
		ctx := facade.WithSneatDB(context.Background(), db)
		onlyIfUnset := strings.Replace(body, `{`, `{"onlyIfUnset":true,`, 1)
		for range 2 { // repeating the same zone is harmless
			w := postSetSpaceTimezone(ctx, onlyIfUnset)
			require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
		}
		w := postSetSpaceTimezone(ctx, strings.Replace(onlyIfUnset, "Europe/Dublin", "Asia/Tokyo", 1))
		require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
		require.Equal(t, "Europe/Dublin", loadWriteRouteSpace(t, db).Timezone.Iana)
	})
	t.Run("archived_space", func(t *testing.T) {
		mockAuth(t, writeRouteMember)
		db := newRenameRouteDB(t, "member", func(space *dbo4spaceus.SpaceDbo) { space.Status = dbmodels.StatusArchived })
		w := postSetSpaceTimezone(facade.WithSneatDB(context.Background(), db), body)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Nil(t, loadWriteRouteSpace(t, db).Timezone)
	})
}
