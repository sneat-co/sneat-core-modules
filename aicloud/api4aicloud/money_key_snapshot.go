// Copyright 2026 Sneat.app

package api4aicloud

import (
	"errors"

	"github.com/dal-go/record"
)

// cloneGuardKey takes ownership of a guard-supplied money key before handing
// the request to a store. The concrete store snapshots independently at entry
// so neither a custom store nor a retry can observe guard-owned mutations.
func cloneGuardKey(key *record.Key) (*record.Key, error) {
	if key == nil {
		return nil, errors.New("aicloud: missing money key")
	}
	id, ok := key.ID.(string)
	if !ok || record.ValidateStringID(id) != nil || key.Collection() == "" {
		return nil, errors.New("aicloud: invalid money key component")
	}
	var parent *record.Key
	if key.Parent() != nil {
		var err error
		if parent, err = cloneGuardKey(key.Parent()); err != nil {
			return nil, err
		}
	}
	return record.NewKeyWithParentAndID(parent, key.Collection(), id), nil
}
