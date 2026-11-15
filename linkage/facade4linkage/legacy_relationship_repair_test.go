package facade4linkage

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

// Records written before sneat-co/backstage#709 may hold an empty or blank
// role key. Request validation does not refuse a REMOVE that names such a key,
// and removing it never panics. Nothing more is promised: a reciprocal record
// that is itself invalid is still refused when it is loaded, as on main.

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

// rolesItem returns a related item holding the given roles in one direction,
// each with a real (non-nil) role value.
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

// The source holds a stored blank key towards a VALID target: the remove is
// accepted and does not panic, on both routes and in both directions.
func TestLinkageRoutesRemoveStoredBlankRoleKey(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		for _, direction := range []string{"rolesOfItem", "rolesToItem"} {
			for name, key := range map[string]string{"empty": "", "whitespace": "  "} {
				t.Run(route.name+"/"+direction+"/"+name, func(t *testing.T) {
					f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
					f.storeAsIs(t, f.source, graphWith(f.target, rolesItem(direction, key, "writer")))
					f.storeAsIs(t, f.target, graphWith(f.source, rolesItem(opposite(direction), "writer")))
					legacy := f.read(t, f.source)
					require.Error(t, legacy.Validate(), "fixture must start invalid")

					var err error
					require.NotPanics(t, func() {
						err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{removeCommand(f.target, direction, key)})
					})
					require.NoError(t, err)
					source := f.read(t, f.source)
					require.NoError(t, source.Validate())
					item := source.Related[string(route.extID)]["items"]["target"]
					require.Equal(t, dbo4linkage.RelationshipRoles{"writer": {}}, map[string]dbo4linkage.RelationshipRoles{"rolesOfItem": item.RolesOfItem, "rolesToItem": item.RolesToItem}[direction])
				})
			}
		}
	}
}

// If the reciprocal record is itself invalid, behaviour is exactly as on main:
// the target is refused when it is loaded, nothing is written, and nothing
// panics.
func TestLinkageRoutesRemoveWithInvalidReciprocalBehavesAsMain(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		t.Run(route.name, func(t *testing.T) {
			f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
			f.storeAsIs(t, f.source, graphWith(f.target, rolesItem("rolesOfItem", "")))
			f.storeAsIs(t, f.target, graphWith(f.source, rolesItem("rolesToItem", "")))
			var err error
			require.NotPanics(t, func() {
				err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{removeCommand(f.target, "rolesOfItem", "")})
			})
			require.ErrorContains(t, err, "relationship key is empty string")
			require.Zero(t, f.writes.Load())
		})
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

// validatingSubPathResolver applies RolesCommand validation to every
// reciprocal command, as a real embedded-item owner does.
type validatingSubPathResolver struct {
	commands []dbo4linkage.RelationshipItemRolesCommand
}

func (v *validatingSubPathResolver) PlanRelatedSubPathUpdate(_ context.Context, _ dal.ReadwriteTransaction, request RelatedSubPathUpdateRequest) ([]record.Updates, error) {
	v.commands = append(v.commands, request.ReciprocalCommand)
	return nil, request.ReciprocalCommand.Validate()
}

// The post-commit follow-up of UpdateItemRelationships re-submits STORED
// reciprocal roles inside an Add. A legacy blank key must be skipped there, so
// a valid edit on a record holding one behaves as on main.
func TestUpdateItemRelationshipsFollowUpSkipsStoredBlankRoleKeys(t *testing.T) {
	route := recordValidationRoutes(t)[0]
	require.Equal(t, "UpdateItemRelationships", route.name)
	for name, stored := range map[string][]string{"blank only": {""}, "blank and valid": {"  ", "todo"}} {
		t.Run(name, func(t *testing.T) {
			f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
			embedded := dbo4linkage.ItemRef{ExtID: route.extID, Collection: "items", ItemID: "list1", SubPath: "/items/@id=todo1"}
			parent := &dbo4linkage.RelatedItem{SubPaths: map[string]*dbo4linkage.RelatedItem{embedded.SubPath: rolesItem("rolesToItem", stored...)}}
			f.storeAsIs(t, f.source, graphWith(dbo4linkage.ItemRef{ExtID: route.extID, Collection: "items", ItemID: "list1"}, parent))

			resolver := new(validatingSubPathResolver)
			ctx := facade.NewContextWithUserID(WithRelatedSubPathResolver(f.ctx, resolver), "actor")
			command := dbo4linkage.RelationshipItemRolesCommand{ItemRef: embedded, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{"source"}}}
			require.NoError(t, route.call(ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{command}))

			require.NotEmpty(t, resolver.commands)
			for _, reciprocal := range resolver.commands {
				require.NoError(t, reciprocal.Validate())
			}
			if len(stored) == 1 {
				require.Len(t, resolver.commands, 1, "no follow-up when only blank keys are stored")
			} else {
				followUp := resolver.commands[len(resolver.commands)-1]
				require.Equal(t, []string{"todo"}, followUp.Add.RolesOfItem, "the valid stored key is still re-submitted")
			}
		})
	}
}

// The follow-up never runs for protected endpoints, even when called directly.
func TestUpdateItemWithLatestRelationshipsRefusesProtectedRef(t *testing.T) {
	protected := coretypes.ModuleCollectionRef{ModuleID: "validate709p", Collection: "items"}
	require.NoError(t, RegisterProtectedRelationshipCollection(protected))
	ref := dbo4linkage.ItemRef{ExtID: protected.ModuleID, Collection: protected.Collection, ItemID: "p1"}
	other := dbo4linkage.ItemRef{ExtID: "validate709a", Collection: "items", ItemID: "o1"}
	ctx := facade.NewContextWithUserID(context.Background(), "actor")
	for _, pair := range [][2]dbo4linkage.ItemRef{{ref, other}, {other, ref}} {
		err := updateItemWithLatestRelationshipsFromRelatedItem(ctx, recordValidationSpaceID, pair[0], pair[1], nil)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		require.ErrorContains(t, err, "protected relationship follow-up is unavailable")
	}
}
