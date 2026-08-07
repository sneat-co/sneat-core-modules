package dbo4spaceus

import (
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// SpacesCollection table name
const SpacesCollection = "spaces"
const SpacesFiled = "spaces"

//const SpaceBriefsCollection = "briefs"

// ValidateSpaceID applies the canonical constraints used by Space keys without
// panicking. Request DTOs must call this before passing untrusted IDs to
// NewSpaceKey.
//
// Forwards to sneat-go-core/coretypes.
func ValidateSpaceID(spaceID coretypes.SpaceID) error {
	return coretypes.ValidateSpaceID(spaceID)
}

// NewSpaceKey create new doc ref
//
// Forwards to sneat-go-core/coretypes.
func NewSpaceKey(spaceID coretypes.SpaceID) *record.Key {
	return coretypes.NewSpaceKey(spaceID)
}
