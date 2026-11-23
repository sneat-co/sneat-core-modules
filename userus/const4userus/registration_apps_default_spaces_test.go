package const4userus

import (
	"encoding/json"
	"testing"
)

// N7: AMAStage sign-up creates no default Spaces. Every other app, and a
// request without an app ID, keeps today's behaviour (both default Spaces).
func TestCreatesDefaultSpacesOnSignUp(t *testing.T) {
	cases := map[string]bool{"": true, "unknown-app": true}
	for _, app := range RegistrationApps() {
		cases[app.ID] = app.ID != "amastage"
	}
	if _, ok := cases["amastage"]; !ok {
		t.Fatal("amastage must be a registration app")
	}
	for appID, want := range cases {
		if got := CreatesDefaultSpacesOnSignUp(appID); got != want {
			t.Errorf("CreatesDefaultSpacesOnSignUp(%q) = %v, want %v", appID, got, want)
		}
	}
}

// The policy flag is code-only: the catalog's wire shape stays {id, label}.
func TestRegistrationAppWireShapeHasNoPolicyField(t *testing.T) {
	for _, app := range RegistrationApps() {
		b, err := json.Marshal(app)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err = json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if len(m) != 2 || m["id"] != app.ID || m["label"] != app.Label {
			t.Errorf("app %q serialises as %s, want only id and label", app.ID, b)
		}
	}
}
