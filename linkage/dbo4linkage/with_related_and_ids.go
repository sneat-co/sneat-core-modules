package dbo4linkage

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

const NoRelatedID = "-"
const AnyRelatedID = "*"

// WithRelatedAndIDs defines relationships of the current contact record to other contacts.
type WithRelatedAndIDs struct {
	WithRelated
	WithRelatedIDs

	//	Example of related field as a JSON and relevant relatedIDs field:
	/*
	   DebtusSpaceContactEntry(id="child1") {
	   	relatedIDs: ["space1:parent1:contactus:contacts:parent"],
	   	related: {
	   		"space1": { // SpaceID ContactID
	   			"contactus": { // ExtID ContactID
	   				"contacts": { // Collection
	   					"parent1": { // Item ContactID
	   						relatedAs: {
	   							"parent": {} // RelationshipRole ContactID
	   						}
	   						relatesAs: {
	   							"child": {} // RelationshipRole ContactID
	   						},
	   					},
	   				}
	   			},
	   		},
	   	}
	   }
	*/
}

func (v *WithRelatedAndIDs) RelatedAndIDs() *WithRelatedAndIDs {
	return v
}

type WithRelatedIDs struct {
	// RelatedIDs holds identifiers of related records - needed for indexed search.
	RelatedIDs []string `json:"relatedIDs,omitempty" firestore:"relatedIDs,omitempty"`
}

func (v *WithRelatedIDs) Validate() error {
	for i, relatedID := range v.RelatedIDs {
		s := strings.TrimSpace(relatedID)
		if s == "" {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "empty contact ContactID")
		}
		if s != relatedID {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "has leading or trailing spaces")
		}
	}
	return nil
}

func ValidateRelatedAndRelatedIDs(withRelated WithRelated, relatedIDs []string) (err error) {
	if err := withRelated.ValidateRelated(func(itemKey ItemRef) error {
		// needs space ID to verify this
		//if id := itemKey.ID(); !slices.Contains(relatedIDs, id) {
		//	return validation.NewErrBadRecordFieldValue("relatedIDs",
		//		fmt.Sprintf(`does not have relevant value in 'relatedIDs' field: relatedID="%s", relatedIDs=[%s]`, id, strings.Join(relatedIDs, ",")))
		//}
		//if id := ItemRefExtensionCollectionID(itemKey); !slices.Contains(relatedIDs, id) {
		//	return validation.NewErrBadRecordFieldValue("relatedIDs",
		//		fmt.Sprintf(`does not have relevant value in 'relatedIDs' field: relatedID="%s", relatedIDs=[%s]`, id, strings.Join(relatedIDs, ",")))
		//}
		//if id := ItemRefExtensionID(itemKey); !slices.Contains(relatedIDs, id) {
		//	return validation.NewErrBadRecordFieldValue("relatedIDs",
		//		fmt.Sprintf(`does not have relevant value in 'relatedIDs' field: relatedID="%s", relatedIDs=[%s]`, id, strings.Join(relatedIDs, ",")))
		//}
		return nil
	}); err != nil {
		return err
	}
	if len(withRelated.Related) == 0 && len(relatedIDs) == 0 {
		return validation.NewErrBadRecordFieldValue("relatedIDs", "record without related items should have relatedIDs=['-']")
	}
	if len(withRelated.Related) > 0 && len(relatedIDs) == 0 {
		return validation.NewErrRecordIsMissingRequiredField("relatedIDs")
	}
	if relatedIDs[0] != AnyRelatedID && relatedIDs[0] != NoRelatedID {
		return validation.NewErrBadRecordFieldValue("relatedIDs[0]", fmt.Sprintf("first value of relatedIDs should be either '%s' or '%s'", AnyRelatedID, NoRelatedID))
	}
	for i, relatedID := range relatedIDs[1:] { // The first item is always either "*" or "-"
		if strings.TrimSpace(relatedID) == "" {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "empty string value")
		}
		if strings.HasSuffix(relatedID, "."+AnyRelatedID) {
			// TODO: Validate search index values
			continue
		}
		var relatedIDValues url.Values
		if relatedIDValues, err = url.ParseQuery(relatedID); err != nil {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i),
				fmt.Sprintf("failed to parse relatedID '%s': %s", relatedID, err.Error()))
		}

		switch len(relatedIDValues) {
		case 1:
			if relatedID != "*" {
				parts := strings.Split(relatedID, "=")
				if len(parts) != 2 {
					return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "should be in format '{key}={value}', got: "+relatedID)
				}
				switch parts[0] {
				case "m", "s": // ExtID or space
					if err := with.ValidateRecordID(parts[1]); err != nil {
						return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), err.Error())
					}
				default:
					return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "single key should start with 'm=' or 's=', got: "+relatedID)
				}
			}
		case 3: // "m={module}&c={collection}&s={space}"
			params := strings.Split(relatedID, "&")
			if !strings.HasPrefix(params[0], "m=") {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "1st part of a 3 part ID should start with 'm=', got: "+params[0])
			}
			if !strings.HasPrefix(params[1], "c=") {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "2nd part of a 3 part ID should start with 'c=', got: "+params[0])
			}
			if !strings.HasPrefix(params[2], "s=") {
				return validation.NewErrBadRecordFieldValue(fmt.Sprintf("relatedIDs[%d]", i), "3d part of a 3 part ID should start with 's=', got: "+params[0])
			}
		case 4, 5: // "m={module}&c={collection}&s={space}&i=item"
			relatedRef, err := NewItemRefFromQueryString(relatedIDValues)
			if err != nil {
				return err
			}

			if len(relatedIDValues) == 5 && relatedRef.SubPath == "" {
				return fmt.Errorf("missing subpath in related index")
			}
			if relatedRef.SubPath != "" {
				candidate := relatedRef
				if GetRelatedItemByRef(withRelated.Related, candidate, false) == nil {
					candidate.ItemID = candidate.DocID()
					if GetRelatedItemByRef(withRelated.Related, candidate, false) == nil {
						return fmt.Errorf("related index selects missing subpath %q", relatedRef.SubPath)
					}
				}
			}

			relatedCollections := withRelated.Related[string(relatedRef.ExtID)]
			if relatedCollections == nil {
				return validation.NewErrBadRecordFieldValue(
					fmt.Sprintf("relatedIDs[%d]", i),
					fmt.Sprintf("field 'related[%s]' does not have module value", relatedRef.ExtID))
			}
			relatedItems := relatedCollections[relatedRef.Collection]
			if relatedItems == nil {
				return validation.NewErrBadRecordFieldValue(
					fmt.Sprintf("relatedIDs[%d]", i),
					fmt.Sprintf("field 'related[%s][%s]' does not have collection value", relatedRef.ExtID, relatedRef.Collection))
			}

			if _, ok := relatedItems[relatedRef.ItemID]; !ok {
				// Strip the optional "@{spaceID}" suffix to recover the bare
				// itemID. Absence of "@" means the system namespace (no space).
				itemID := relatedRef.ItemID
				if sep := strings.Index(itemID, SpaceItemIDSeparator); sep >= 0 {
					itemID = itemID[:sep]
				}
				if _, ok = relatedItems[itemID]; !ok {
					return validation.NewErrBadRecordFieldValue(
						fmt.Sprintf("relatedIDs[%d]", i),
						fmt.Sprintf("field 'related[%s][%s]' does not have values for either '%s' or '%s'",
							relatedRef.ExtID, relatedRef.Collection, relatedRef.ItemID, itemID))
				}
			}
		}
	}
	return nil
}

// Validate returns error if not valid
func (v *WithRelatedAndIDs) Validate() error {
	if v == nil {
		return nil
	}
	if err := v.WithRelatedIDs.Validate(); err != nil {
		return err
	}
	return ValidateRelatedAndRelatedIDs(v.WithRelated, v.RelatedIDs)
}

/*func (v *WithRelatedAndIDs) AddRelationshipsAndIDs(
	itemRef ItemRef,
	rolesOfItem RelationshipRoles,
	rolesToItem RelationshipRoles, // TODO: needs implementation
) (
	updates []update.Update, err error,
) {
	var command RelationshipItemRolesCommand
	if len(rolesOfItem) > 0 || len(rolesToItem) > 0 {
		if command.Add == nil {
			command.Add = new(RolesCommand)
		}
	}
	for roleOfItem := range rolesOfItem {
		command.Add.RolesOfItem = append(command.Add.RolesOfItem, roleOfItem)
	}
	for roleToItem := range rolesToItem {
		command.Add.RolesToItem = append(command.Add.RolesToItem, roleToItem)
	}
	return v.AddRelationshipAndID(itemRef, command)
	//return nil, errors.New("not implemented yet - AddRelationshipsAndIDs")
}*/

func UpdateRelatedIDs(
	spaceID coretypes.SpaceID,
	//withRelatedAndIDs *WithRelatedAndIDs, // can't use WithRelatedAndIDs as HappeningBrief has only Related
	withRelated *WithRelated,
	withRelatedIDs *WithRelatedIDs,
) (updates []update.Update) {
	searchIndex := []string{AnyRelatedID}
	var spaceIDs []string
	//var moduleCollectionSpaces []string
	currentRelatedIDs := withRelatedIDs.RelatedIDs[:]
	for moduleID, relatedCollections := range withRelated.Related {
		//searchIndex = append(searchIndex, "m="+string(moduleID))
		for collectionID, relatedItems := range relatedCollections {
			//searchIndex = append(searchIndex, fmt.Sprintf("m=%s&c=%s", moduleID, collectionID))
			for itemID, relatedItem := range relatedItems {
				var itemSpaceID string
				if i := strings.Index(itemID, SpaceItemIDSeparator); i > 0 {
					itemSpaceID = itemID[i+1:]
					itemID = itemID[:i]
				} else {
					itemSpaceID = string(spaceID)
				}
				v := fmt.Sprintf("m=%s&c=%s&s=%s&i=%s", moduleID, collectionID, itemSpaceID, itemID)
				searchIndex = append(searchIndex, v)
				if relatedItem != nil {
					for path := range relatedItem.SubPaths {
						searchIndex = append(searchIndex, "p="+url.QueryEscape(path)+"&m="+url.QueryEscape(moduleID)+"&c="+url.QueryEscape(collectionID)+"&s="+url.QueryEscape(itemSpaceID)+"&i="+url.QueryEscape(itemID))
					}
				}
				if itemSpaceID != string(spaceID) && !slices.Contains(spaceIDs, itemSpaceID) {
					searchIndex = append(searchIndex, fmt.Sprintf("s=%s", itemSpaceID))
					spaceIDs = append(spaceIDs, itemSpaceID)
				}
				//v = fmt.Sprintf("m=%s&c=%s&s=%s", moduleID, collectionID, itemSpaceID)
				//if itemSpaceID != string(spaceID) && !slices.Contains(moduleCollectionSpaces, v) {
				//	searchIndex = append(searchIndex, v)
				//	moduleCollectionSpaces = append(moduleCollectionSpaces, v)
				//}
			}
		}
	}
	if len(searchIndex) > 1 {
		withRelatedIDs.RelatedIDs = searchIndex
		slices.Sort(withRelatedIDs.RelatedIDs)
	} else if len(withRelatedIDs.RelatedIDs) != 1 || withRelatedIDs.RelatedIDs[0] != NoRelatedID {
		withRelatedIDs.RelatedIDs = []string{NoRelatedID}
	}
	if !slices.Equal(currentRelatedIDs, withRelatedIDs.RelatedIDs) {
		updates = append(updates, update.ByFieldName("relatedIDs", withRelatedIDs.RelatedIDs))
	}
	return
}

func (v *WithRelatedAndIDs) AddRelationshipAndID(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	command RelationshipItemRolesCommand,
) (
	updates []update.Update, err error,
) {
	updates, err = v.ProcessRelatedCommand(now, userID, command)
	updates = append(updates, UpdateRelatedIDs(spaceID, &v.WithRelated, &v.WithRelatedIDs)...)
	return
}

// ReverseRelationshipCommand returns the command that records the same edge on
// the other endpoint: ItemRef becomes sourceRef and every role list is swapped.
func ReverseRelationshipCommand(sourceRef ItemRef, command RelationshipItemRolesCommand) RelationshipItemRolesCommand {
	reversed := RelationshipItemRolesCommand{ItemRef: sourceRef}
	if command.Add != nil {
		reversed.Add = &RolesCommand{RolesOfItem: command.Add.RolesToItem, RolesToItem: command.Add.RolesOfItem}
	}
	if command.Remove != nil {
		reversed.Remove = &RolesCommand{RolesOfItem: command.Remove.RolesToItem, RolesToItem: command.Remove.RolesOfItem}
	}
	return reversed
}

// AddReciprocalRelationshipAndID validates command (and sourceRef, the item
// that owns v) ONCE, then applies command to v and its reverse to target. The
// reverse of a valid command is valid (see TestReverseCommandValidity), so
// only the single validation can fail and nothing is applied when it does.
func (v *WithRelatedAndIDs) AddReciprocalRelationshipAndID(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	sourceRef ItemRef,
	target *WithRelatedAndIDs,
	command RelationshipItemRolesCommand,
) (
	updates, targetUpdates []update.Update, err error,
) {
	if err = command.Validate(); err != nil {
		return nil, nil, err
	}
	if err = sourceRef.Validate(); err != nil {
		return nil, nil, validation.NewErrBadRequestFieldValue("sourceRef", err.Error())
	}
	updates = v.applyRelationshipAndID(now, userID, spaceID, command)
	targetUpdates = target.applyRelationshipAndID(now, userID, spaceID, ReverseRelationshipCommand(sourceRef, command))
	return updates, targetUpdates, nil
}

func (v *WithRelatedAndIDs) applyRelationshipAndID(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	command RelationshipItemRolesCommand,
) []update.Update {
	updates := v.applyRelatedCommand(now, userID, command, true)
	return append(updates, UpdateRelatedIDs(spaceID, &v.WithRelated, &v.WithRelatedIDs)...)
}

// ApplyDirectedRelationshipAndID applies exactly the supplied directed roles
// and refreshes relatedIDs. It intentionally does not infer role opposites:
// callers that need both directions must persist each endpoint themselves.
func (v *WithRelatedAndIDs) ApplyDirectedRelationshipAndID(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	command RelationshipItemRolesCommand,
) (
	updates []update.Update, err error,
) {
	updates, err = v.ProcessDirectedRelatedCommand(now, userID, command)
	updates = append(updates, UpdateRelatedIDs(spaceID, &v.WithRelated, &v.WithRelatedIDs)...)
	return
}

func AddRelationshipAndID(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	//withRelatedAndIDs *WithRelatedAndIDs // can't use WithRelatedAndIDs as HappeningBrief has only Related
	withRelated *WithRelated,
	withRelatedIDs *WithRelatedIDs,
	command RelationshipItemRolesCommand,
) (updates []update.Update, err error) {
	updates, err = withRelated.ProcessRelatedCommand(now, userID, command)
	updates = append(updates, UpdateRelatedIDs(spaceID, withRelated, withRelatedIDs)...)
	return
}

func RemoveRelatedAndID(
	spaceID coretypes.SpaceID,
	//withRelatedAndIDs *WithRelatedAndIDs // can't use WithRelatedAndIDs as HappeningBrief has only Related
	withRelated *WithRelated,
	withRelatedIDs *WithRelatedIDs,
	ref ItemRef,
) (updates []update.Update) {
	updates = withRelated.RemoveRelatedItem(ref)
	updates = append(updates, UpdateRelatedIDs(spaceID, withRelated, withRelatedIDs)...)
	return updates
}

const (
	RelationshipRoleSpouse    = "spouse"
	RelationshipRoleParent    = "parent"
	RelationshipRoleChild     = "child"
	RelationshipRoleCousin    = "cousin"
	RelationshipRoleSibling   = "sibling"
	RelationshipRolePartner   = "partner"
	RelationshipRoleSpacemate = "space-mate"
)

const (
	RelationshipRoleManager      = "manager"
	RelationshipRoleDirectReport = "direct_report"
)

// Should provide a way for modules to register opposite roles?
var oppositeRoles = map[RelationshipRoleID]RelationshipRoleID{
	RelationshipRoleSpouse:       RelationshipRoleSpouse,
	RelationshipRoleParent:       RelationshipRoleChild,
	RelationshipRoleChild:        RelationshipRoleParent,
	RelationshipRoleManager:      RelationshipRoleDirectReport,
	RelationshipRoleDirectReport: RelationshipRoleManager,
}

// GetOppositeRole returns relationship ContactID for the opposite direction
func GetOppositeRole(relationshipRoleID RelationshipRoleID) RelationshipRoleID {
	if relationshipRoleID == "" {
		return ""
	}
	return oppositeRoles[relationshipRoleID]
}
