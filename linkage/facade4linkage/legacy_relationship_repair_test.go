package facade4linkage

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/stretchr/testify/require"
)

// Records written before sneat-co/backstage#709 may hold blank, untrimmed or
// nil-valued role keys. A member must be able to remove any STORED key through
// the API, without a panic, while add stays strict.

// storeAsIs overwrites a record without validation, as a pre-fix write did. It
// bypasses the write-counting probe.
func (f recordValidationFixture) storeAsIs(t *testing.T, ref dbo4linkage.ItemRef, graph dbo4linkage.WithRelatedAndIDs) {
	t.Helper()
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(recordValidationKey(ref), &storedAsIsGraphDbo{WithRelatedAndIDs: graph}))
	}))
}

// graphWith returns a graph holding one related item, with relatedIDs rebuilt.
func graphWith(ref dbo4linkage.ItemRef, item *dbo4linkage.RelatedItem) dbo4linkage.WithRelatedAndIDs {
	graph := emptyRelationshipGraph()
	graph.Related = dbo4linkage.RelatedModules{string(ref.ExtID): {ref.Collection: {ref.ItemID: item}}}
	dbo4linkage.UpdateRelatedIDs(recordValidationSpaceID, &graph.WithRelated, &graph.WithRelatedIDs)
	return graph
}

func rolesItem(direction string, roles ...string) *dbo4linkage.RelatedItem {
	set := make(dbo4linkage.RelationshipRoles, len(roles))
	for _, role := range roles {
		set[role] = &dbo4linkage.RelationshipRole{}
	}
	if direction == "rolesOfItem" {
		return &dbo4linkage.RelatedItem{RolesOfItem: set}
	}
	return &dbo4linkage.RelatedItem{RolesToItem: set}
}

func opposite(direction string) string {
	if direction == "rolesOfItem" {
		return "rolesToItem"
	}
	return "rolesOfItem"
}

func removeCommand(target dbo4linkage.ItemRef, direction, role string) dbo4linkage.RelationshipItemRolesCommand {
	remove := &dbo4linkage.RolesCommand{RolesOfItem: []string{role}}
	if direction == "rolesToItem" {
		remove = &dbo4linkage.RolesCommand{RolesToItem: []string{role}}
	}
	return dbo4linkage.RelationshipItemRolesCommand{ItemRef: target, Remove: remove}
}

func TestLinkageRoutesRemoveStoredInvalidRoleKeys(t *testing.T) {
	keys := map[string]struct {
		key   string
		value *dbo4linkage.RelationshipRole
	}{
		"empty":      {key: ""},
		"whitespace": {key: "  "},
		"untrimmed":  {key: " reader "},
		"nil-valued": {key: "reader", value: nil},
	}
	for _, route := range recordValidationRoutes(t) {
		for _, direction := range []string{"rolesOfItem", "rolesToItem"} {
			for name, stored := range keys {
				for _, keepOther := range []bool{false, true} {
					label := route.name + "/" + direction + "/" + name
					if keepOther {
						label += "/other role kept"
					}
					t.Run(label, func(t *testing.T) {
						f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
						item := rolesItem(direction)
						roles := map[string]dbo4linkage.RelationshipRoles{"rolesOfItem": item.RolesOfItem, "rolesToItem": item.RolesToItem}[direction]
						roles[stored.key] = stored.value
						if keepOther {
							roles["writer"] = &dbo4linkage.RelationshipRole{}
							f.storeAsIs(t, f.target, graphWith(f.source, rolesItem(opposite(direction), "writer")))
						}
						f.storeAsIs(t, f.source, graphWith(f.target, item))
						legacy := f.read(t, f.source)
						require.Error(t, legacy.Validate(), "fixture must start invalid")
						targetBefore := f.read(t, f.target)

						var err error
						require.NotPanics(t, func() {
							err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{removeCommand(f.target, direction, stored.key)})
						})
						require.NoError(t, err)
						require.NotZero(t, f.writes.Load())
						source := f.read(t, f.source)
						require.NoError(t, source.Validate(), "source repaired")
						sourceItem := source.Related[string(route.extID)]["items"]["target"]
						if keepOther {
							require.NotNil(t, sourceItem)
							require.Equal(t, dbo4linkage.RelationshipRoles{"writer": {}}, map[string]dbo4linkage.RelationshipRoles{"rolesOfItem": sourceItem.RolesOfItem, "rolesToItem": sourceItem.RolesToItem}[direction])
						} else {
							require.Nil(t, sourceItem, "an emptied relationship is removed")
						}
						require.Equal(t, targetBefore, f.read(t, f.target), "a key the target does not hold leaves it unchanged")
					})
				}
			}
		}
	}
}

func TestLinkageRoutesRemoveOfUnstoredBlankKeyWritesNothing(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		t.Run(route.name, func(t *testing.T) {
			f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
			before := map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{f.source: f.read(t, f.source), f.target: f.read(t, f.target)}
			var err error
			require.NotPanics(t, func() {
				err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{removeCommand(f.target, "rolesOfItem", "")})
			})
			require.NoError(t, err, "removing an absent key is a no-op")
			require.Zero(t, f.writes.Load())
			for ref, graph := range before {
				require.Equal(t, graph, f.read(t, ref))
			}
		})
	}
}
