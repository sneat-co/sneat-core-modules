package facade4invitus

import (
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/tries4invitus"
)

// FreshTries gives a test its own limiter.
func FreshTries(t *testing.T) {
	t.Helper()
	previous := inviteTries
	t.Cleanup(func() { inviteTries = previous })
	inviteTries = tries4invitus.New(nil)
}
