package facade4linkage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

var (
	ErrHierarchyAlreadyAttached = errors.New("hierarchy child already has a structural parent")
	ErrHierarchyCycle           = errors.New("hierarchy attachment creates a cycle")
	ErrHierarchyReplayConflict  = errors.New("hierarchy request ID was reused with a different command")
	ErrHierarchyVersionConflict = errors.New("hierarchy endpoint version conflict")
	ErrHierarchyCorrupt         = errors.New("hierarchy linkage is not reciprocal")
)

type HierarchyAttachmentFacade struct {
	adapter contract4linkage.HierarchyEndpointAdapter
	now     func() time.Time
}

func NewHierarchyAttachmentFacade(adapter contract4linkage.HierarchyEndpointAdapter) HierarchyAttachmentFacade {
	if adapter == nil {
		panic("HierarchyEndpointAdapter is nil")
	}
	return HierarchyAttachmentFacade{adapter: adapter, now: time.Now}
}

func (v HierarchyAttachmentFacade) Apply(ctx facade.ContextWithUser, command dto4linkage.HierarchyAttachmentCommand) (contract4linkage.HierarchyAttachmentResult, error) {
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return contract4linkage.HierarchyAttachmentResult{}, fmt.Errorf("%w: hierarchy attachment requires an actor", facade.ErrUnauthorized)
	}
	var result contract4linkage.HierarchyAttachmentResult
	err := facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		result, err = v.ApplyTx(facade.NewContextWithUser(txCtx, ctx.User()), tx, command)
		return err
	})
	return result, err
}

// ApplyTx makes all decisions before requesting an endpoint mutation. Callers
// inside a larger module transaction use this form so record writes, replay,
// and audit succeed or roll back together.
func (v HierarchyAttachmentFacade) ApplyTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, command dto4linkage.HierarchyAttachmentCommand) (contract4linkage.HierarchyAttachmentResult, error) {
	var zero contract4linkage.HierarchyAttachmentResult
	if err := command.Validate(); err != nil {
		return zero, err
	}
	if tx == nil || v.adapter == nil {
		return zero, errors.New("hierarchy attachment requires transaction and adapter")
	}
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return zero, fmt.Errorf("%w: hierarchy attachment requires an actor", facade.ErrUnauthorized)
	}
	fingerprint := hierarchyFingerprint(ctx.User().GetUserID(), command)
	if replay, err := v.adapter.LoadAttachmentReplay(ctx, tx, command.SpaceID, command.RequestID); err != nil {
		return zero, fmt.Errorf("load hierarchy replay: %w", err)
	} else if replay != nil {
		if replay.Fingerprint != fingerprint {
			return zero, ErrHierarchyReplayConflict
		}
		return *replay, nil
	}
	parent, err := v.loadEndpoint(ctx, tx, command.SpaceID, command.Parent)
	if err != nil {
		return zero, fmt.Errorf("load hierarchy parent: %w", err)
	}
	child, err := v.loadEndpoint(ctx, tx, command.SpaceID, command.Child)
	if err != nil {
		return zero, fmt.Errorf("load hierarchy child: %w", err)
	}
	if parent.Version != command.ExpectedParentVersion || child.Version != command.ExpectedChildVersion {
		return zero, ErrHierarchyVersionConflict
	}
	if childParent, multipleParents := parentStructuralParent(child.Linkage); childParent != nil || multipleParents {
		return zero, ErrHierarchyAlreadyAttached
	}
	if hierarchyRelation(parent.Linkage, command.Child) != nil || hierarchyRelation(child.Linkage, command.Parent) != nil {
		return zero, ErrHierarchyCorrupt
	}
	if err := v.rejectCycle(ctx, tx, command.SpaceID, parent, command.Child); err != nil {
		return zero, err
	}
	parentLinks, err := cloneLinks(parent.Linkage)
	if err != nil {
		return zero, err
	}
	childLinks, err := cloneLinks(child.Linkage)
	if err != nil {
		return zero, err
	}
	now := v.now().UTC()
	if _, err = parentLinks.ApplyDirectedRelationshipAndID(now, ctx.User().GetUserID(), command.SpaceID, dbo4linkage.RelationshipItemRolesCommand{ItemRef: command.Child, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{dbo4linkage.RelationshipRoleChild}, RolesToItem: []string{dbo4linkage.RelationshipRoleParent}}}); err != nil {
		return zero, err
	}
	if _, err = childLinks.ApplyDirectedRelationshipAndID(now, ctx.User().GetUserID(), command.SpaceID, dbo4linkage.RelationshipItemRolesCommand{ItemRef: command.Parent, Add: &dbo4linkage.RolesCommand{RolesOfItem: []string{dbo4linkage.RelationshipRoleParent}, RolesToItem: []string{dbo4linkage.RelationshipRoleChild}}}); err != nil {
		return zero, err
	}
	if err = parentLinks.Validate(); err != nil {
		return zero, fmt.Errorf("invalid parent linkage: %w", err)
	}
	if err = childLinks.Validate(); err != nil {
		return zero, fmt.Errorf("invalid child linkage: %w", err)
	}
	auth := contract4linkage.HierarchyAttachmentAuthorizationRequest{ActorID: ctx.User().GetUserID(), Command: command, Now: now}
	if err = v.adapter.AuthorizeHierarchyAttachment(ctx, tx, auth); err != nil {
		return zero, fmt.Errorf("hierarchy attachment authorization denied: %w", err)
	}
	if err = v.adapter.UpdateHierarchyEndpoint(ctx, tx, parent, command.ExpectedParentVersion, parentLinks); err != nil {
		return zero, fmt.Errorf("update hierarchy parent: %w", err)
	}
	if err = v.adapter.UpdateHierarchyEndpoint(ctx, tx, child, command.ExpectedChildVersion, childLinks); err != nil {
		return zero, fmt.Errorf("update hierarchy child: %w", err)
	}
	result := contract4linkage.HierarchyAttachmentResult{SpaceID: command.SpaceID, Parent: command.Parent, Child: command.Child, RequestID: command.RequestID, Fingerprint: fingerprint}
	if result.AuditID, err = v.adapter.AuditHierarchyAttachment(ctx, tx, auth, result); err != nil {
		return zero, fmt.Errorf("audit hierarchy attachment: %w", err)
	}
	if result.AuditID == "" {
		return zero, errors.New("hierarchy attachment audit returned an empty ID")
	}
	if err = v.adapter.StoreAttachmentReplay(ctx, tx, result); err != nil {
		return zero, fmt.Errorf("store hierarchy replay: %w", err)
	}
	return result, nil
}

func (v HierarchyAttachmentFacade) loadEndpoint(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, ref dbo4linkage.ItemRef) (contract4linkage.HierarchyEndpoint, error) {
	endpoint, err := v.adapter.LoadHierarchyEndpoint(ctx, tx, spaceID, ref)
	if err != nil {
		return contract4linkage.HierarchyEndpoint{}, err
	}
	if endpoint.SpaceID != spaceID || endpoint.Ref != ref {
		return contract4linkage.HierarchyEndpoint{}, errors.New("adapter returned a different hierarchy endpoint")
	}
	if err = endpoint.Linkage.Validate(); err != nil {
		return contract4linkage.HierarchyEndpoint{}, fmt.Errorf("invalid persisted linkage: %w", err)
	}
	return endpoint, nil
}

func (v HierarchyAttachmentFacade) rejectCycle(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, parent contract4linkage.HierarchyEndpoint, childRef dbo4linkage.ItemRef) error {
	seen := map[dbo4linkage.ItemRef]bool{}
	for current := parent; ; {
		if current.Ref == childRef {
			return ErrHierarchyCycle
		}
		if seen[current.Ref] {
			return fmt.Errorf("%w: persisted parent chain is cyclic", ErrHierarchyCycle)
		}
		seen[current.Ref] = true
		parentRef, multipleParents := parentStructuralParent(current.Linkage)
		if multipleParents {
			return ErrHierarchyCorrupt
		}
		if parentRef == nil {
			return nil
		}
		if *parentRef == parent.Ref {
			return fmt.Errorf("%w: attachment makes parent its own descendant", ErrHierarchyCycle)
		}
		next, err := v.loadEndpoint(ctx, tx, spaceID, *parentRef)
		if err != nil {
			return fmt.Errorf("load hierarchy ancestor: %w", err)
		}
		current = next
	}
}

// parentStructuralParent returns the one exact standard parent edge. A corrupt
// endpoint with several parents is deliberately treated as attached, so the
// generic facade never writes through ambiguity.
func parentStructuralParent(links dbo4linkage.WithRelatedAndIDs) (*dbo4linkage.ItemRef, bool) {
	var parent *dbo4linkage.ItemRef
	for extID, collections := range links.Related {
		for collection, items := range collections {
			for itemID, item := range items {
				if item != nil && item.RolesOfItem[dbo4linkage.RelationshipRoleParent] != nil && item.RolesToItem[dbo4linkage.RelationshipRoleChild] != nil {
					ref := dbo4linkage.ItemRef{ExtID: coretypes.ExtID(extID), Collection: collection, ItemID: itemID}
					if parent != nil {
						return parent, true
					}
					parent = &ref
				}
			}
		}
	}
	return parent, false
}

func hierarchyRelation(links dbo4linkage.WithRelatedAndIDs, ref dbo4linkage.ItemRef) *dbo4linkage.RelatedItem {
	item := dbo4linkage.GetRelatedItemByRef(links.Related, ref, false)
	if item == nil {
		return nil
	}
	if item.RolesOfItem[dbo4linkage.RelationshipRoleParent] != nil || item.RolesOfItem[dbo4linkage.RelationshipRoleChild] != nil || item.RolesToItem[dbo4linkage.RelationshipRoleParent] != nil || item.RolesToItem[dbo4linkage.RelationshipRoleChild] != nil {
		return item
	}
	return nil
}

func cloneLinks(links dbo4linkage.WithRelatedAndIDs) (dbo4linkage.WithRelatedAndIDs, error) {
	b, err := json.Marshal(links)
	if err != nil {
		return dbo4linkage.WithRelatedAndIDs{}, err
	}
	var clone dbo4linkage.WithRelatedAndIDs
	if err = json.Unmarshal(b, &clone); err != nil {
		return dbo4linkage.WithRelatedAndIDs{}, err
	}
	return clone, nil
}

func hierarchyFingerprint(actorID string, command dto4linkage.HierarchyAttachmentCommand) string {
	// Use unambiguous NUL separators; all command validation rejects malformed
	// refs/request IDs before this is called.
	payload := actorID + "\x00" + string(command.SpaceID) + "\x00" + command.Parent.ID() + "\x00" + command.Child.ID() + "\x00" + fmt.Sprintf("%d\x00%d", command.ExpectedParentVersion, command.ExpectedChildVersion)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}
