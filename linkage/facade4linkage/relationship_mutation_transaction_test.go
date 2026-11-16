package facade4linkage

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestRelationshipRepeatedTargetCanonicalIdentityAndDelegatedRoles(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(map[bool]string{false: "project_source", true: "contact_source"}[reverse], func(t *testing.T) {
			calls := 0
			f := newRelationshipFixture(t, 4).withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
				calls++
				before, proposed := projectContactCount(batch)
				require.Equal(t, 4, before)
				require.Equal(t, 5, proposed, "two roles on one contact take one slot")
				require.Len(t, batch.Entities, 2)
				for _, entity := range batch.Entities {
					require.NotContains(t, entity.Ref.ItemRef.ItemID, "@")
				}
				return nil // role strings have product meaning, not a Core allowlist
			})
			source := f.project
			commands := []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[4], "reader"), linkContact(f.contacts[4], "product-defined-editor")}
			if reverse {
				source = f.contacts[4]
				for i := range commands {
					commands[i] = dbo4linkage.ReverseRelationshipCommand(f.project, commands[i])
				}
			}
			commands[1].ItemRef.ItemID += "@space1"
			require.NoError(t, f.apply(source, commands, nil, nil))
			require.Equal(t, 1, calls)
			link := f.read(t, f.project).Related["contactus"]["contacts"][f.contacts[4].ItemID]
			require.Len(t, link.RolesOfItem, 2)
			require.Len(t, f.read(t, f.contacts[4]).Related[string(f.project.ExtID)]["projects"]["project1"].RolesToItem, 2)
		})
	}
}

func TestRelationshipFailureRollsBackEveryEndpoint(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return nil
	})
	fault := errors.New("commit refused")
	err := f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader"), linkContact(f.contacts[1], "reader")}, nil, func() error { return fault })
	require.ErrorIs(t, err, fault)
	for _, ref := range []dbo4linkage.ItemRef{f.project, f.contacts[0], f.contacts[1]} {
		require.Empty(t, f.read(t, ref).Related)
	}
}

func TestRelationshipConcurrentCapConflictsAndRechecksWholeGraph(t *testing.T) {
	var calls atomic.Int32
	var firstAttempts sync.WaitGroup
	firstAttempts.Add(2)
	f := newRelationshipFixture(t, 4).withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		if calls.Add(1) <= 2 {
			firstAttempts.Done()
			firstAttempts.Wait() // strict memory Firestore profile: overlap snapshots
		}
		_, proposed := projectContactCount(batch)
		if proposed > 5 {
			return errors.New("cap refused")
		}
		return nil
	})
	results := make(chan error, 2)
	for i := 4; i < 6; i++ {
		go func(i int) {
			results <- f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[i], "reader")}, nil, nil)
		}(i)
	}
	first, second := <-results, <-results
	require.True(t, (first == nil) != (second == nil), "exactly one complete admission: %v, %v", first, second)
	require.GreaterOrEqual(t, calls.Load(), int32(3), "conflicting attempt must be reevaluated")
	require.Len(t, f.read(t, f.project).Related["contactus"]["contacts"], 5)
	linked := 0
	for i := 4; i < 6; i++ {
		if len(f.read(t, f.contacts[i]).Related) != 0 {
			linked++
		}
	}
	require.Equal(t, 1, linked, "no losing reciprocal link")
}

func TestRelationshipCurrentAuthorityRevocationForcesRetryRefusal(t *testing.T) {
	type authority struct{ Allowed bool }
	key := record.NewKeyWithID("relationshipAuthorities", "current")
	entered, revoked := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	lower := time.Now().UTC()
	f := newRelationshipFixture(t, 0).withPolicy(t, func(ctx context.Context, tx dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		require.False(t, batch.ObservedAt.Before(lower))
		require.False(t, batch.ObservedAt.After(time.Now().UTC()))
		dbo := new(authority)
		if err := tx.Get(ctx, record.NewRecordWithData(key, dbo)); err != nil {
			return err
		}
		if calls.Add(1) == 1 {
			close(entered)
			<-revoked
		}
		if !dbo.Allowed {
			return errors.New("current authority revoked")
		}
		return nil
	})
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, record.NewRecordWithData(key, &authority{Allowed: true}))
	}))
	result := make(chan error, 1)
	go func() {
		result <- f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader")}, nil, nil)
	}()
	<-entered
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, key, []update.Update{update.ByFieldName("Allowed", false)})
	}))
	close(revoked)
	require.EqualError(t, <-result, "current authority revoked")
	require.GreaterOrEqual(t, calls.Load(), int32(2))
	require.Empty(t, f.read(t, f.project).Related)
	require.Empty(t, f.read(t, f.contacts[0]).Related)
}

func TestRelationshipProtectedSubpathSingleEdgeAndRepairFailClosed(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		t.Fatal("unsupported path reached policy")
		return nil
	})
	command := linkContact(f.project, "reader")
	command.ItemRef.SubPath = "/items/@id=child"
	require.ErrorIs(t, f.apply(f.contacts[0], []dbo4linkage.RelationshipItemRolesCommand{command}, nil, nil), facade.ErrUnauthorized)
	_, err := UpdateRelatedItemTx(f.ctx, nil, time.Now().UTC(), "actor", "space1", f.contacts[0], linkContact(f.project, "reader"))
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	ctx := facade.NewContextWithUserID(f.ctx, "actor")
	err = updateRelatedItemsWithLatestRelationships(ctx, dto4linkage.UpdateItemRequest{ItemRef: f.contacts[0], UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{Related: []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.project, "reader")}}}, dbo4linkage.WithRelatedAndIDs{})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestRelationshipProtectedActorAndUnknownRoleRefuse(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		if batch.Commands[0].Add.RolesOfItem[0] == "unsupported" {
			return errors.New("product role refused")
		}
		return nil
	})
	require.EqualError(t, f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "unsupported")}, nil, nil), "product role refused")
	f.ctx = facade.NewContextWithUserID(f.ctx, "different-actor")
	require.ErrorIs(t, f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader")}, nil, nil), facade.ErrUnauthorized)
	require.Empty(t, f.read(t, f.project).Related)
}

type relationshipSourceDbo struct{ dbo4linkage.WithRelatedAndIDs }

func (v *relationshipSourceDbo) Validate() error { return v.WithRelatedAndIDs.Validate() }
func (v *relationshipSourceDbo) RelatedAndIDs() *dbo4linkage.WithRelatedAndIDs {
	return &v.WithRelatedAndIDs
}

func TestSpaceRelatedWorkerRetainsActualSourceCollection(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		require.Equal(t, "projects", batch.Source.ItemRef.Collection)
		return nil
	})
	var sourceUpdates []update.Update
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		source := new(relationshipSourceDbo)
		request := dto4linkage.UpdateRelatedRequest{SpaceItemRequest: dto4spaceus.SpaceItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}, ID: "project1"}, ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: f.project.ExtID, Collection: "projects"}, UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{Related: []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader")}}}
		updates, reciprocal, err := updateRelatedTxWorker(facade.NewContextWithUserID(ctx, "actor"), tx, time.Now().UTC(), request, nil, source)
		if err != nil {
			return err
		}
		sourceUpdates = updates
		for _, staged := range reciprocal {
			if err := tx.Update(ctx, staged.Record.Key(), staged.Updates); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NotEmpty(t, sourceUpdates)
	require.NotNil(t, f.read(t, f.contacts[0]).Related[string(f.project.ExtID)]["projects"]["project1"])
}

func TestRelationshipNormalizationPreservesSpacelessNamespace(t *testing.T) {
	ref := dbo4linkage.ItemRef{ExtID: "module", Collection: "items", ItemID: "item@"}
	normalized, err := normalizeRelationshipRef("space1", ref)
	// Depending on the shared ItemRef validation version, the malformed empty
	// suffix is refused, or retained for ACL/root resolution. It must not become
	// a bare same-Space item and bypass the spaceless authorization gate.
	if err == nil {
		require.Equal(t, ref, normalized)
		require.Empty(t, relationshipEntityRef("space1", normalized).SpaceID)
	}
	_, err = normalizeRelationshipRef("space1", dbo4linkage.ItemRef{ExtID: "module", Collection: "items", ItemID: "item@other"})
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestRelationshipSpacelessTargetCannotBecomeSameSpaceShadow(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return nil
	})
	bare := dbo4linkage.ItemRef{ExtID: "spaceless_test", Collection: "items", ItemID: "item"}
	globalKey := record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "spaceless_test"), "items", "item")
	shadowKey := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef("space1", bare)
	newDbo := func() *dbo4linkage.WithRelatedAndIDsAndUserID {
		return &dbo4linkage.WithRelatedAndIDsAndUserID{WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}}}
	}
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(ctx, record.NewRecordWithData(globalKey, newDbo())); err != nil {
			return err
		}
		return tx.Insert(ctx, record.NewRecordWithData(shadowKey, newDbo()))
	}))
	bare.ItemID += "@"
	callbacks := 0
	require.Error(t, f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(bare, "reader")}, &callbacks, nil), "ungranted spaceless target cannot fall back to a Space shadow")
	require.Zero(t, callbacks)
	require.Empty(t, f.read(t, f.project).Related)
	for _, key := range []*record.Key{globalKey, shadowKey} {
		dbo := newDbo()
		require.NoError(t, f.db.Get(f.ctx, record.NewRecordWithData(key, dbo)))
		require.Empty(t, dbo.Related)
	}
}

func TestGenericRelationshipFacadeChecksBothDirectionsInOwningTransaction(t *testing.T) {
	f := newRelationshipFixture(t, 0)
	space := dbo4spaceus.NewSpaceEntry("space1")
	space.Data.Type = coretypes.SpaceTypeGroup
	space.Data.Status = "active"
	space.Data.CreatedAt, space.Data.UpdatedAt = time.Now().UTC(), time.Now().UTC()
	space.Data.CreatedBy, space.Data.UpdatedBy = "actor", "actor"
	space.Data.Version = 1
	space.Data.UserIDs = []string{"actor"}
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(ctx, space.Record) }))
	var policyCalls int
	f = f.withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		policyCalls++
		_, proposed := projectContactCount(batch)
		if proposed > 1 {
			return errors.New("cap refused")
		}
		return nil
	})
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(f.ctx, f.db), "actor")
	request := dto4linkage.UpdateItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space1"}, ItemRef: f.project, UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{Related: []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader")}}}
	_, err := UpdateItemRelationships(ctx, request)
	require.NoError(t, err, "complete protected mutation must not run a separate denied follow-up")
	request.ItemRef = f.contacts[1]
	request.Related = []dbo4linkage.RelationshipItemRolesCommand{dbo4linkage.ReverseRelationshipCommand(f.project, linkContact(f.contacts[1], "reader"))}
	_, err = UpdateItemRelationships(ctx, request)
	require.ErrorContains(t, err, "cap refused")
	require.Equal(t, 2, policyCalls)
	require.Empty(t, f.read(t, f.contacts[1]).Related)
	require.Len(t, f.read(t, f.project).Related["contactus"]["contacts"], 1)
	request.ItemID = "project1@"
	_, err = UpdateItemRelationships(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized, "source loader cannot reinterpret a spaceless source")
}
