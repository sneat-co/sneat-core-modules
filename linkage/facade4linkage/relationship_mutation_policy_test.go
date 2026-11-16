package facade4linkage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

type relationshipPolicyFunc func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error

func (f relationshipPolicyFunc) AuthorizeRelationshipMutation(ctx context.Context, tx dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
	return f(ctx, tx, batch)
}

type nilRelationshipPolicyStub struct{}

func (*nilRelationshipPolicyStub) AuthorizeRelationshipMutation(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
	panic("typed nil policy invoked")
}

type relationshipFixture struct {
	ctx      context.Context
	db       dal.DB
	project  dbo4linkage.ItemRef
	contacts []dbo4linkage.ItemRef
}

func newRelationshipFixture(t *testing.T, count int) relationshipFixture {
	t.Helper()
	module := coretypes.ExtID("guard_" + strings.ReplaceAll(t.Name(), "/", "_"))
	f := relationshipFixture{db: sneatcoretesting.NewMemoryDB(), project: dbo4linkage.ItemRef{ExtID: module, Collection: "projects", ItemID: "project1"}}
	f.ctx = facade.NewContextWithUserID(context.Background(), "actor")
	graph := dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}}
	for i := 0; i < 8; i++ {
		ref := dbo4linkage.ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: fmt.Sprintf("contact%d", i)}
		f.contacts = append(f.contacts, ref)
		if i < count {
			_, err := graph.AddRelationshipAndID(time.Unix(1, 0).UTC(), "actor", "space1", linkContact(ref, "reader"))
			require.NoError(t, err)
		}
	}
	require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		for _, ref := range append([]dbo4linkage.ItemRef{f.project}, f.contacts...) {
			dbo := &dbo4linkage.WithRelatedAndIDsAndUserID{WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}}}
			if ref == f.project {
				copyOfGraph, err := cloneRelationshipValue(graph)
				if err != nil {
					return err
				}
				dbo.WithRelatedAndIDs = &copyOfGraph
			}
			if err := tx.Insert(ctx, relationshipRecord(ref, dbo)); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, RegisterProtectedRelationshipCollection(coretypes.ModuleCollectionRef{ModuleID: module, Collection: "projects"}))
	return f
}

func relationshipRecord(ref dbo4linkage.ItemRef, dbo *dbo4linkage.WithRelatedAndIDsAndUserID) record.Record {
	return record.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKeyFromItemRef("space1", ref), dbo)
}

func linkContact(ref dbo4linkage.ItemRef, role string) dbo4linkage.RelationshipItemRolesCommand {
	return dbo4linkage.RelationshipItemRolesCommand{ItemRef: ref, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{role}}}
}

func (f relationshipFixture) withPolicy(t *testing.T, policy relationshipPolicyFunc) relationshipFixture {
	t.Helper()
	registry, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: coretypes.ModuleCollectionRef{ModuleID: f.project.ExtID, Collection: f.project.Collection}, Policy: policy}})
	require.NoError(t, err)
	f.ctx = registry.Bind(f.ctx)
	return f
}

func (f relationshipFixture) read(t *testing.T, ref dbo4linkage.ItemRef) dbo4linkage.WithRelatedAndIDs {
	t.Helper()
	dbo := new(dbo4linkage.WithRelatedAndIDsAndUserID)
	require.NoError(t, f.db.Get(f.ctx, relationshipRecord(ref, dbo)))
	return *dbo.WithRelatedAndIDs
}

func (f relationshipFixture) apply(source dbo4linkage.ItemRef, commands []dbo4linkage.RelationshipItemRolesCommand, callbacks *int, after func() error) error {
	return f.db.RunReadwriteTransaction(f.ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		dbo := &dbo4linkage.WithRelatedAndIDsAndUserID{WithRelatedAndIDs: new(dbo4linkage.WithRelatedAndIDs)}
		r := relationshipRecord(source, dbo)
		if err := tx.Get(ctx, r); err != nil {
			return err
		}
		var sourceUpdates []update.Update
		reciprocal, err := UpdateRelatedFields(ctx, tx, time.Now().UTC(), "actor", "space1", source, dto4linkage.UpdateRelatedFieldRequest{Related: commands}, dbo, func(updates []update.Update) {
			if callbacks != nil {
				*callbacks++
			}
			sourceUpdates = append(sourceUpdates, updates...)
		})
		if err != nil {
			return err
		}
		if len(sourceUpdates) != 0 {
			if err = tx.Update(ctx, r.Key(), sourceUpdates); err != nil {
				return err
			}
		}
		for _, planned := range reciprocal {
			if err = tx.Update(ctx, planned.Record.Key(), planned.Updates); err != nil {
				return err
			}
		}
		if after != nil {
			return after()
		}
		return nil
	})
}

func projectContactCount(batch contract4linkage.RelationshipMutationBatch) (before, proposed int) {
	for _, entity := range batch.Entities {
		if entity.Ref.ItemRef.Collection == "projects" {
			before = len(entity.Before.Related["contactus"]["contacts"])
			proposed = len(entity.Proposed.Related["contactus"]["contacts"])
		}
	}
	return
}

func TestRelationshipProtectionRequiresDeclaredAndPresentPolicy(t *testing.T) {
	policy := relationshipPolicyFunc(func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return nil
	})
	_, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: coretypes.ModuleCollectionRef{ModuleID: "undeclared_test", Collection: "projects"}, Policy: policy}})
	require.Error(t, err, "accepting an undeclared binding would silently skip its policy")
	f := newRelationshipFixture(t, 0)
	collection := coretypes.ModuleCollectionRef{ModuleID: f.project.ExtID, Collection: "projects"}
	require.NoError(t, RegisterProtectedRelationshipCollection(collection))
	_, err = NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: collection, Policy: (*nilRelationshipPolicyStub)(nil)}})
	require.Error(t, err)
	for _, reverse := range []bool{false, true} {
		source, command := f.project, linkContact(f.contacts[0], "reader")
		if reverse {
			source, command = f.contacts[0], dbo4linkage.ReverseRelationshipCommand(f.project, command)
		}
		callbacks := 0
		err = f.apply(source, []dbo4linkage.RelationshipItemRolesCommand{command}, &callbacks, nil)
		require.ErrorIs(t, err, facade.ErrUnauthorized)
		require.Zero(t, callbacks)
		require.Empty(t, f.read(t, f.project).Related)
		require.Empty(t, f.read(t, f.contacts[0]).Related)
	}
}

func TestRelationshipBatchRefusalPublishesNoPartialUpdates(t *testing.T) {
	f := newRelationshipFixture(t, 4).withPolicy(t, func(_ context.Context, tx dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		_, canWrite := tx.(dal.ReadwriteTransaction)
		require.False(t, canWrite, "policy receives a restricted original transaction")
		before, proposed := projectContactCount(batch)
		require.Equal(t, 4, before)
		require.Equal(t, 6, proposed)
		return errors.New("owner cap refused")
	})
	callbacks := 0
	err := f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[4], "reader"), linkContact(f.contacts[5], "editor")}, &callbacks, nil)
	require.EqualError(t, err, "owner cap refused")
	require.Zero(t, callbacks)
	require.Len(t, f.read(t, f.project).Related["contactus"]["contacts"], 4)
	require.Empty(t, f.read(t, f.contacts[4]).Related)
	require.Empty(t, f.read(t, f.contacts[5]).Related)
}

func TestRelationshipPolicyCopiesAndCumulativeReciprocalGraphs(t *testing.T) {
	f := newRelationshipFixture(t, 0).withPolicy(t, func(_ context.Context, _ dal.ReadTransaction, batch contract4linkage.RelationshipMutationBatch) error {
		require.Len(t, batch.Entities, 3)
		require.Equal(t, "actor", batch.ActorUserID)
		require.Equal(t, time.UTC, batch.ObservedAt.Location())
		for i := range batch.Entities {
			batch.Entities[i].Proposed.Related = nil
		}
		batch.Commands[0].Add.RolesOfItem[0] = "tampered"
		return nil
	})
	commands := []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader"), linkContact(f.contacts[1], "editor")}
	require.NoError(t, f.apply(f.project, commands, nil, nil))
	project := f.read(t, f.project)
	require.Len(t, project.Related["contactus"]["contacts"], 2)
	for i, role := range []string{"reader", "editor"} {
		contact := f.read(t, f.contacts[i])
		link := contact.Related[string(f.project.ExtID)]["projects"]["project1"]
		require.NotNil(t, link, "every reciprocal endpoint must persist")
		require.NotNil(t, link.RolesToItem[role])
	}
	require.Equal(t, "reader", commands[0].Add.RolesOfItem[0])
}
