package invitus

import (
	"github.com/sneat-co/sneat-core-modules/invitus/api4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/const4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/extension"
)

// Extension returns the invitus extension. It also wires invitus as the
// pending-invites reader Core Spaces consults before deleting a Space.
func Extension() extension.Config {
	facade4spaceus.RegisterPendingSpaceInvitesReader(facade4invitus.NewSpaceInvites())
	return extension.NewExtension(const4invitus.ExtensionID, extension.RegisterRoutes(api4invitus.RegisterHttpRoutes))
}
