package dbo4linkage

// The Clone methods below are typed deep copies. They share no map, slice or
// pointer with the original and cannot fail. They reproduce the normalisation of
// the JSON round trip they replace: an empty map or slice that the JSON tags
// mark `omitempty` becomes nil, a nil nested map, slice or pointer stays nil,
// and a nested map that is empty but not nil stays empty and non-nil.
//
// One known difference: a JSON round trip replaces bytes that are not valid
// UTF-8 with U+FFFD, a typed copy keeps them. Callers only pass strings that
// encoding/json decoded from a request or that were read from Firestore, both
// already valid UTF-8, so the difference is unreachable (see
// TestCloneKeepsInvalidUTF8Bytes).

// Clone returns a deep copy of the commands of v.
func (v *RolesCommand) Clone() *RolesCommand {
	if v == nil {
		return nil
	}
	return &RolesCommand{
		RolesOfItem: cloneRoleIDs(v.RolesOfItem),
		RolesToItem: cloneRoleIDs(v.RolesToItem),
	}
}

// Clone returns a deep copy of v.
func (v RelationshipItemRolesCommand) Clone() RelationshipItemRolesCommand {
	return RelationshipItemRolesCommand{
		ItemRef: v.ItemRef,
		Add:     v.Add.Clone(),
		Remove:  v.Remove.Clone(),
	}
}

// Clone returns a deep copy of v, or nil for nil.
//
// A value that reaches itself through SubPaths (invalid, but possible for an
// unvalidated graph) is copied with the same cycle, so Clone always terminates.
// A pointer shared by two places in an acyclic graph is copied once per place,
// as a JSON round trip would.
func (v *RelatedItem) Clone() *RelatedItem {
	return v.clone(nil)
}

func (v *RelatedItem) clone(inProgress map[*RelatedItem]*RelatedItem) *RelatedItem {
	if v == nil {
		return nil
	}
	if copied, ok := inProgress[v]; ok {
		return copied
	}
	c := &RelatedItem{
		Associated:  v.Associated,
		Note:        v.Note,
		RolesOfItem: cloneRoles(v.RolesOfItem),
		RolesToItem: cloneRoles(v.RolesToItem),
	}
	if len(v.SubPaths) > 0 {
		if inProgress == nil {
			inProgress = make(map[*RelatedItem]*RelatedItem)
		}
		inProgress[v] = c
		c.SubPaths = make(map[string]*RelatedItem, len(v.SubPaths))
		for path, child := range v.SubPaths {
			c.SubPaths[path] = child.clone(inProgress)
		}
		delete(inProgress, v)
	}
	return c
}

// Clone returns a deep copy of v.
func (v WithRelated) Clone() WithRelated {
	var c WithRelated
	if len(v.Related) > 0 {
		c.Related = make(RelatedModules, len(v.Related))
		for moduleID, collections := range v.Related {
			c.Related[moduleID] = cloneRelatedCollections(collections)
		}
	}
	return c
}

// Clone returns a deep copy of v.
func (v WithRelatedIDs) Clone() WithRelatedIDs {
	return WithRelatedIDs{RelatedIDs: cloneRoleIDs(v.RelatedIDs)}
}

// Clone returns a deep copy of v.
func (v WithRelatedAndIDs) Clone() WithRelatedAndIDs {
	return WithRelatedAndIDs{WithRelated: v.WithRelated.Clone(), WithRelatedIDs: v.WithRelatedIDs.Clone()}
}

func cloneRelatedCollections(collections RelatedCollections) RelatedCollections {
	if collections == nil {
		return nil
	}
	c := make(RelatedCollections, len(collections))
	for collectionID, items := range collections {
		if items == nil {
			c[collectionID] = nil
			continue
		}
		clonedItems := make(RelatedItems, len(items))
		for itemID, item := range items {
			clonedItems[itemID] = item.Clone()
		}
		c[collectionID] = clonedItems
	}
	return c
}

func cloneRoles(roles RelationshipRoles) RelationshipRoles {
	if len(roles) == 0 {
		return nil
	}
	c := make(RelationshipRoles, len(roles))
	for id, role := range roles {
		if role == nil {
			c[id] = nil
			continue
		}
		copied := *role
		c[id] = &copied
	}
	return c
}

func cloneRoleIDs(ids []RelationshipRoleID) []RelationshipRoleID {
	if len(ids) == 0 {
		return nil
	}
	return append(make([]RelationshipRoleID, 0, len(ids)), ids...)
}
