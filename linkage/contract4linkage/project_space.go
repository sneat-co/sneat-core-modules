package contract4linkage

import (
	"context"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// ProjectSpaceCommand replaces exactly one project-to-root-Space role set.
// Empty Roles retains a role-free association; Unlink explicitly removes it.
// The hosting product validates its role catalog and authorization in Policy.
type ProjectSpaceCommand struct {
	Project                RelationshipEntityRef
	SpaceID                coretypes.SpaceID
	Roles                  []string
	Unlink                 bool
	ExpectedProjectVersion int64
	ExpectedSpaceVersion   int64
}

type ProjectSpaceEndpoint struct {
	Ref RelationshipEntityRef
	// RecordPath must be the canonical physical document, not a virtual item key.
	RecordPath string
	Version    int64
	Linkage    WithRelatedAndIDs
}

// ProjectSpaceEndpointAdapter is a trusted host capability, never request data.
// Loads and CAS writes participate in the supplied owning transaction. Root
// Spaces resolve to spaces/{id}/ext/linkage, not spaceus/spaces item records.
// Hosts persist admission, operation receipt and audit in that same transaction.
type ProjectSpaceEndpointAdapter interface {
	LoadProjectSpaceEndpoint(context.Context, dal.ReadTransaction, RelationshipEntityRef) (ProjectSpaceEndpoint, error)
	UpdateProjectSpaceEndpoint(context.Context, dal.ReadwriteTransaction, ProjectSpaceEndpoint, int64, WithRelatedAndIDs) error
}
