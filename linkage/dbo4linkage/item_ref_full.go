package dbo4linkage

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// SpaceItemIDSeparator is the reserved separator used to append an optional
// "@{spaceID}" suffix to an ItemRef's ItemID (sneat-specs Decision 0002):
// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
//
// Forwards to sneat-go-core/coretypes.
const SpaceItemIDSeparator = coretypes.SpaceItemIDSeparator

// NewFullItemRef returns an ItemRef in an arbitrary space.
//
// specscore: decisions/0002-reserved-extension-space-ids
// Ref serialization: omit the "@{spaceID}" suffix for the spaceless system
// namespace. See sneat-specs Decision 0002:
// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
//
// Forwards to sneat-go-core/coretypes.
func NewFullItemRef(extID coretypes.ExtID, collection string, spaceID coretypes.SpaceID, itemID string) ItemRef {
	return coretypes.NewFullItemRef(extID, collection, spaceID, itemID)
}
