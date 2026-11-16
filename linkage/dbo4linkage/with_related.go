package dbo4linkage

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

type RelationshipRoleID = string

type RelationshipRole struct {
	with.CreatedField
}

func (v RelationshipRole) Validate() error {
	if v.Created.By != "" || v.Created.At != "" {
		return v.CreatedField.Validate()
	}
	return nil
}

type RelationshipRoles = map[RelationshipRoleID]*RelationshipRole

type RelatedItemKey struct {
	SpaceID coretypes.SpaceID `json:"spaceID" firestore:"spaceID"`
	ItemID  string            `json:"itemID" firestore:"itemID"`
}

// specscore: decisions/0002-reserved-extension-space-ids
// Ref serialization for the spaceless system namespace: omit the "@{spaceID}"
// suffix when there is no space. See sneat-specs Decision 0002:
// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
func (v RelatedItemKey) String() string {
	if v.SpaceID == "" {
		// System namespace (spaceless) reference: no "@{spaceID}" suffix.
		return v.ItemID
	}
	return fmt.Sprintf("%s@%s", v.ItemID, v.SpaceID)
}

// specscore: decisions/0002-reserved-extension-space-ids
// SpaceID is optional (empty ⇒ system namespace). See sneat-specs Decision 0002:
// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
func (v RelatedItemKey) Validate() error {
	// SpaceID is optional: an empty SpaceID denotes the spaceless system
	// namespace (record stored at /ext/{ext-id}/...). A non-empty SpaceID
	// denotes a space-bound record at /spaces/{space-id}/ext/{ext-id}/...
	if v.ItemID == "" {
		return validation.NewErrRecordIsMissingRequiredField("itemID")
	}
	return nil
}

func GetRelatedItemByRef(relatedModules RelatedModules, itemRef ItemRef, createIfMissing bool) *RelatedItem {
	relatedCollections := relatedModules[string(itemRef.ExtID)]
	if !createIfMissing && len(relatedCollections) == 0 {
		return nil
	}
	relatedItems := relatedCollections[itemRef.Collection]
	if !createIfMissing && len(relatedItems) == 0 {
		return nil
	}
	relatedItem, exists := relatedItems[itemRef.ItemID]
	if exists && relatedItem != nil {
		if itemRef.SubPath == "" {
			return relatedItem
		}
		child := relatedItem.SubPaths[itemRef.SubPath]
		if child == nil && createIfMissing {
			if relatedItem.SubPaths == nil {
				relatedItem.SubPaths = make(map[string]*RelatedItem)
			}
			child = NewRelatedItem()
			relatedItem.SubPaths[itemRef.SubPath] = child
		}
		return child
	}
	if createIfMissing {
		relatedItem = NewRelatedItem()
		if relatedItems == nil {
			relatedItems = make(RelatedItems, 1)
		}
		relatedItems[itemRef.ItemID] = relatedItem
		if relatedCollections == nil {
			relatedCollections = make(RelatedCollections, 1)
		}
		relatedCollections[itemRef.Collection] = relatedItems
		if relatedModules == nil {
			relatedModules = make(RelatedModules, 1)
		}
		relatedModules[string(itemRef.ExtID)] = relatedCollections
		if itemRef.SubPath != "" {
			child := NewRelatedItem()
			relatedItem.SubPaths = map[string]*RelatedItem{itemRef.SubPath: child}
			return child
		}
		return relatedItem
	}
	return nil
}

type RelatedItem struct {
	// Associated retains a typed, policy-authorized relationship independently
	// of permission roles. It grants no permission; explicit unlink removes it.
	Associated bool `json:"associated,omitempty" firestore:"associated,omitempty"`

	// SubPaths identifies independently related embedded entities by canonical stable selectors.
	// Children cannot contain further SubPaths: each key is relative to the physical document.
	SubPaths map[string]*RelatedItem `json:"subPaths,omitempty" firestore:"subPaths,omitempty"`

	//Keys []RelatedItemKey `json:"keys" firestore:"keys"` // TODO: document why we need multiple keys, provide a use case

	Note string `json:"note,omitempty" firestore:"note,omitempty"`

	// RolesOfItem - if related item is a child of the current record, then rolesOfItem = {"child": ...}
	RolesOfItem RelationshipRoles `json:"rolesOfItem,omitempty" firestore:"rolesOfItem,omitempty"`

	// RolesToItem - if related item is a child of the current contact, then rolesToItem = {"parent": ...}
	RolesToItem RelationshipRoles `json:"rolesToItem,omitempty" firestore:"rolesToItem,omitempty"`
}

func (v *RelatedItem) String() string {
	if v == nil {
		return "nil"
	}
	return fmt.Sprintf("RelatedItem{RolesOfItem=%+v, RolesToItem=%+v}", v.RolesOfItem, v.RolesToItem)
}

func NewRelatedItem() *RelatedItem {
	return new(RelatedItem)
}

func (v *RelatedItem) Validate() error {
	if v == nil {
		return fmt.Errorf("nil related item")
	}
	for path, child := range v.SubPaths {
		if path == "" {
			return fmt.Errorf("empty related subpath")
		}
		if _, err := coretypes.ParseItemSubPath(path); err != nil {
			return err
		}
		if child == nil || len(child.SubPaths) != 0 {
			return fmt.Errorf("invalid nested relationship at %q", path)
		}
		if err := child.Validate(); err != nil {
			return err
		}
	}
	if err := v.validateRelationships(v.RolesOfItem); err != nil {
		return validation.NewErrBadRecordFieldValue("rolesOfItem", err.Error())
	}
	if err := v.validateRelationships(v.RolesToItem); err != nil {
		return validation.NewErrBadRecordFieldValue("rolesToItem", err.Error())
	}
	return nil
}

func (*RelatedItem) validateRelationships(related RelationshipRoles) error {
	for relationshipID, relationshipDetails := range related {
		if strings.TrimSpace(relationshipID) == "" {
			return validation.NewValidationError("relationship key is empty string")
		}
		if relationshipDetails == nil {
			return fmt.Errorf("nil relationship role")
		}
		if err := relationshipDetails.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue(relationshipID, err.Error())
		}
	}
	return nil
}

// RelatedItems is the lowest level of the relationship definitions.
// Key: `{itemID}@{spaceID}`.
type RelatedItems = map[string]*RelatedItem

// RelatedCollections is the middle level of the relationship definitions.
// Key: `{collection}/{itemID}@{spaceID}`.
type RelatedCollections = map[string]RelatedItems

// RelatedModules is the top level of the relationship definitions.
// Keys: `{module}/{collection}/{itemID}@{spaceID}`.
type RelatedModules = map[string]RelatedCollections

const relatedField = "related"

var _ Relatable = (*WithRelatedAndIDs)(nil)

func (v *WithRelatedAndIDs) GetRelated() *WithRelatedAndIDs {
	return v
}

type WithRelated struct {
	// The Related field defines relationships of the current object to other objects.
	// Key `{module}/{collection}/{itemID}@{spaceID}`.
	Related RelatedModules `json:"related,omitempty" firestore:"related,omitempty"`
}

func (v *WithRelated) Validate() error {
	return v.ValidateRelated(nil)
}

// specscore: decisions/0002-reserved-extension-space-ids
// Recognise a spaceless storage key (/ext/{ext-id}/..., no space ancestor) as
// the system namespace instead of walking off the top of the key. See
// sneat-specs Decision 0002:
// https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0002-reserved-extension-space-ids.md
func (v *WithRelated) ValidateWithKey(key *record.Key) error {
	// A record lives either at:
	//   /spaces/{space-id}/ext/{ext-id}/{collection}/{item-id}[/...]  (space-bound)
	// or, for the spaceless system namespace, at:
	//   /ext/{ext-id}/{collection}/{item-id}[/...]                    (system)
	// Walk up the key to find the "ext" segment. If it has a parent then that
	// parent is the space key; otherwise the "ext" segment is at the root and
	// the record belongs to the spaceless system namespace (empty spaceID).
	var spaceID coretypes.SpaceID
	for k := key.Parent(); k != nil; k = k.Parent() {
		if k.Collection() == "ext" {
			if spaceKey := k.Parent(); spaceKey != nil {
				spaceID = coretypes.SpaceID(spaceKey.ID.(string))
			}
			break
		}
	}
	return v.validateWithSpaceID(spaceID)
}

func (v *WithRelated) validateWithSpaceID(spaceID coretypes.SpaceID) error {
	for moduleID, relatedCollections := range v.Related {
		for collectionID, relatedItems := range relatedCollections {
			for relatedItemID := range relatedItems {
				if i := strings.Index(relatedItemID, "@"); i > 0 && relatedItemID[i+1:] == string(spaceID) {
					return validation.NewErrBadRecordFieldValue(fmt.Sprintf("related.%s.%s.%s", moduleID, collectionID, relatedItemID), "has an itemID with spaceID")
				}
			}
		}
	}
	return nil
}

// RemoveRelatedItem removes all relationships to a given item
// TODO(help-wanted): needs 100% code coverage by tests
func (v *WithRelated) RemoveRelatedItem(ref ItemRef) (updates []update.Update) {
	if parent := GetRelatedItemByRef(v.Related, documentRef(ref), false); parent != nil {
		if ref.SubPath != "" {
			if parent.SubPaths[ref.SubPath] == nil {
				return nil
			}
			delete(parent.SubPaths, ref.SubPath)
			if len(parent.SubPaths) != 0 || len(parent.RolesOfItem) != 0 || len(parent.RolesToItem) != 0 || parent.Note != "" {
				return relatedParentUpdate(ref, parent)
			}
			ref.SubPath = ""
		} else if len(parent.SubPaths) != 0 {
			parent.RolesOfItem, parent.RolesToItem, parent.Note = nil, nil, ""
			return relatedParentUpdate(ref, parent)
		}
	}
	relatedCollections := v.Related[string(ref.ExtID)]
	if relatedCollections == nil {
		return
	}
	relatedItems := relatedCollections[ref.Collection]
	deletePath := []string{
		relatedField,
		string(ref.ExtID),
		ref.Collection,
		ref.ItemID,
	}
	if len(relatedItems) == 0 {
		return
	}
	if _, ok := relatedItems[ref.ItemID]; ok {
		delete(relatedItems, ref.ItemID)
		if len(relatedItems) == 0 {
			delete(relatedCollections, ref.Collection)
			deletePath = deletePath[:len(deletePath)-1]
			if len(relatedCollections) == 0 {
				delete(v.Related, string(ref.ExtID))
				deletePath = deletePath[:len(deletePath)-1]
				if len(v.Related) == 0 {
					v.Related = nil
					deletePath = []string{relatedField}
				}
			}
		}
		return []update.Update{
			update.ByFieldPath(deletePath, update.DeleteField),
		}
	}
	return
}

func (v *WithRelated) ValidateRelated(validateID func(itemKey ItemRef) error) error {
	for extID, relatedCollections := range v.Related {
		if extID == "" {
			return validation.NewErrBadRecordFieldValue(relatedField, "has an empty extID")
		}
		for collectionID, relatedItems := range relatedCollections {
			if collectionID == "" {
				return validation.NewErrBadRecordFieldValue(
					fmt.Sprintf("%s.%s", relatedField, extID),
					"has an empty collection key",
				)
			}
			for itemID, relatedItem := range relatedItems {
				switch itemID {
				case "":
					return validation.NewErrBadRecordFieldValue(
						fmt.Sprintf("%s.%s.%s", relatedField, extID, collectionID),
						"has an empty item key")
				case "itemID":
					return validation.NewErrBadRecordFieldValue(
						fmt.Sprintf("%s.%s.%s", relatedField, extID, collectionID),
						"item key should not be 'itemID'")
				}
				if err := relatedItem.Validate(); err != nil {
					return validation.NewErrBadRecordFieldValue(
						fmt.Sprintf("%s.%s.%s.%s", relatedField, extID, collectionID, itemID),
						err.Error())
				}
				if validateID != nil {
					for path := range relatedItem.SubPaths {
						if err := validateID(ItemRef{ExtID: coretypes.ExtID(extID), Collection: collectionID, ItemID: itemID, SubPath: path}); err != nil {
							return err
						}
					}
					if err := validateID(ItemRef{
						ExtID:      coretypes.ExtID(extID),
						Collection: collectionID,
						ItemID:     itemID,
					}); err != nil {
						return fmt.Errorf("validateID(%s) returned error: %w", itemID, err)
					}
				}
			}
		}
	}
	return nil
}

func (v *WithRelated) removeRolesFromRelatedItem(itemRef ItemRef, remove RolesCommand) (updates []update.Update) {
	return v.removeRolesFromRelatedItemWithOppositeRoles(itemRef, remove, true)
}

func (v *WithRelated) removeRolesFromRelatedItemWithOppositeRoles(itemRef ItemRef, remove RolesCommand, includeOppositeRoles bool) (updates []update.Update) {
	if len(remove.RolesOfItem) == 0 && len(remove.RolesToItem) == 0 {
		return
	}
	relatedCollections := v.Related[string(itemRef.ExtID)]
	if relatedCollections == nil {
		return
	}
	relatedItems := relatedCollections[itemRef.Collection]
	if relatedItems == nil {
		return
	}
	relatedItem := relatedItems[itemRef.ItemID]
	if relatedItem == nil {
		return
	}

	if includeOppositeRoles {
		for _, role := range remove.RolesOfItem {
			if oppositeRole := GetOppositeRole(role); oppositeRole != "" {
				if !slices.Contains(remove.RolesToItem, oppositeRole) {
					remove.RolesToItem = append(remove.RolesToItem, oppositeRole)
				}
			}
		}
		for _, role := range remove.RolesToItem {
			if oppositeRole := GetOppositeRole(role); oppositeRole != "" {
				if !slices.Contains(remove.RolesOfItem, oppositeRole) {
					remove.RolesOfItem = append(remove.RolesOfItem, oppositeRole)
				}
			}
		}
	}

	// A stored empty or blank key (written before sneat-co/backstage#709)
	// cannot be named in a field path (an empty component panics in dal-go),
	// so its removal rewrites the whole related item instead.
	var rewriteItem bool
	removeRoles := func(field string, roles RelationshipRoles, rolesToRemove []RelationshipRoleID) (updates []update.Update) {
		for _, role := range rolesToRemove {
			if _, stored := roles[role]; stored && strings.TrimSpace(role) == "" {
				delete(roles, role)
				rewriteItem = true
			} else if roles[role] != nil {
				delete(roles, role)
				updates = append(updates, update.ByFieldPath([]string{
					relatedField,
					string(itemRef.ExtID),
					itemRef.Collection,
					itemRef.ItemID,
					field,
					role,
				}, update.DeleteField))
			}
		}
		return
	}

	if len(relatedItem.RolesOfItem) > 0 || len(relatedItem.RolesToItem) > 0 {
		itemUpdates := removeRoles("rolesOfItem", relatedItem.RolesOfItem, remove.RolesOfItem)
		itemUpdates = append(itemUpdates, removeRoles("rolesToItem", relatedItem.RolesToItem, remove.RolesToItem)...)
		if len(relatedItem.RolesOfItem) == 0 && len(relatedItem.RolesToItem) == 0 && !relatedItem.Associated {
			updates = append(updates, v.RemoveRelatedItem(itemRef)...)
		} else if rewriteItem {
			updates = append(updates, relatedParentUpdate(itemRef, relatedItem)...)
		} else {
			updates = append(updates, itemUpdates...)
		}
	}
	return
}

func (v *WithRelated) addRolesToRelatedItem(itemRef ItemRef, add RolesCommand, userID string, now time.Time, includeOppositeRoles bool) (updates []update.Update) {
	if v.Related == nil {
		v.Related = make(RelatedModules, 1)
	}
	if includeOppositeRoles {
		addOppositeRoles := func(roles []RelationshipRoleID, oppositeRoles []RelationshipRoleID) []RelationshipRoleID {
			for _, roleOfItem := range roles {
				if oppositeRole := GetOppositeRole(roleOfItem); oppositeRole != "" && !slices.Contains(add.RolesToItem, oppositeRole) {
					oppositeRoles = append(oppositeRoles, oppositeRole)
				}
			}
			return oppositeRoles
		}
		add.RolesToItem = addOppositeRoles(add.RolesOfItem, add.RolesToItem)
		add.RolesOfItem = addOppositeRoles(add.RolesToItem, add.RolesOfItem)
	}

	relatedCollections := v.Related[string(itemRef.ExtID)]
	if relatedCollections == nil {
		relatedCollections = make(RelatedCollections, 1)
		v.Related[string(itemRef.ExtID)] = relatedCollections
	}

	relatedItems := relatedCollections[itemRef.Collection]
	if relatedItems == nil {
		relatedItems = make(RelatedItems, 1)
		relatedCollections[itemRef.Collection] = relatedItems
	}

	var relatedItemChanged bool
	relatedItem := relatedItems[itemRef.ItemID]
	if relatedItem == nil {
		relatedItem = NewRelatedItem()
		relatedItems[itemRef.ItemID] = relatedItem
		relatedItemChanged = true
	}

	addRelationship := func(field string, relationshipIDs []RelationshipRoleID, relationships RelationshipRoles) RelationshipRoles {
		if len(relationshipIDs) == 0 {
			return relationships
		}
		if relationships == nil {
			relationships = make(RelationshipRoles, len(relationshipIDs))
		}
		for _, relationshipID := range relationshipIDs {
			if relationship := relationships[relationshipID]; relationship == nil {
				relationship = &RelationshipRole{
					CreatedField: with.CreatedField{
						Created: with.Created{
							By: userID,
							At: now.Format(time.RFC3339),
						},
					},
				}
				relationships[relationshipID] = relationship
				relatedItemChanged = true
			}
		}
		return relationships
	}
	relatedItem.RolesOfItem = addRelationship("rolesOfItem", add.RolesOfItem, relatedItem.RolesOfItem)
	relatedItem.RolesToItem = addRelationship("rolesToItem", add.RolesToItem, relatedItem.RolesToItem)

	if relatedItemChanged {
		updates = append(updates, update.ByFieldPath(
			[]string{relatedField, string(itemRef.ExtID), itemRef.Collection, itemRef.ItemID},
			relatedItem,
		))
	}
	return
}

func (v *WithRelated) ProcessRelatedCommand(
	now time.Time,
	userID string,
	command RelationshipItemRolesCommand,
) (
	updates []update.Update, err error,
) {
	return v.processRelatedCommand(now, userID, command, true)
}

// ProcessDirectedRelatedCommand applies exactly the supplied roles. Unlike
// ProcessRelatedCommand, it never expands roles through GetOppositeRole. It is
// for callers that already persist both endpoints of a directed graph edge.
func (v *WithRelated) ProcessDirectedRelatedCommand(
	now time.Time,
	userID string,
	command RelationshipItemRolesCommand,
) (
	updates []update.Update, err error,
) {
	return v.processRelatedCommand(now, userID, command, false)
}

func (v *WithRelated) processRelatedCommand(
	now time.Time,
	userID string,
	command RelationshipItemRolesCommand,
	includeOppositeRoles bool,
) (
	updates []update.Update, err error,
) {
	if err = command.Validate(); err != nil {
		return nil, err
	}
	return v.applyRelatedCommand(now, userID, command, includeOppositeRoles), nil
}

// applyRelatedCommand applies a command that the caller has ALREADY validated.
// It cannot fail, and it is deliberately unexported so no package can mutate a
// graph with an unvalidated command.
func (v *WithRelated) applyRelatedCommand(
	now time.Time,
	userID string,
	command RelationshipItemRolesCommand,
	includeOppositeRoles bool,
) (updates []update.Update) {
	if command.ItemRef.SubPath != "" {
		return v.applySubPathCommand(now, userID, command, includeOppositeRoles)
	}
	if command.Remove != nil {
		updates = append(updates, v.removeRolesFromRelatedItemWithOppositeRoles(command.ItemRef, *command.Remove, includeOppositeRoles)...)
	}

	if command.Add != nil {
		updates = append(updates, v.addRolesToRelatedItem(command.ItemRef, *command.Add, userID, now, includeOppositeRoles)...)
	}

	return updates
}

//func (v *WithRelated) SetRelationshipToItem(
//	userID string,
//	command RelationshipItemRolesCommand,
//	now time.Time,
//) (updates []update.Update, err error) {
//	if err = command.Validate(); err != nil {
//		return nil, fmt.Errorf("failed to validate command: %w", err)
//	}
//
//	//var alreadyHasRelatedAs bool
//
//	changed := false
//
//	if v.Related == nil {
//		v.Related = make(RelatedModules, 1)
//	}
//	relatedByCollectionID := v.Related[command.ExtID]
//	if relatedByCollectionID == nil {
//		relatedByCollectionID = make(RelatedCollections, 1)
//		v.Related[command.ExtID] = relatedByCollectionID
//	}
//	relatedItems := relatedByCollectionID[const4contactus.ContactsCollection]
//	//if relatedItems == nil {
//	//	relatedItems = make([]*RelatedItem, 0, 1)
//	//	relatedByCollectionID[const4contactus.ContactsCollection] = relatedItems
//	//}
//	relatedItemKey := RelatedItemKey{SpaceID: command.SpaceID, ItemID: command.ItemID}
//	relatedItem := GetRelatedItemByKey(relatedItems, relatedItemKey)
//	if relatedItem == nil {
//		relatedItem = NewRelatedItem(relatedItemKey)
//		relatedItems = append(relatedItems, relatedItem)
//		relatedByCollectionID[const4contactus.ContactsCollection] = relatedItems
//		changed = true
//	}
//
//	//addIfNeeded := func(f string, itemRelationships RelationshipRoles, linkRelationshipIDs []RelationshipRoleID) {
//	//	field := func() string {
//	//		return fmt.Sprintf("%s.%s.%s", relatedField, command.ContactID(), f)
//	//	}
//	//	for _, linkRelationshipID := range linkRelationshipIDs {
//	//		itemRelationship := itemRelationships[linkRelationshipID]
//	//		if itemRelationship == nil {
//	//			itemRelationships[linkRelationshipID] = &RelationshipRole{
//	//				CreatedField: with.CreatedField{
//	//					Created: with.Created{
//	//						By: userID,
//	//						At: now.Format(time.DateOnly),
//	//					},
//	//				},
//	//			}
//	//			alreadyHasRelatedAs = true
//	//		}
//	//	}
//	//}
//	//addIfNeeded("rolesOfItem", relatedItem.RolesOfItem, command.RolesOfItem)
//	//addIfNeeded("rolesToItem", relatedItem.RolesToItem, command.RolesToItem)
//
//	var relationshipUpdate []update.Update
//	if relationshipUpdate, err = v.AddRelationshipAndID(userID, command, now); err != nil {
//		return updates, err
//	}
//	updates = append(updates, relationshipUpdate...)
//
//	return updates, err
//}
