package api4userus

import (
	"context"
	"net/http"
	"testing"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/facade4auth"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// B1a (ruling A), end to end on the memory DB: app identity comes only from a host-bound route.

func registrationMarkerExists(t *testing.T, c *initUserRecordCall, uid, appID string) bool {
	t.Helper()
	id, err := facade4auth.RegistrationMarkerID(uid, appID)
	if err != nil {
		t.Fatal(err)
	}
	r := record.NewRecordWithData(facade4auth.RegistrationMarkerKey(id), new(map[string]any))
	if err = c.db.Get(context.Background(), r); err != nil {
		if record.IsNotFound(err) {
			return false
		}
		t.Fatal(err)
	}
	return r.Exists()
}

func defaultSpaceCounts(c *initUserRecordCall, uid string) (family, personal int) {
	user := c.user(uid)
	return len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypeFamily)), len(user.Data.GetSpaceBriefsByType(coretypes.SpaceTypePersonal))
}

func TestInitUserRecordUnboundRouteIgnoresBodyAppID(t *testing.T) {
	phone := &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+10000000001"}
	for _, appID := range []string{"askstage", "datatug"} {
		t.Run(appID, func(t *testing.T) {
			c := newInitUserRecordCall(t, phone)
			uid := "unbound-" + appID
			if res := c.post(uid, `{"authProvider":"phone","appId":"`+appID+`"}`); res.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
			}
			if family, personal := defaultSpaceCounts(c, uid); family != 1 || personal != 1 {
				t.Errorf("body appId %q chose the Space policy: family=%d personal=%d, want 1 and 1", appID, family, personal)
			}
			if registrationMarkerExists(t, c, uid, appID) {
				t.Errorf("body appId %q wrote that app's registration marker", appID)
			}
		})
	}
}

func TestInitUserRecordBoundRouteAppliesAppPolicy(t *testing.T) {
	phone := &sneatauth.AuthProviderUserInfo{ProviderID: "phone", PhoneNumber: "+10000000002"}
	for _, tc := range []struct {
		appID                  string
		wantFamily, wantPerson int
	}{
		{appID: "askstage"},
		{appID: "datatug", wantFamily: 1, wantPerson: 1},
	} {
		t.Run(tc.appID, func(t *testing.T) {
			c := newInitUserRecordCall(t, phone)
			uid := "bound-" + tc.appID
			if res := c.postTo(httpInitUserRecordForApp(tc.appID), uid, `{"authProvider":"phone"}`); res.Code != http.StatusOK {
				t.Fatalf("status = %d, body: %s", res.Code, res.Body.String())
			}
			if family, personal := defaultSpaceCounts(c, uid); family != tc.wantFamily || personal != tc.wantPerson {
				t.Errorf("bound %q route: family=%d personal=%d, want %d and %d", tc.appID, family, personal, tc.wantFamily, tc.wantPerson)
			}
			if !registrationMarkerExists(t, c, uid, tc.appID) {
				t.Errorf("bound %q route did not write the app's registration marker", tc.appID)
			}
		})
	}
}
