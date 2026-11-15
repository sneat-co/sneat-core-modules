package facade4linkage

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

// Records written before sneat-co/backstage#709 may hold blank role keys on
// BOTH endpoints of an edge. A member must be able to repair them through the
// API: remove may name a key that is already stored, while add stays strict.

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

func TestLinkageRoutesRepairStoredBlankRoleKeysOnBothEndpoints(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		for _, direction := range []string{"rolesOfItem", "rolesToItem"} {
			for name, key := range map[string]string{"empty": "", "whitespace": "  "} {
				for _, keepReader := range []bool{false, true} {
					label := route.name + "/" + direction + "/" + name
					if keepReader {
						label += "/other role kept"
					}
					t.Run(label, func(t *testing.T) {
						f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
						sourceRoles, targetRoles := []string{key}, []string{key}
						if keepReader {
							sourceRoles, targetRoles = append(sourceRoles, "reader"), append(targetRoles, "reader")
						}
						f.storeAsIs(t, f.source, graphWith(f.target, rolesItem(direction, sourceRoles...)))
						f.storeAsIs(t, f.target, graphWith(f.source, rolesItem(opposite(direction), targetRoles...)))
						for _, ref := range []dbo4linkage.ItemRef{f.source, f.target} {
							graph := f.read(t, ref)
							require.Error(t, graph.Validate(), "fixture must start corrupted")
						}

						var err error
						require.NotPanics(t, func() {
							err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{removeCommand(f.target, direction, key)})
						})
						require.NoError(t, err)
						require.NotZero(t, f.writes.Load())
						source, target := f.read(t, f.source), f.read(t, f.target)
						require.NoError(t, source.Validate(), "source repaired")
						require.NoError(t, target.Validate(), "reciprocal target repaired")
						sourceItem := source.Related[string(route.extID)]["items"]["target"]
						targetItem := target.Related[string(route.extID)]["items"]["source"]
						if keepReader {
							require.NotNil(t, sourceItem)
							require.NotNil(t, targetItem)
							require.Len(t, sourceItem.RolesOfItem, map[string]int{"rolesOfItem": 1, "rolesToItem": 0}[direction])
							require.Len(t, sourceItem.RolesToItem, map[string]int{"rolesOfItem": 0, "rolesToItem": 1}[direction])
						} else {
							require.Nil(t, sourceItem, "an emptied relationship is removed")
							require.Nil(t, targetItem)
						}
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

// A reciprocal target corrupted for an unrelated reason stays writable, exactly
// like a corrupted source; a new defect on it is still refused with a 400.
func TestLinkageRoutesTolerateLegacyDefectsOnTheReciprocalTarget(t *testing.T) {
	other := func(ext coretypes.ExtID) dbo4linkage.ItemRef {
		return dbo4linkage.ItemRef{ExtID: ext, Collection: "items", ItemID: "other"}
	}
	for _, route := range recordValidationRoutes(t) {
		t.Run(route.name, func(t *testing.T) {
			f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
			f.storeAsIs(t, f.target, graphWith(other(route.extID), rolesItem("rolesOfItem", "")))

			require.NoError(t, route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.target, "reader")}))
			target := f.read(t, f.target)
			require.Contains(t, target.Related[string(route.extID)]["items"]["source"].RolesToItem, "reader")
			require.Contains(t, target.Related[string(route.extID)]["items"]["other"].RolesOfItem, "", "untouched legacy data is kept")

			f.writes.Store(0)
			before := map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{f.reserved: f.read(t, f.reserved), f.target: f.read(t, f.target)}
			err := route.call(f.ctx, f.reserved, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.target, "reader")})
			requireRefusedWithoutWrites(t, f, err, before)
			require.NotContains(t, err.Error(), "other", "a stored third-party ID is never echoed")
		})
	}
}

// On a legacy record a new item whose ID breaks the relatedIDs index (an "&"
// inside the item ID) is refused, as it is on a clean record.
func TestLinkageRoutesRefuseBrokenRelatedIDsOnLegacyRecords(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		for name, graph := range map[string]func(coretypes.ExtID) dbo4linkage.WithRelatedAndIDs{
			"clean":  func(coretypes.ExtID) dbo4linkage.WithRelatedAndIDs { return emptyRelationshipGraph() },
			"legacy": legacyBlankKeyGraph,
		} {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				f := newRecordValidationFixture(t, route.extID, graph(route.extID))
				ampersand := dbo4linkage.ItemRef{ExtID: route.extID, Collection: "items", ItemID: "a&b"}
				f.storeAsIs(t, ampersand, emptyRelationshipGraph())
				before := map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{f.source: f.read(t, f.source), ampersand: f.read(t, ampersand)}
				err := route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{linkContact(ampersand, "reader")})
				requireRefusedWithoutWrites(t, f, err, before)
			})
		}
	}
}

// UpdateRelatedFields is exported: a caller passing an empty actor creates
// roles whose created.by is empty. On an item that was already invalid, that
// new defect must still be refused.
func TestUpdateRelatedFieldsRefusesNewDefectOnAlreadyInvalidItem(t *testing.T) {
	ext := coretypes.ExtID("validate709d")
	legacyRef := dbo4linkage.ItemRef{ExtID: ext, Collection: "items", ItemID: "legacy"}
	source := dbo4linkage.ItemRef{ExtID: ext, Collection: "items", ItemID: "source"}
	db := newBranchDB(t, "space1", map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{legacyRef: graphWith(source, rolesItem("rolesToItem", ""))})
	var callbacks int
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		item := dbo4linkage.NewWithRelatedAndIDsAndUserID()
		legacy := legacyBlankKeyGraph(ext)
		*item.WithRelatedAndIDs = legacy
		_, err := UpdateRelatedFields(ctx, tx, time.Now().UTC(), "", "space1", source,
			dto4linkage.UpdateRelatedFieldRequest{Related: []dbo4linkage.RelationshipItemRolesCommand{linkContact(legacyRef, "reader")}},
			item, func([]update.Update) { callbacks++ })
		return err
	})
	require.Error(t, err)
	require.True(t, validation.IsBadRequestError(err), "got: %v", err)
	require.ErrorContains(t, err, "the change would make the record fail its relationship validation")
	require.Zero(t, callbacks)
}
