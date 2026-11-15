package facade4linkage

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

// writeCountingDB counts every write a transaction attempts, so a refusal can
// prove that nothing at all was written (not merely that a rollback happened).
type writeCountingDB struct {
	dal.DB
	writes *atomic.Int32
}

func (db writeCountingDB) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, options ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return work(ctx, writeCountingTx{ReadwriteTransaction: tx, writes: db.writes})
	}, options...)
}

type writeCountingTx struct {
	dal.ReadwriteTransaction
	writes *atomic.Int32
}

func (tx writeCountingTx) Set(ctx context.Context, r record.Record) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func (tx writeCountingTx) SetMulti(ctx context.Context, records []record.Record) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.SetMulti(ctx, records)
}

func (tx writeCountingTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (tx writeCountingTx) InsertMulti(ctx context.Context, records []record.Record, opts ...dal.InsertOption) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.InsertMulti(ctx, records, opts...)
}

func (tx writeCountingTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func (tx writeCountingTx) UpdateRecord(ctx context.Context, r record.Record, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.UpdateRecord(ctx, r, updates, preconditions...)
}

func (tx writeCountingTx) UpdateMulti(ctx context.Context, keys []*record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.UpdateMulti(ctx, keys, updates, preconditions...)
}

func (tx writeCountingTx) Delete(ctx context.Context, key *record.Key) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.Delete(ctx, key)
}

func (tx writeCountingTx) DeleteMulti(ctx context.Context, keys []*record.Key) error {
	tx.writes.Add(1)
	return tx.ReadwriteTransaction.DeleteMulti(ctx, keys)
}

const recordValidationSpaceID coretypes.SpaceID = "space709"

// recordValidationRoute calls one REAL linkage facade with a source item and
// relationship commands.
type recordValidationRoute struct {
	name  string
	extID coretypes.ExtID
	call  func(ctx facade.ContextWithUser, source dbo4linkage.ItemRef, commands []dbo4linkage.RelationshipItemRolesCommand) error
}

func recordValidationRoutes(t *testing.T) []recordValidationRoute {
	t.Helper()
	registerDboFactoryForTest(t, "validate709b", "items", NewDboFactory(
		func() SpaceItemDboWithRelatedAndIDs { return new(relationshipSourceDbo) },
		func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
	))
	return []recordValidationRoute{
		{
			name: "UpdateItemRelationships", extID: "validate709a",
			call: func(ctx facade.ContextWithUser, source dbo4linkage.ItemRef, commands []dbo4linkage.RelationshipItemRolesCommand) error {
				_, err := UpdateItemRelationships(ctx, dto4linkage.UpdateItemRequest{
					SpaceRequest:              dto4spaceus.SpaceRequest{SpaceID: recordValidationSpaceID},
					ItemRef:                   source,
					UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{Related: commands},
				})
				return err
			},
		},
		{
			name: "UpdateRelatedAndIDsOfSpaceItem", extID: "validate709b",
			call: func(ctx facade.ContextWithUser, source dbo4linkage.ItemRef, commands []dbo4linkage.RelationshipItemRolesCommand) error {
				return UpdateRelatedAndIDsOfSpaceItem(ctx, dto4linkage.UpdateRelatedRequest{
					SpaceItemRequest:          dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: recordValidationSpaceID}, ID: source.ItemID},
					ModuleCollectionRef:       coretypes.ModuleCollectionRef{ModuleID: source.ExtID, Collection: source.Collection},
					UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{Related: commands},
				})
			},
		},
	}
}

type recordValidationFixture struct {
	ctx    facade.ContextWithUser
	db     dal.DB
	writes *atomic.Int32
	source dbo4linkage.ItemRef
	target dbo4linkage.ItemRef
	// reserved is a real item whose ID ("itemID") the relationship graph
	// forbids as an item key.
	reserved dbo4linkage.ItemRef
}

func newRecordValidationFixture(t *testing.T, extID coretypes.ExtID, sourceGraph dbo4linkage.WithRelatedAndIDs) recordValidationFixture {
	t.Helper()
	f := recordValidationFixture{
		db:       sneatcoretesting.NewMemoryDB(),
		writes:   new(atomic.Int32),
		source:   dbo4linkage.ItemRef{ExtID: extID, Collection: "items", ItemID: "source"},
		target:   dbo4linkage.ItemRef{ExtID: extID, Collection: "items", ItemID: "target"},
		reserved: dbo4linkage.ItemRef{ExtID: extID, Collection: "items", ItemID: "itemID"},
	}
	now := time.Now().UTC()
	space := dbo4spaceus.NewSpaceEntry(recordValidationSpaceID)
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Status = "active"
	space.Data.CreatedAt, space.Data.UpdatedAt = now, now
	space.Data.CreatedBy, space.Data.UpdatedBy = "actor", "actor"
	space.Data.Version = 1
	space.Data.UserIDs = []string{"actor"}
	require.NoError(t, f.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, space.Record); err != nil {
			return err
		}
		if err := tx.Insert(ctx, record.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(recordValidationSpaceID, extID), new(fakeSpaceModuleDbo))); err != nil {
			return err
		}
		// Stored as-is, like a record written before this fix: a legacy graph
		// must reach the database even though it fails its own validation.
		if err := tx.Insert(ctx, record.NewRecordWithData(recordValidationKey(f.source), &storedAsIsGraphDbo{WithRelatedAndIDs: sourceGraph})); err != nil {
			return err
		}
		for _, ref := range []dbo4linkage.ItemRef{f.target, f.reserved} {
			if err := tx.Insert(ctx, record.NewRecordWithData(recordValidationKey(ref), &relationshipSourceDbo{WithRelatedAndIDs: emptyRelationshipGraph()})); err != nil {
				return err
			}
		}
		return nil
	}))
	f.ctx = facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), writeCountingDB{DB: f.db, writes: f.writes}), "actor")
	return f
}

type storedAsIsGraphDbo struct{ dbo4linkage.WithRelatedAndIDs }

func (*storedAsIsGraphDbo) Validate() error { return nil }

func emptyRelationshipGraph() dbo4linkage.WithRelatedAndIDs {
	return dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}}
}

func recordValidationKey(ref dbo4linkage.ItemRef) *record.Key {
	return dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(recordValidationSpaceID, ref)
}

func (f recordValidationFixture) read(t *testing.T, ref dbo4linkage.ItemRef) dbo4linkage.WithRelatedAndIDs {
	t.Helper()
	dbo := new(relationshipSourceDbo)
	require.NoError(t, f.db.Get(context.Background(), record.NewRecordWithData(recordValidationKey(ref), dbo)))
	return dbo.WithRelatedAndIDs
}

// legacyBlankKeyGraph is a source graph written before this fix: it already
// holds a blank role key on a relationship to some other item.
func legacyBlankKeyGraph(extID coretypes.ExtID) dbo4linkage.WithRelatedAndIDs {
	graph := emptyRelationshipGraph()
	legacy := dbo4linkage.ItemRef{ExtID: extID, Collection: "items", ItemID: "legacy"}
	item := &dbo4linkage.RelatedItem{RolesOfItem: dbo4linkage.RelationshipRoles{"": {}}}
	graph.Related = dbo4linkage.RelatedModules{string(legacy.ExtID): {legacy.Collection: {legacy.ItemID: item}}}
	dbo4linkage.UpdateRelatedIDs(recordValidationSpaceID, &graph.WithRelated, &graph.WithRelatedIDs)
	return graph
}

func requireRefusedWithoutWrites(t *testing.T, f recordValidationFixture, err error, before map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs) {
	t.Helper()
	require.Error(t, err)
	require.True(t, validation.IsBadRequestError(err), "must be a 400 bad request, got: %v", err)
	require.Zero(t, f.writes.Load(), "a refused change must not write anything")
	for ref, graph := range before {
		require.Equal(t, graph, f.read(t, ref), "record %s must be unchanged", ref.ItemID)
	}
}

func TestLinkageRoutesRefuseBlankRoleKeysWithoutWriting(t *testing.T) {
	cases := map[string]dbo4linkage.RelationshipItemRolesCommand{
		"empty rolesOfItem":      {Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{""}}},
		"empty rolesToItem":      {Add: &dbo4linkage.RolesCommand{RolesToItem: []string{""}}},
		"whitespace rolesOfItem": {Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{"  "}}},
		"whitespace rolesToItem": {Add: &dbo4linkage.RolesCommand{RolesToItem: []string{"\t"}}},
		"empty after valid role": {Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{"reader", ""}}},
		// Remove may name a blank key so a legacy record can be repaired; see
		// TestLinkageRoutesRepairStoredBlankRoleKeysOnBothEndpoints and
		// TestLinkageRoutesRemoveOfUnstoredBlankKeyWritesNothing.
	}
	for _, route := range recordValidationRoutes(t) {
		for name, command := range cases {
			t.Run(route.name+"/"+name, func(t *testing.T) {
				f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
				before := map[dbo4linkage.ItemRef]dbo4linkage.WithRelatedAndIDs{f.source: f.read(t, f.source), f.target: f.read(t, f.target)}
				command.ItemRef = f.target
				var err error
				require.NotPanics(t, func() { err = route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{command}) })
				requireRefusedWithoutWrites(t, f, err, before)
				// Each stored record still passes its own full validation.
				for ref := range before {
					graph := f.read(t, ref)
					require.NoError(t, graph.Validate())
				}
			})
		}
	}
}

// A source written before this fix may already hold a blank key. It stays
// exactly as writable as before: only the incoming command is validated.
func TestLinkageRoutesKeepPreExistingInvalidRecordsWritable(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		t.Run(route.name, func(t *testing.T) {
			legacy := legacyBlankKeyGraph(route.extID)
			require.Error(t, legacy.Validate(), "fixture must start invalid")
			f := newRecordValidationFixture(t, route.extID, legacy)

			require.NoError(t, route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.target, "reader")}))
			require.NotZero(t, f.writes.Load())
			stored := f.read(t, f.source)
			require.Contains(t, stored.Related[string(route.extID)]["items"]["target"].RolesOfItem, "reader")
			require.Contains(t, stored.Related[string(route.extID)]["items"]["legacy"].RolesOfItem, "", "untouched legacy data is left for a repair, not rewritten")
			target := f.read(t, f.target)
			require.NoError(t, target.Validate())
		})
	}
}

// A legacy source holding an item with an invalid key (the reserved item ID
// "itemID") stays writable.
func TestLinkageRoutesKeepRecordWithUntouchedInvalidKeyWritable(t *testing.T) {
	for _, route := range recordValidationRoutes(t) {
		t.Run(route.name, func(t *testing.T) {
			f := newRecordValidationFixture(t, route.extID, emptyRelationshipGraph())
			f.storeAsIs(t, f.source, graphWith(f.reserved, rolesItem("rolesOfItem", "reader")))
			legacy := f.read(t, f.source)
			require.Error(t, legacy.Validate(), "fixture must start invalid")

			require.NoError(t, route.call(f.ctx, f.source, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.target, "reader")}))
			require.NotZero(t, f.writes.Load())
			stored := f.read(t, f.source)
			require.Contains(t, stored.Related[string(route.extID)]["items"]["target"].RolesOfItem, "reader")
			require.Equal(t, legacy.Related[string(route.extID)]["items"]["itemID"], stored.Related[string(route.extID)]["items"]["itemID"], "the untouched legacy item is kept as stored")
			target := f.read(t, f.target)
			require.NoError(t, target.Validate())
		})
	}
}
