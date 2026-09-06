package dbo4linkage

import (
	"github.com/dal-go/record/update"
	"time"
)

func documentRef(ref ItemRef) ItemRef { ref.SubPath = ""; return ref }

func relatedParentUpdate(ref ItemRef, parent *RelatedItem) []update.Update {
	return []update.Update{update.ByFieldPath([]string{relatedField, string(ref.ExtID), ref.Collection, ref.ItemID}, parent)}
}

// processSubPathCommand reuses the ordinary role semantics against the selected
// embedded relationship, then stages the containing relationship entry atomically.
// It never treats a missing embedded relationship as the containing document.
func (v *WithRelated) processSubPathCommand(now time.Time, userID string, command RelationshipItemRolesCommand, opposite bool) ([]update.Update, error) {
	ref := command.ItemRef
	docRef := documentRef(ref)
	child := GetRelatedItemByRef(v.Related, ref, false)
	temporary := WithRelated{Related: RelatedModules{string(ref.ExtID): RelatedCollections{ref.Collection: RelatedItems{}}}}
	if child != nil {
		temporary.Related[string(ref.ExtID)][ref.Collection][ref.ItemID] = child
	}
	command.ItemRef = docRef
	changes, err := temporary.processRelatedCommand(now, userID, command, opposite)
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	child = GetRelatedItemByRef(temporary.Related, docRef, false)
	if child == nil {
		return v.RemoveRelatedItem(ref), nil
	}
	if v.Related == nil {
		v.Related = make(RelatedModules)
	}
	parent := GetRelatedItemByRef(v.Related, docRef, true)
	if parent.SubPaths == nil {
		parent.SubPaths = make(map[string]*RelatedItem)
	}
	parent.SubPaths[ref.SubPath] = child
	return relatedParentUpdate(ref, parent), nil
}
