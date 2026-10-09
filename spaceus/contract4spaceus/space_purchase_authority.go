package contract4spaceus

import (
	"context"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// SpacePurchaseAuthority proves that the authenticated actor may purchase for
// an ordinary shared Space using current records from the caller's transaction.
// The required owner/admin roles are fixed by Core, independent of modules.
type SpacePurchaseAuthority interface {
	AuthorizePurchaseInSession(context.Context, dal.ReadSession, coretypes.SpaceID, string) error
}
