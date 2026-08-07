package dbo4linkage

import (
	"fmt"
	"net/url"

	"github.com/sneat-co/sneat-go-core/coretypes"
)

// ItemRef is a persistence-neutral reference to an item owned by an
// extension's collection, e.g. a Contactus contact or a Calendarius
// happening.
//
// This is a true type alias (not a defined type) to
// sneat-go-core/coretypes.ItemRef, where the struct and its constructors and
// ID/String/Validate/DocID methods now live after being promoted out of this
// package to break a module import cycle between sneat-core-modules and
// ext-contactus/backend. Keeping it a true alias (the "=" form) is required:
// values must stay interchangeable with coretypes.ItemRef across the fleet,
// which a defined type would break.
type ItemRef = coretypes.ItemRef

// NewItemRefSameSpace returns an ItemRef for an item that lives in the same
// space as the caller, so itemID must not carry a "@{spaceID}" suffix.
// Forwards to sneat-go-core/coretypes.
func NewItemRefSameSpace(extID coretypes.ExtID, collection, itemID string) ItemRef {
	return coretypes.NewItemRefSameSpace(extID, collection, itemID)
}

// NewItemRefFromQueryString builds an ItemRef from URL query parameters:
// "m" (extension/module ID), "c" (collection), "i" (item ID), and an optional
// "s" (space ID) that gets appended to the item ID as a "@{spaceID}" suffix.
// Forwards to sneat-go-core/coretypes.
func NewItemRefFromQueryString(values url.Values) (itemRef ItemRef, err error) {
	return coretypes.NewItemRefFromQueryString(values)
}

// ItemRefExtensionID returns the extension-scoped query-string fragment for
// ref's ExtID.
//
// This was NOT promoted to sneat-go-core/coretypes.ItemRef along with the
// rest of the type: Go does not permit defining methods on a type alias to a
// type from another package, so it is kept here as a free function taking
// the ref as a parameter instead of a method on ItemRef.
func ItemRefExtensionID(ref ItemRef) string {
	return "m=" + string(ref.ExtID)
}

// ItemRefExtensionCollectionPath returns the "{extID}.{collection}" path for
// ref. Kept as a free function for the same reason as ItemRefExtensionID.
func ItemRefExtensionCollectionPath(ref ItemRef) string {
	// The order is important for the RelatedIDs field
	return fmt.Sprintf("%s.%s", ref.ExtID, ref.Collection)
}

// ItemRefExtensionCollectionID returns the "m={extID}&c={collection}"
// identifier for ref. Kept as a free function for the same reason as
// ItemRefExtensionID.
func ItemRefExtensionCollectionID(ref ItemRef) string {
	return fmt.Sprintf("m=%s&c=%s", ref.ExtID, ref.Collection)
}
