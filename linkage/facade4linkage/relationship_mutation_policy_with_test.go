package facade4linkage

import (
	"context"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

// namedPolicy reports its name through the error so a test can tell which
// bound policy the registry admitted for a collection.
func namedPolicy(name string) relationshipPolicyFunc {
	return func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return &namedPolicyError{name: name}
	}
}

type namedPolicyError struct{ name string }

func (e *namedPolicyError) Error() string { return e.name }

func declaredWithCollection(t *testing.T, suffix string) coretypes.ModuleCollectionRef {
	t.Helper()
	collection := coretypes.ModuleCollectionRef{ModuleID: coretypes.ExtID("with_" + strings.ReplaceAll(t.Name(), "/", "_") + "_" + suffix), Collection: "projects"}
	require.NoError(t, RegisterProtectedRelationshipCollection(collection))
	return collection
}

func refOf(collection coretypes.ModuleCollectionRef) dbo4linkage.ItemRef {
	return dbo4linkage.ItemRef{ExtID: collection.ModuleID, Collection: collection.Collection, ItemID: "item1"}
}

// admittedPolicyName drives the same admission lookup UpdateItemRelationships
// and UpdateRelatedFields use, and returns which policy it resolved.
func admittedPolicyName(t *testing.T, registry *RelationshipMutationPolicies, collection coretypes.ModuleCollectionRef) (string, error) {
	t.Helper()
	ctx := context.Background()
	if registry != nil {
		ctx = registry.Bind(ctx)
	}
	policies, err := requireRelationshipPolicies(ctx, []dbo4linkage.ItemRef{refOf(collection)})
	if err != nil {
		return "", err
	}
	require.Len(t, policies, 1)
	var named *namedPolicyError
	require.ErrorAs(t, policies[0].AuthorizeRelationshipMutation(ctx, nil, contract4linkage.RelationshipMutationBatch{}), &named)
	return named.name, nil
}

func TestRelationshipMutationPoliciesWithExtendsWithoutTouchingReceiver(t *testing.T) {
	old, added := declaredWithCollection(t, "old"), declaredWithCollection(t, "new")
	base, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: old, Policy: namedPolicy("old")}})
	require.NoError(t, err)

	extended, err := base.With(contract4linkage.RelationshipPolicyBinding{Collection: added, Policy: namedPolicy("new")})
	require.NoError(t, err)
	require.NotSame(t, base, extended)

	// The new registry enforces both the receiver's and the added binding.
	name, err := admittedPolicyName(t, extended, old)
	require.NoError(t, err)
	require.Equal(t, "old", name)
	name, err = admittedPolicyName(t, extended, added)
	require.NoError(t, err)
	require.Equal(t, "new", name)

	// The receiver is unchanged: it still has only its own binding and still
	// fails closed on the collection that was bound in the new registry only.
	require.Len(t, base.bindings, 1)
	name, err = admittedPolicyName(t, base, old)
	require.NoError(t, err)
	require.Equal(t, "old", name)
	_, err = admittedPolicyName(t, base, added)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
}

func TestRelationshipMutationPoliciesWithEnforcesOldBindingThroughRealPath(t *testing.T) {
	refusal := &namedPolicyError{name: "project policy refused"}
	f := newRelationshipFixture(t, 0)
	projects := coretypes.ModuleCollectionRef{ModuleID: f.project.ExtID, Collection: f.project.Collection}
	base, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: projects, Policy: relationshipPolicyFunc(func(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
		return refusal
	})}})
	require.NoError(t, err)
	extended, err := base.With(contract4linkage.RelationshipPolicyBinding{Collection: declaredWithCollection(t, "other"), Policy: namedPolicy("other")})
	require.NoError(t, err)
	f.ctx = extended.Bind(f.ctx)

	callbacks := 0
	err = f.apply(f.project, []dbo4linkage.RelationshipItemRolesCommand{linkContact(f.contacts[0], "reader")}, &callbacks, nil)
	require.ErrorIs(t, err, refusal, "the receiver's binding must still guard the protected batch")
	require.Zero(t, callbacks)
	require.Empty(t, f.read(t, f.project).Related)
}

func TestRelationshipMutationPoliciesWithSharesNoMapWithReceiver(t *testing.T) {
	old, added := declaredWithCollection(t, "old"), declaredWithCollection(t, "new")
	base, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: old, Policy: namedPolicy("old")}})
	require.NoError(t, err)
	extended, err := base.With()
	require.NoError(t, err)

	// Mutate one, read the other, both ways.
	extended.bindings[added] = namedPolicy("new")
	_, err = admittedPolicyName(t, base, added)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	delete(base.bindings, old)
	name, err := admittedPolicyName(t, extended, old)
	require.NoError(t, err)
	require.Equal(t, "old", name)
}

func TestRelationshipMutationPoliciesWithZeroBindingsCopies(t *testing.T) {
	old := declaredWithCollection(t, "old")
	base, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: old, Policy: namedPolicy("old")}})
	require.NoError(t, err)
	copied, err := base.With()
	require.NoError(t, err)
	require.NotSame(t, base, copied)
	require.Len(t, copied.bindings, 1)
	name, err := admittedPolicyName(t, copied, old)
	require.NoError(t, err)
	require.Equal(t, "old", name)
}

func TestRelationshipMutationPoliciesWithNilReceiver(t *testing.T) {
	var none *RelationshipMutationPolicies
	empty, err := none.With()
	require.NoError(t, err)
	require.NotNil(t, empty)
	require.Empty(t, empty.bindings)
	_, err = admittedPolicyName(t, empty, declaredWithCollection(t, "unbound"))
	require.ErrorIs(t, err, facade.ErrUnauthorized, "an empty registry fails closed")

	added := declaredWithCollection(t, "new")
	one, err := none.With(contract4linkage.RelationshipPolicyBinding{Collection: added, Policy: namedPolicy("new")})
	require.NoError(t, err)
	name, err := admittedPolicyName(t, one, added)
	require.NoError(t, err)
	require.Equal(t, "new", name)
}

func TestRelationshipMutationPoliciesWithZeroValueReceiver(t *testing.T) {
	added := declaredWithCollection(t, "new")
	extended, err := (&RelationshipMutationPolicies{}).With(contract4linkage.RelationshipPolicyBinding{Collection: added, Policy: namedPolicy("new")})
	require.NoError(t, err)
	name, err := admittedPolicyName(t, extended, added)
	require.NoError(t, err)
	require.Equal(t, "new", name)
}

func TestRelationshipMutationPoliciesWithRefusals(t *testing.T) {
	old := declaredWithCollection(t, "old")
	added := declaredWithCollection(t, "new")
	base, err := NewRelationshipMutationPolicies([]contract4linkage.RelationshipPolicyBinding{{Collection: old, Policy: namedPolicy("old")}})
	require.NoError(t, err)

	for _, tt := range []struct {
		name     string
		bindings []contract4linkage.RelationshipPolicyBinding
		message  string
	}{
		{name: "already bound in receiver", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: old, Policy: namedPolicy("replacement")}}, message: "duplicate relationship mutation policy"},
		{name: "duplicate within call", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: added, Policy: namedPolicy("new")}, {Collection: added, Policy: namedPolicy("again")}}, message: "duplicate relationship mutation policy"},
		{name: "undeclared collection", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: coretypes.ModuleCollectionRef{ModuleID: "with_undeclared_test", Collection: "projects"}, Policy: namedPolicy("x")}}, message: "relationship policy collection is not declared protected"},
		{name: "invalid collection", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: coretypes.ModuleCollectionRef{}, Policy: namedPolicy("x")}}},
		{name: "nil policy", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: added}}, message: "relationship mutation policy is missing"},
		{name: "typed nil policy", bindings: []contract4linkage.RelationshipPolicyBinding{{Collection: added, Policy: (*nilRelationshipPolicyStub)(nil)}}, message: "relationship mutation policy is missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			extended, err := base.With(tt.bindings...)
			require.Error(t, err)
			if tt.message != "" {
				require.EqualError(t, err, tt.message)
			} else {
				require.Equal(t, (&coretypes.ModuleCollectionRef{}).Validate().Error(), err.Error(), "an invalid collection reports its validation error first")
			}
			require.Nil(t, extended, "a refused With must not return a usable registry")

			// The receiver keeps its original policy; nothing was replaced.
			require.Len(t, base.bindings, 1)
			name, err := admittedPolicyName(t, base, old)
			require.NoError(t, err)
			require.Equal(t, "old", name)
			_, err = admittedPolicyName(t, base, added)
			require.ErrorIs(t, err, facade.ErrUnauthorized)
		})
	}
}

type valueRelationshipPolicy struct{}

func (valueRelationshipPolicy) AuthorizeRelationshipMutation(context.Context, dal.ReadTransaction, contract4linkage.RelationshipMutationBatch) error {
	return &namedPolicyError{name: "value"}
}

func TestRelationshipMutationPoliciesWithAcceptsNonPointerPolicy(t *testing.T) {
	added := declaredWithCollection(t, "value")
	extended, err := (*RelationshipMutationPolicies)(nil).With(contract4linkage.RelationshipPolicyBinding{Collection: added, Policy: valueRelationshipPolicy{}})
	require.NoError(t, err)
	name, err := admittedPolicyName(t, extended, added)
	require.NoError(t, err)
	require.Equal(t, "value", name)
}

func TestRegisterProtectedRelationshipCollectionRejectsInvalid(t *testing.T) {
	require.Error(t, RegisterProtectedRelationshipCollection(coretypes.ModuleCollectionRef{}))
}
