package facade4linkage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/const4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// spaceRelationshipRoles are the space↔space relationship roles that
// CreateSpaceFriendshipTx is allowed to write. All of them are symmetric
// (each role is its own opposite - see dbo4linkage.GetOppositeRole),
// so the reciprocal direction is auto-added on both sides of the edge.
var spaceRelationshipRoles = []dbo4linkage.RelationshipRoleID{
	dbo4linkage.RelationshipRoleFriend,
	dbo4linkage.RelationshipRoleNeighbour,
}

// NewSpaceItemRef returns an ItemRef pointing at a space record.
// As a space is always referenced from another space's records, the ItemID
// carries the explicit "@{spaceID}" suffix (sneat-specs Decision 0002).
func NewSpaceItemRef(spaceID coretypes.SpaceID) dbo4linkage.ItemRef {
	return dbo4linkage.ItemRef{
		ExtID:      const4spaceus.ExtensionID,
		Collection: dbo4spaceus.SpacesCollection,
		ItemID:     string(spaceID) + dbo4linkage.SpaceItemIDSeparator + string(spaceID),
	}
}

// CreateSpaceFriendshipTx writes a symmetric space↔space relationship edge
// (e.g. "friend" or "neighbour") between two spaces, so the edge is readable
// from both sides. The edge is stored on each space's linkage extension record
// at /spaces/{spaceID}/ext/linkage - no membership records are touched.
func CreateSpaceFriendshipTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	userID string,
	space1ID, space2ID coretypes.SpaceID,
	role dbo4linkage.RelationshipRoleID,
) (err error) {
	{
		const invalidArgPrefix = "facade4linkage.CreateSpaceFriendshipTx got invalid argument"
		if space1ID == "" {
			return fmt.Errorf("%s: %w", invalidArgPrefix, validation.NewErrRequestIsMissingRequiredField("space1ID"))
		}
		if space2ID == "" {
			return fmt.Errorf("%s: %w", invalidArgPrefix, validation.NewErrRequestIsMissingRequiredField("space2ID"))
		}
		if space1ID == space2ID {
			return fmt.Errorf("%s: %w", invalidArgPrefix, validation.NewErrBadRequestFieldValue("space2ID", "a space can not befriend itself"))
		}
		if !slices.Contains(spaceRelationshipRoles, role) {
			return fmt.Errorf("%s: %w", invalidArgPrefix, validation.NewErrBadRequestFieldValue("role", "unsupported space↔space relationship role: "+role))
		}
	}
	if err = addSpaceRelationshipTx(ctx, tx, now, userID, space1ID, space2ID, role); err != nil {
		return fmt.Errorf("failed to add '%s' relationship to space %s: %w", role, space1ID, err)
	}
	if err = addSpaceRelationshipTx(ctx, tx, now, userID, space2ID, space1ID, role); err != nil {
		return fmt.Errorf("failed to add '%s' relationship to space %s: %w", role, space2ID, err)
	}
	return nil
}

// addSpaceRelationshipTx records a relationship to relatedSpaceID on the
// linkage extension record of space spaceID, creating the record if missing.
func addSpaceRelationshipTx(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	now time.Time,
	userID string,
	spaceID, relatedSpaceID coretypes.SpaceID,
	role dbo4linkage.RelationshipRoleID,
) (err error) {
	key := dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID)
	data := new(dbo4linkage.WithRelatedAndIDs)
	linkageRecord := dal.NewRecordWithData(key, data)
	if err = tx.Get(ctx, linkageRecord); err != nil && !dal.IsNotFound(err) {
		return err
	}
	command := dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewSpaceItemRef(relatedSpaceID),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{role},
		},
	}
	updates, err := data.AddRelationshipAndID(now, userID, spaceID, command)
	if err != nil {
		return err
	}
	if err = data.Validate(); err != nil {
		return fmt.Errorf("linkage record prepared for writing is not valid: %w", err)
	}
	if linkageRecord.Exists() {
		if len(updates) > 0 {
			return tx.Update(ctx, key, updates)
		}
		return nil
	}
	return tx.Insert(ctx, linkageRecord)
}
