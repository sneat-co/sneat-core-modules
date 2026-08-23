package api4auth

import (
	"slices"
	"testing"

	"github.com/strongo/strongoapp"
)

func TestInitApiForAuth(t *testing.T) {
	var registered []string
	InitApiForAuth(func(method, path string, handler strongoapp.HttpHandlerWithContext) {
		registered = append(registered, method+" "+path)
	})

	missing := false
	for _, expected := range []string{
		"POST /api4debtus/auth/login-id",
	} {
		if !slices.Contains(registered, expected) {
			missing = true
			t.Errorf("expected %q to be registered", expected)
		}
	}
	if missing {
		t.Logf("registered: %+v", registered)
	}
}

// TestInitApiForAuth_noFacebookRoutes guards the removal of the dead Facebook /
// Facebook Messenger sign-in stub. Its handlers panicked instead of returning an
// error, nothing routed to them, and the persistence layer beneath them was never
// implemented. Re-registering these paths would expose panicking auth endpoints,
// so re-adding them must come with a working implementation, not just a route.
func TestInitApiForAuth_noFacebookRoutes(t *testing.T) {
	var registered []string
	InitApiForAuth(func(method, path string, handler strongoapp.HttpHandlerWithContext) {
		registered = append(registered, method+" "+path)
	})

	for _, removed := range []string{
		"POST /api4debtus/auth/fb/signed",
		"POST /api4debtus/auth/sign-in-with-fbm",
	} {
		if slices.Contains(registered, removed) {
			t.Errorf("route %q was removed as a dead panicking stub but is registered again", removed)
		}
	}
}
