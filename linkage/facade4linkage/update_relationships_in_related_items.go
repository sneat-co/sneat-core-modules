package facade4linkage

import (
	"fmt"
	"time"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// UpdateRelationshipsInRelatedItems TODO: This should be a generic function in the linkage module
func UpdateRelationshipsInRelatedItems(
	now time.Time,
	userID string,
	spaceID coretypes.SpaceID,
	dbo *dbo4linkage.WithRelatedAndIDs,
	related dbo4linkage.RelatedModules,
) (err error) {
	// TODO: either use the parameters or remove them or document why not using but needs keeping
	//_, _ = ctx, tx

	if len(related) == 0 {
		return nil // nothing to do
	}

	for moduleID, relatedCollections := range related {
		for collection, relatedItems := range relatedCollections {
			for itemID, relatedItem := range relatedItems {
				parentRef := dbo4linkage.ItemRef{
					ExtID:      coretypes.ExtID(moduleID),
					Collection: collection,
					ItemID:     itemID,
				}
				if relatedItem == nil {
					return fmt.Errorf("nil related item at %s/%s/%s", moduleID, collection, itemID)
				}
				if len(relatedItem.RolesOfItem) > 0 || len(relatedItem.RolesToItem) > 0 {
					if err = addEnumeratedRelationship(now, userID, spaceID, dbo, parentRef, relatedItem); err != nil {
						return err
					}
				}
				for subPath, child := range relatedItem.SubPaths {
					if child == nil {
						return fmt.Errorf("nil related subpath at %s/%s/%s%s", moduleID, collection, itemID, subPath)
					}
					childRef := parentRef
					childRef.SubPath = subPath
					if err = addEnumeratedRelationship(now, userID, spaceID, dbo, childRef, child); err != nil {
						return err
					}
				}
			}
		}
	}
	dbo4linkage.UpdateRelatedIDs(spaceID, &dbo.WithRelated, &dbo.WithRelatedIDs)
	return nil
}

func addEnumeratedRelationship(now time.Time, userID string, spaceID coretypes.SpaceID, dbo *dbo4linkage.WithRelatedAndIDs, itemRef dbo4linkage.ItemRef, relatedItem *dbo4linkage.RelatedItem) error {
	command := dbo4linkage.RelationshipItemRolesCommand{ItemRef: itemRef}
	if len(relatedItem.RolesOfItem) > 0 || len(relatedItem.RolesToItem) > 0 {
		command.Add = &dbo4linkage.RolesCommand{}
	}
	for roleID := range relatedItem.RolesOfItem {
		command.Add.RolesOfItem = append(command.Add.RolesOfItem, roleID)
	}
	for roleID := range relatedItem.RolesToItem {
		command.Add.RolesToItem = append(command.Add.RolesToItem, roleID)
	}
	if command.Add == nil {
		return nil
	}
	_, err := dbo.AddRelationshipAndID(now, userID, spaceID, command)
	return err
}
