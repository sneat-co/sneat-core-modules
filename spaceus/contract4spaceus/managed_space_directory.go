package contract4spaceus

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ManagedSpace is the safe projection of a Space an authenticated actor may
// administer for a server-configured extension module. It deliberately omits
// membership, roles, module configuration, contacts, and other user details.
type ManagedSpace struct {
	SpaceID   coretypes.SpaceID   `json:"spaceID"`
	Title     string              `json:"title"`
	SpaceType coretypes.SpaceType `json:"spaceType"`
}

// ManagedSpaceDirectory is a storage-neutral current-state directory for
// trusted extension adapters. It must derive the actor from ctx, treat only
// server-owned module IDs and roles as authority inputs, and fail closed rather
// than returning a partial directory when stored authority cannot be read or
// validated. Browser requests must never control the module ID or roles.
type ManagedSpaceDirectory interface {
	// ListActiveOrdinarySpacesForRoles returns active ordinary Spaces for which
	// the authenticated actor is currently a member, holds any requested
	// canonical Core role, and has the exact requested module enabled.
	ListActiveOrdinarySpacesForRoles(
		ctx facade.ContextWithUser,
		moduleID coretypes.ExtID,
		requiredRoles []string,
	) ([]ManagedSpace, error)
}
