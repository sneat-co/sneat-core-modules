package facade4linkage

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type hierarchyTestAdapter struct {
	endpoints map[dbo4linkage.ItemRef]contract4linkage.HierarchyEndpoint
	replays   map[string]contract4linkage.HierarchyAttachmentResult
	updates   int
}

func newHierarchyTestAdapter(refs ...dbo4linkage.ItemRef) *hierarchyTestAdapter {
	v := &hierarchyTestAdapter{endpoints: map[dbo4linkage.ItemRef]contract4linkage.HierarchyEndpoint{}, replays: map[string]contract4linkage.HierarchyAttachmentResult{}}
	for _, ref := range refs {
		v.endpoints[ref] = contract4linkage.HierarchyEndpoint{
			SpaceID: "room", Ref: ref,
			Linkage: dbo4linkage.WithRelatedAndIDs{WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}},
		}
	}
	return v
}

func (v *hierarchyTestAdapter) LoadHierarchyEndpoint(_ context.Context, _ dal.ReadwriteTransaction, _ coretypes.SpaceID, ref dbo4linkage.ItemRef) (contract4linkage.HierarchyEndpoint, error) {
	endpoint, ok := v.endpoints[ref]
	if !ok {
		return contract4linkage.HierarchyEndpoint{}, fmt.Errorf("not found")
	}
	return endpoint, nil
}
func (*hierarchyTestAdapter) AuthorizeHierarchyAttachment(context.Context, dal.ReadwriteTransaction, contract4linkage.HierarchyAttachmentAuthorizationRequest) error {
	return nil
}
func (v *hierarchyTestAdapter) UpdateHierarchyEndpoint(_ context.Context, _ dal.ReadwriteTransaction, endpoint contract4linkage.HierarchyEndpoint, expected int, links dbo4linkage.WithRelatedAndIDs) error {
	if endpoint.Version != expected {
		return ErrHierarchyVersionConflict
	}
	endpoint.Linkage = links
	endpoint.Version++
	v.endpoints[endpoint.Ref] = endpoint
	v.updates++
	return nil
}
func (v *hierarchyTestAdapter) LoadAttachmentReplay(_ context.Context, _ dal.ReadwriteTransaction, _ coretypes.SpaceID, id string) (*contract4linkage.HierarchyAttachmentResult, error) {
	if result, ok := v.replays[id]; ok {
		return &result, nil
	}
	return nil, nil
}
func (v *hierarchyTestAdapter) StoreAttachmentReplay(_ context.Context, _ dal.ReadwriteTransaction, result contract4linkage.HierarchyAttachmentResult) error {
	v.replays[result.RequestID] = result
	return nil
}
func (*hierarchyTestAdapter) AuditHierarchyAttachment(_ context.Context, _ dal.ReadwriteTransaction, _ contract4linkage.HierarchyAttachmentAuthorizationRequest, result contract4linkage.HierarchyAttachmentResult) (string, error) {
	return "audit:" + result.RequestID, nil
}

func hierarchyRef(id string) dbo4linkage.ItemRef {
	return dbo4linkage.NewItemRefSameSpace("calendarius", "happenings", id)
}
func hierarchyCommand(parent, child dbo4linkage.ItemRef, parentVersion, childVersion int, requestID string) dto4linkage.HierarchyAttachmentCommand {
	return dto4linkage.HierarchyAttachmentCommand{SpaceID: "room", Parent: parent, Child: child, ExpectedParentVersion: parentVersion, ExpectedChildVersion: childVersion, RequestID: requestID}
}

func TestHierarchyAttachmentFacade_RealTransactionAndReplay(t *testing.T) {
	parent, child := hierarchyRef("parent"), hierarchyRef("child")
	adapter := newHierarchyTestAdapter(parent, child)
	linker := NewHierarchyAttachmentFacade(adapter)
	linker.now = func() time.Time { return time.Date(2026, 8, 14, 0, 0, 0, 0, time.UTC) }
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()), "organizer")
	result, err := linker.Apply(ctx, hierarchyCommand(parent, child, 0, 0, "r1"))
	if err != nil {
		t.Fatal(err)
	}
	if result.AuditID != "audit:r1" || adapter.updates != 2 {
		t.Fatalf("result=%+v updates=%d", result, adapter.updates)
	}
	childEdge := dbo4linkage.GetRelatedItemByRef(adapter.endpoints[child].Linkage.Related, parent, false)
	if childEdge == nil || childEdge.RolesOfItem[dbo4linkage.RelationshipRoleParent] == nil || childEdge.RolesToItem[dbo4linkage.RelationshipRoleChild] == nil {
		t.Fatalf("missing reciprocal child edge: %+v", childEdge)
	}
	parentEdge := dbo4linkage.GetRelatedItemByRef(adapter.endpoints[parent].Linkage.Related, child, false)
	if parentEdge == nil || parentEdge.RolesOfItem[dbo4linkage.RelationshipRoleChild] == nil || parentEdge.RolesToItem[dbo4linkage.RelationshipRoleParent] == nil {
		t.Fatalf("missing reciprocal parent edge: %+v", parentEdge)
	}
	if _, err = linker.Apply(ctx, hierarchyCommand(parent, child, 0, 0, "r1")); err != nil {
		t.Fatalf("identical replay: %v", err)
	}
	if adapter.updates != 2 {
		t.Fatalf("replay mutated endpoints: %d", adapter.updates)
	}
	if _, err = linker.Apply(ctx, hierarchyCommand(parent, child, 1, 1, "r1")); !errors.Is(err, ErrHierarchyReplayConflict) {
		t.Fatalf("requestID conflict = %v", err)
	}
	if _, err = linker.Apply(ctx, hierarchyCommand(parent, child, 1, 1, "r2")); !errors.Is(err, ErrHierarchyAlreadyAttached) {
		t.Fatalf("second attachment = %v", err)
	}
}

func TestHierarchyAttachmentFacade_RejectsCycleAndStaleVersionsWithoutMutation(t *testing.T) {
	a, b, c, d := hierarchyRef("a"), hierarchyRef("b"), hierarchyRef("c"), hierarchyRef("d")
	adapter := newHierarchyTestAdapter(a, b, c, d)
	linker := NewHierarchyAttachmentFacade(adapter)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()), "organizer")
	if _, err := linker.Apply(ctx, hierarchyCommand(a, b, 0, 0, "ab")); err != nil {
		t.Fatal(err)
	}
	if _, err := linker.Apply(ctx, hierarchyCommand(b, c, 1, 0, "bc")); err != nil {
		t.Fatal(err)
	}
	before := adapter.updates
	if _, err := linker.Apply(ctx, hierarchyCommand(c, a, 1, 1, "ca")); !errors.Is(err, ErrHierarchyCycle) {
		t.Fatalf("cycle = %v", err)
	}
	if _, err := linker.Apply(ctx, hierarchyCommand(c, d, 0, 0, "stale")); !errors.Is(err, ErrHierarchyVersionConflict) {
		t.Fatalf("stale = %v", err)
	}
	if adapter.updates != before {
		t.Fatalf("failed requests mutated endpoints: %d -> %d", before, adapter.updates)
	}
}

// A deliberately permissive owner fake returns an endpoint whose identity does
// not match the requested typed ref. The generic facade must reject it before
// the fake is ever allowed to record a write.
func TestHierarchyAttachmentFacade_RejectsPermissiveAdapterEndpoint(t *testing.T) {
	parent, child := hierarchyRef("parent"), hierarchyRef("child")
	adapter := newHierarchyTestAdapter(parent, child)
	adapter.endpoints[parent] = contract4linkage.HierarchyEndpoint{SpaceID: "wrong", Ref: child}
	linker := NewHierarchyAttachmentFacade(adapter)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()), "organizer")
	if _, err := linker.Apply(ctx, hierarchyCommand(parent, child, 0, 0, "r1")); err == nil {
		t.Fatal("permissive adapter endpoint was accepted")
	}
	if adapter.updates != 0 {
		t.Fatalf("failure mutated %d endpoint(s)", adapter.updates)
	}
}
