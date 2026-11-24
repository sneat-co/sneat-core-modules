package userus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/delaying"
)

type noopSpaceContactsContributor struct{}

func (noopSpaceContactsContributor) BuildSpaceCreationRecords(
	spaceID coretypes.SpaceID, _ string, _ briefs4contactus.ContactBrief, _ time.Time, _ string,
) ([]record.Record, error) {
	rec := record.NewRecordWithData(record.NewKeyWithID("contactus", "contactus_"+string(spaceID)), &struct{}{})
	rec.MarkAsChanged()
	rec.SetError(nil)
	return []record.Record{rec}, nil
}

// initHandlerOf registers the extension the way a host does and returns its init_user_record handler.
func initHandlerOf(t *testing.T, config extension.Config) http.HandlerFunc {
	t.Helper()
	var handler http.HandlerFunc
	config.Register(extension.NewModuleRegistrationArgs(
		func(method, path string, h http.HandlerFunc) {
			if method == http.MethodPost && path == "/v0/users/init_user_record" {
				handler = h
			}
		},
		func(key string, i any) delaying.Delayer { return nil },
	))
	if handler == nil {
		t.Fatal("extension did not register POST /v0/users/init_user_record")
	}
	return handler
}

func markerExists(t *testing.T, db dal.DB, uid, appID string) bool {
	t.Helper()
	id, err := facade4auth.RegistrationMarkerID(uid, appID)
	if err != nil {
		t.Fatal(err)
	}
	r := record.NewRecordWithData(facade4auth.RegistrationMarkerKey(id), new(map[string]any))
	if err = db.Get(context.Background(), r); err != nil {
		if record.IsNotFound(err) {
			return false
		}
		t.Fatal(err)
	}
	return r.Exists()
}

// B1a wiring, end to end on the memory DB: the QnAStage host's extension gives no default Spaces and writes
// the qnastage marker even when the body names another app; the unbound extension ignores the body's app.
func TestExtensionInitRouteBindsTheApp(t *testing.T) {
	previousToken, previousInfo := apicore.GetAuthTokenFromHttpRequest, sneatauth.GetUserInfo
	t.Cleanup(func() { apicore.GetAuthTokenFromHttpRequest, sneatauth.GetUserInfo = previousToken, previousInfo })
	facade4spaceus.RegisterContactusSpaceContributor(noopSpaceContactsContributor{})
	sneatauth.GetUserInfo = func(_ context.Context, uid string) (*sneatauth.AuthUserInfo, error) {
		return &sneatauth.AuthUserInfo{AuthProviderUserInfo: &sneatauth.AuthProviderUserInfo{UID: uid, ProviderID: "firebase"},
			ProviderUserInfo: []*sneatauth.AuthProviderUserInfo{{ProviderID: "phone", PhoneNumber: "+10000000003"}}}, nil
	}
	qnastage, err := ExtensionForApp("qnastage")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body, wantMarker, noMarker string
		config                           extension.Config
		wantSpaces                       int
	}{
		{name: "qnastage_host_body_datatug", config: qnastage, body: `{"authProvider":"phone","appId":"datatug"}`, wantMarker: "qnastage", noMarker: "datatug"},
		{name: "unbound_host_body_qnastage", config: Extension(), body: `{"authProvider":"phone","appId":"qnastage"}`, noMarker: "qnastage", wantSpaces: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			uid := "wiring-" + tc.name
			apicore.GetAuthTokenFromHttpRequest = func(*http.Request, bool) (*sneatauth.Token, error) {
				return &sneatauth.Token{UID: uid}, nil
			}
			req := httptest.NewRequest(http.MethodPost, "/v0/users/init_user_record", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(facade.WithSneatDB(req.Context(), db))
			res := httptest.NewRecorder()
			initHandlerOf(t, tc.config)(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("status %d: %s", res.Code, res.Body.String())
			}
			user := dbo4userus.NewUserEntry(uid)
			if err := db.Get(context.Background(), user.Record); err != nil {
				t.Fatal(err)
			}
			if len(user.Data.Spaces) != tc.wantSpaces {
				t.Errorf("Spaces = %d, want %d", len(user.Data.Spaces), tc.wantSpaces)
			}
			if tc.wantMarker != "" && !markerExists(t, db, uid, tc.wantMarker) {
				t.Errorf("the bound app's %s marker is missing", tc.wantMarker)
			}
			if markerExists(t, db, uid, tc.noMarker) {
				t.Errorf("the body's app %s got a registration marker", tc.noMarker)
			}
		})
	}
}

// ExtensionForApp binds one app host; an empty or unknown ID must fail startup, never fall back to the
// unbound route (where the body's appId is ignored and QnAStage users would get default Spaces).
func TestExtensionForAppRefusesEmptyAndUnknownAppIDs(t *testing.T) {
	for _, appID := range []string{"", "not-a-catalog-app"} {
		t.Run("app_"+appID, func(t *testing.T) {
			config, err := ExtensionForApp(appID)
			if err == nil || config != nil {
				t.Fatalf("ExtensionForApp(%q) = (%v, %v), want an error and no config", appID, config, err)
			}
		})
	}
}
