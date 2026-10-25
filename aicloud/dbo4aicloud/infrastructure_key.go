package dbo4aicloud

import "github.com/dal-go/record"

// InfrastructureRootKey owns private global AI admission and decision metadata.
// Space/account-owned money counters retain their injected authoritative keys.
func InfrastructureRootKey() *record.Key { return record.NewKeyWithID("ext", "aicloud") }

// InfrastructureKey retains the collection ID and opaque record ID under the
// owning extension. Firestore rules must deny client access to this subtree.
func InfrastructureKey(collection, id string) *record.Key {
	return record.NewKeyWithParentAndID(InfrastructureRootKey(), collection, id)
}
