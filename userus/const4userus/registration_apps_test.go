package const4userus

import (
	"reflect"
	"testing"
)

func TestRegistrationAppsIsClosedCurrentFirstPartyCatalog(t *testing.T) {
	want := []string{
		"aaproject", "agendum", "askstage", "bookius", "budgetus", "class", "colivius", "commitius",
		"communitycentrum", "contactus", "creche", "datatug", "debtus", "docus", "dream7",
		"eventus", "feis", "formius", "gameboard", "kidsclub", "listus", "localius", "logist",
		"motorius", "neighbours", "parish", "prioritarius", "remindius", "renewon", "renterra",
		"requoter", "rsvp", "rsvpexpress", "schoolus", "sizeus", "sneat", "sneatclub", "sourcer",
		"splitus", "sportclubs", "sportius", "team", "togethered", "tournament", "trackus", "work",
		"yachtius", "yardius",
	}
	apps := RegistrationApps()
	got := make([]string, len(apps))
	for i, app := range apps {
		got[i] = app.ID
		if app.Label == "" {
			t.Errorf("app %q has an empty label", app.ID)
		}
		if lookedUp, ok := LookupRegistrationApp(app.ID); !ok || lookedUp != app {
			t.Errorf("lookup for %q = %+v, %v", app.ID, lookedUp, ok)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registration app IDs = %v, want closed catalog %v", got, want)
	}
	if _, ok := LookupRegistrationApp("template"); ok {
		t.Fatal("template-only app identity must not be treated as a product registration")
	}
	if _, ok := LookupRegistrationApp("caller-chosen"); ok {
		t.Fatal("open string app ID was accepted")
	}
}
