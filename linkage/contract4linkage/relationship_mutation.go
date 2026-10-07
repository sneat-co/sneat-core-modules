package contract4linkage

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// These aliases expose Linkage's existing graph without a second storage schema.
type (
	WithRelatedAndIDs            = dbo4linkage.WithRelatedAndIDs
	WithRelated                  = dbo4linkage.WithRelated
	WithRelatedIDs               = dbo4linkage.WithRelatedIDs
	RelatedModules               = dbo4linkage.RelatedModules
	RelatedCollections           = dbo4linkage.RelatedCollections
	RelatedItems                 = dbo4linkage.RelatedItems
	RelatedItem                  = dbo4linkage.RelatedItem
	RelationshipRoleID           = dbo4linkage.RelationshipRoleID
	RelationshipRole             = dbo4linkage.RelationshipRole
	RelationshipRoles            = dbo4linkage.RelationshipRoles
	RelationshipItemRolesCommand = dbo4linkage.RelationshipItemRolesCommand
	RolesCommand                 = dbo4linkage.RolesCommand
	ItemRef                      = dbo4linkage.ItemRef
)

const NoRelatedID = dbo4linkage.NoRelatedID

// RelationshipEntityRef resolves implicit and explicit same-Space references
// to one identity. ItemRef.ItemID is the bare document ID; SubPath is retained.
type RelationshipEntityRef struct {
	SpaceID coretypes.SpaceID
	ItemRef coretypes.ItemRef
}

type RelationshipEntityMutation struct {
	Ref      RelationshipEntityRef
	Before   WithRelatedAndIDs
	Proposed WithRelatedAndIDs
}

// RelationshipMutationBatch is an entire proposed command, including reciprocal
// endpoints. Graphs and commands are detached copies, rebuilt in each transaction
// attempt. They are evidence of a planned mutation, never paid/access authority.
type RelationshipMutationBatch struct {
	ActorUserID string
	ObservedAt  time.Time
	Source      RelationshipEntityRef
	Commands    []RelationshipItemRolesCommand
	Entities    []RelationshipEntityMutation
}

// RelationshipMutationPolicy validates the WHOLE cumulative batch before any
// writes or update callbacks. Core supplies a read-only view of the original
// owning transaction. Implementations must read current authority in that view;
// they must not use cached evidence, start another transaction, or write. The
// owning product decides roles, limits, and lifecycle policy.
type RelationshipMutationPolicy interface {
	AuthorizeRelationshipMutation(context.Context, dal.ReadTransaction, RelationshipMutationBatch) error
}

type RelationshipPolicyBinding struct {
	Collection coretypes.ModuleCollectionRef
	Policy     RelationshipMutationPolicy
}
