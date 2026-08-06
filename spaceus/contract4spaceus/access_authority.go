package contract4spaceus

import (
	"context"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

// AccessAuthority resolves current Core Space state for trusted extension
// adapters. It does not grant a product capability or assign a business role:
// products map canonical Space roles to their own narrow operations.
//
// The contract exists so extensions never read Space or User persistence
// records directly. Browser requests must not control the actor, required
// module, or required-role values passed to these methods.
type AccessAuthority interface {
	// VerifyActiveOrdinarySpace requires an active ordinary shared Space with
	// the exact requested enabled module marker.
	VerifyActiveOrdinarySpace(context.Context, coretypes.SpaceID, string) error

	// AuthorizeCurrentRoles requires the actor to remain in the current Space
	// member list and to hold any one of the supplied canonical Core roles.
	AuthorizeCurrentRoles(context.Context, coretypes.SpaceID, string, []string) error
}
