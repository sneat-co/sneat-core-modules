package api4spaceus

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
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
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

func updateSpaceTitleMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Error.Message
}

const updateWriteRouteSpaceTitle = `{"spaceID":"` + string(writeRouteSpaceID) + `","title":"New name"}`

// newRenameRouteDB stores the write route Space with a member of the given
// role, so that the route runs through the real facade. Without a role, the
// member's user record has no brief of the Space.
func newRenameRouteDB(t *testing.T, role string, change func(*dbo4spaceus.SpaceDbo)) dal.DB {
	t.Helper()
	db := newWriteRouteFixture(t, coretypes.SpaceTypeGroup)
	space := dbo4spaceus.NewSpaceEntryWithDbo(writeRouteSpaceID, loadWriteRouteSpace(t, db))
	if change != nil {
		change(space.Data)
	}
	now := time.Now()
	user := &dbo4userus.UserDbo{}
	user.Type = briefs4contactus.ContactTypePerson
	user.Status = dbmodels.StatusActive
	user.Names = &person.NameFields{FirstName: "First", LastName: "Last"}
	user.Gender = "unknown"
	user.AgeGroup = "unknown"
	user.CountryID = with.UnknownCountryID
	user.CreatedAt = now
	user.CreatedBy = writeRouteMember
	user.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	if role != "" {
		user.SetSpaceBrief(writeRouteSpaceID, &dbo4userus.UserSpaceBrief{
			SpaceBrief:    space.Data.SpaceBrief,
			UserContactID: "c1",
			Roles:         []string{role},
		})
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, space.Record); err != nil {
			return err
		}
		return tx.Insert(ctx, dbo4userus.NewUserEntryWithDbo(writeRouteMember, user).Record)
	}))
	return db
}

func TestHttpPostUpdateSpaceTitle_RenamesThroughTheFacade(t *testing.T) {
	mockAuth(t, writeRouteMember)
	db := newRenameRouteDB(t, const4contactus.SpaceMemberRoleAdmin, nil)
	w := postUpdateSpaceTitle(facade.WithSneatDB(context.Background(), db), updateWriteRouteSpaceTitle)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.Empty(t, w.Body.String())
	require.Equal(t, "New name", loadWriteRouteSpace(t, db).Title)
}

// The settings page shows the text after "bad request: " as the reason.
func TestHttpPostUpdateSpaceTitle_ReasonsOfRefusal(t *testing.T) {
	mockAuth(t, writeRouteMember)
	owner := const4contactus.SpaceMemberRoleOwner
	for name, tc := range map[string]struct {
		change func(*dbo4spaceus.SpaceDbo)
		title  string
		want   string
	}{
		"personal": {want: "bad request: a personal space can not be renamed",
			change: func(space *dbo4spaceus.SpaceDbo) { space.Type = coretypes.SpaceTypePersonal }},
		"archived": {want: "bad request: restore the space before renaming it",
			change: func(space *dbo4spaceus.SpaceDbo) { space.Status = dbmodels.StatusArchived }},
		"too_long": {want: "bad request: a space title can not be longer than 100 characters",
			title: strings.Repeat("a", facade4spaceus.MaxSpaceTitleLength+1)},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := facade.WithSneatDB(context.Background(), newRenameRouteDB(t, owner, tc.change))
			body := updateWriteRouteSpaceTitle
			if tc.title != "" {
				body = strings.Replace(body, "New name", tc.title, 1)
			}
			w := postUpdateSpaceTitle(ctx, body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
			require.Equal(t, tc.want, updateSpaceTitleMessage(t, w))
		})
	}
}

// The page never sends an empty or a padded title, so these answer with the
// usual validation text of a malformed request.
func TestHttpPostUpdateSpaceTitle_MalformedTitle(t *testing.T) {
	mockAuth(t, writeRouteMember)
	ctx := facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB())
	for _, title := range []string{"", " ", " padded"} {
		w := postUpdateSpaceTitle(ctx, strings.Replace(updateWriteRouteSpaceTitle, "New name", title, 1))
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, updateSpaceTitleMessage(t, w), "title")
	}
}

// Whoever may not rename the Space, and whoever names a Space that does not
// exist, get the same bytes.
func TestHttpPostUpdateSpaceTitle_ForbiddenIsByteIdentical(t *testing.T) {
	bodies := map[string]string{}
	for name, tc := range map[string]struct {
		userID string
		db     dal.DB
	}{
		"member":      {writeRouteMember, newRenameRouteDB(t, const4contactus.SpaceMemberRoleMember, nil)},
		"contributor": {writeRouteMember, newRenameRouteDB(t, const4contactus.SpaceMemberRoleContributor, nil)},
		"no_brief":    {writeRouteMember, newRenameRouteDB(t, "", nil)},
		"no_user":     {writeRouteMember, newWriteRouteFixture(t, coretypes.SpaceTypeGroup)},
		"outsider":    {writeRouteOutsider, newWriteRouteFixture(t, coretypes.SpaceTypeSystem)},
		"missing":     {writeRouteMember, sneatcoretesting.NewMemoryDB()},
	} {
		mockAuth(t, tc.userID)
		w := postUpdateSpaceTitle(facade.WithSneatDB(context.Background(), tc.db), updateWriteRouteSpaceTitle)
		require.Equal(t, http.StatusForbidden, w.Code, "%s: %s", name, w.Body.String())
		bodies[name] = w.Body.String()
	}
	for name, body := range bodies {
		require.Equal(t, bodies["missing"], body, name)
	}
}
