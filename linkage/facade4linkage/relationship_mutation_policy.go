package facade4linkage

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"sync"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

var protectedRelationshipCollections sync.Map

// RegisterProtectedRelationshipCollection declares a server-owned collection
// before its records/routes are activated. Declarations are process-wide,
// idempotent and cannot be removed at runtime. Every generic linkage path then
// refuses a missing request policy, including requests without any registry.
// Core deliberately provides no product names or default product policy.
func RegisterProtectedRelationshipCollection(collection coretypes.ModuleCollectionRef) error {
	if err := collection.Validate(); err != nil {
		return err
	}
	protectedRelationshipCollections.Store(collection, struct{}{})
	return nil
}

func protectedRelationshipRef(ref dbo4linkage.ItemRef) bool {
	_, ok := protectedRelationshipCollections.Load(coretypes.ModuleCollectionRef{ModuleID: ref.ExtID, Collection: ref.Collection})
	return ok
}

type relationshipPoliciesContextKey struct{}

// RelationshipMutationPolicies snapshots trusted startup bindings. A binding
// cannot declare protection: the host must register the collection first.
// Missing/typed-nil policies are refused at construction and fail closed when
// a declared collection is touched without a corresponding binding.
type RelationshipMutationPolicies struct {
	bindings map[coretypes.ModuleCollectionRef]contract4linkage.RelationshipMutationPolicy
}

func NewRelationshipMutationPolicies(bindings []contract4linkage.RelationshipPolicyBinding) (*RelationshipMutationPolicies, error) {
	policies := &RelationshipMutationPolicies{bindings: make(map[coretypes.ModuleCollectionRef]contract4linkage.RelationshipMutationPolicy, len(bindings))}
	for _, binding := range bindings {
		if err := binding.Collection.Validate(); err != nil {
			return nil, err
		}
		if _, declared := protectedRelationshipCollections.Load(binding.Collection); !declared {
			return nil, fmt.Errorf("relationship policy collection is not declared protected")
		}
		if nilRelationshipPolicy(binding.Policy) {
			return nil, fmt.Errorf("relationship mutation policy is missing")
		}
		if _, exists := policies.bindings[binding.Collection]; exists {
			return nil, fmt.Errorf("duplicate relationship mutation policy")
		}
		policies.bindings[binding.Collection] = binding.Policy
	}
	return policies, nil
}

// Bind preserves the request's actor context. Only trusted host composition may
// bind policies; no request header/body may choose the registry or policy.
func (p *RelationshipMutationPolicies) Bind(ctx context.Context) context.Context {
	return context.WithValue(ctx, relationshipPoliciesContextKey{}, p)
}

func nilRelationshipPolicy(policy contract4linkage.RelationshipMutationPolicy) bool {
	if policy == nil {
		return true
	}
	v := reflect.ValueOf(policy)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Func, reflect.Slice, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}

func requireRelationshipPolicies(ctx context.Context, refs []dbo4linkage.ItemRef) ([]contract4linkage.RelationshipMutationPolicy, error) {
	registry, _ := ctx.Value(relationshipPoliciesContextKey{}).(*RelationshipMutationPolicies)
	seen := make(map[coretypes.ModuleCollectionRef]bool)
	var policies []contract4linkage.RelationshipMutationPolicy
	for _, ref := range refs {
		if !protectedRelationshipRef(ref) {
			continue
		}
		if ref.SubPath != "" {
			return nil, fmt.Errorf("%w: protected embedded relationship mutation is unavailable", facade.ErrUnauthorized)
		}
		collection := coretypes.ModuleCollectionRef{ModuleID: ref.ExtID, Collection: ref.Collection}
		if seen[collection] {
			continue
		}
		if registry == nil || nilRelationshipPolicy(registry.bindings[collection]) {
			return nil, fmt.Errorf("%w: protected relationship mutation policy is unavailable", facade.ErrUnauthorized)
		}
		seen[collection] = true
		policies = append(policies, registry.bindings[collection])
	}
	return policies, nil
}

type relationshipReadTransaction struct{ dal.ReadTransaction }

func cloneRelationshipValue[T any](value T) (T, error) {
	var cloned T
	b, err := json.Marshal(value)
	if err != nil {
		return cloned, err
	}
	err = json.Unmarshal(b, &cloned)
	return cloned, err
}

func authorizeRelationshipBatch(ctx context.Context, tx dal.ReadwriteTransaction, policies []contract4linkage.RelationshipMutationPolicy, batch contract4linkage.RelationshipMutationBatch) error {
	for _, policy := range policies {
		copyOfBatch, err := cloneRelationshipValue(batch)
		if err != nil {
			return err
		}
		if err = policy.AuthorizeRelationshipMutation(ctx, relationshipReadTransaction{tx}, copyOfBatch); err != nil {
			return err
		}
	}
	return nil
}
