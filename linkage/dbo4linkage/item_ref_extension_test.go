package dbo4linkage

import "testing"

// TestItemRefExtensionHelpers covers the 3 free functions that stayed behind
// when ItemRef was promoted to sneat-go-core/coretypes: Go does not permit
// defining methods on a type alias to another package's type, so
// ExtensionID/ExtensionCollectionPath/ExtensionCollectionID became free
// functions here instead of ItemRef methods.
func TestItemRefExtensionHelpers(t *testing.T) {
	ref := ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: "item1"}

	if got, want := ItemRefExtensionID(ref), "m=contactus"; got != want {
		t.Errorf("ItemRefExtensionID() = %q, want %q", got, want)
	}
	if got, want := ItemRefExtensionCollectionPath(ref), "contactus.contacts"; got != want {
		t.Errorf("ItemRefExtensionCollectionPath() = %q, want %q", got, want)
	}
	if got, want := ItemRefExtensionCollectionID(ref), "m=contactus&c=contacts"; got != want {
		t.Errorf("ItemRefExtensionCollectionID() = %q, want %q", got, want)
	}
}
