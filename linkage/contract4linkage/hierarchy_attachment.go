// Package contract4linkage contains storage-neutral contracts for generic
// Linkage operations. Endpoint-owning modules implement these ports; Linkage
// never owns their records, versions, authorisation, or idempotency storage.
package contract4linkage

import (
	"context"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// HierarchyEndpoint is a module-owned record projection. Linkage changes only
// its embedded standard Related/RelatedIDs projection; Version is supplied and
// checked by the owner in the same transaction.
type HierarchyEndpoint struct {
	SpaceID coretypes.SpaceID
	Ref     dbo4linkage.ItemRef
	Version int
	Linkage dbo4linkage.WithRelatedAndIDs
}

// HierarchyAttachmentResult is stored durably by request ID and returned
// unchanged for an identical replay. AuditID is owner-defined but mandatory.
type HierarchyAttachmentResult struct {
	SpaceID     coretypes.SpaceID
	Parent      dbo4linkage.ItemRef
	Child       dbo4linkage.ItemRef
	RequestID   string
	Fingerprint string
	AuditID     string
}

type HierarchyAttachmentAuthorizationRequest struct {
	ActorID string
	Command dto4linkage.HierarchyAttachmentCommand
	Now     time.Time
}

// HierarchyEndpointAdapter is a transactional capability, not a convenience
// callback. Every method must participate in the supplied transaction. In
// particular StoreAttachmentReplay and AuditHierarchyAttachment must be
// durable with the two endpoint writes, otherwise the adapter is nonconformant.
type HierarchyEndpointAdapter interface {
	LoadHierarchyEndpoint(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, dbo4linkage.ItemRef) (HierarchyEndpoint, error)
	AuthorizeHierarchyAttachment(context.Context, dal.ReadwriteTransaction, HierarchyAttachmentAuthorizationRequest) error
	UpdateHierarchyEndpoint(context.Context, dal.ReadwriteTransaction, HierarchyEndpoint, int, dbo4linkage.WithRelatedAndIDs) error
	LoadAttachmentReplay(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string) (*HierarchyAttachmentResult, error)
	StoreAttachmentReplay(context.Context, dal.ReadwriteTransaction, HierarchyAttachmentResult) error
	AuditHierarchyAttachment(context.Context, dal.ReadwriteTransaction, HierarchyAttachmentAuthorizationRequest, HierarchyAttachmentResult) (string, error)
}
