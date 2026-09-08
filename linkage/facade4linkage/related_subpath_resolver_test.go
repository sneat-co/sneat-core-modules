package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

type capturingSubPathResolver struct {
	called  int
	request RelatedSubPathUpdateRequest
	updates []record.Updates
	err     error
}

func (v *capturingSubPathResolver) PlanRelatedSubPathUpdate(_ context.Context, _ dal.ReadwriteTransaction, request RelatedSubPathUpdateRequest) ([]record.Updates, error) {
	v.called++
	v.request = request
	return v.updates, v.err
}

func sourceSubPathCommand(itemID string) (dbo4linkage.ItemRef, dbo4linkage.RelationshipItemRolesCommand) {
	object := coretypes.NewFullItemRef("debtus", "sourceObligations", "family1", "debt1")
	target := coretypes.NewFullItemRef("listus", "lists", "family1", itemID)
	target.SubPath = "/items/@id=todo1"
	return object, dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: target,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []string{"source"}, RolesToItem: []string{"todo"}},
	}
}

func TestUpdateRelatedItemTxDispatchesExactSubPathWithoutParentFallback(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	want := []record.Updates{{}}
	resolver := &capturingSubPathResolver{updates: want}
	ctx := WithRelatedSubPathResolver(context.Background(), resolver)
	got, err := UpdateRelatedItemTx(ctx, nil, time.Unix(1, 0).UTC(), "user1", "family1", object, command)
	if err != nil {
		t.Fatal(err)
	}
	if resolver.called != 1 || resolver.request.RelatedItemRef != command.ItemRef {
		t.Fatalf("resolver call=%d request=%+v", resolver.called, resolver.request)
	}
	if resolver.request.ReciprocalCommand.ItemRef != object || resolver.request.ReciprocalCommand.Add.RolesOfItem[0] != "todo" || resolver.request.ReciprocalCommand.Add.RolesToItem[0] != "source" {
		t.Fatalf("reciprocal=%+v", resolver.request.ReciprocalCommand)
	}
	if len(got) != len(want) {
		t.Fatalf("updates=%v", got)
	}
}

func TestUpdateRelatedItemTxRejectsSubPathWithoutResolver(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	_, err := UpdateRelatedItemTx(context.Background(), nil, time.Time{}, "user1", "family1", object, command)
	if err == nil {
		t.Fatal("subpath fell through to parent record")
	}
}

func TestUpdateRelatedItemTxRejectsCrossSpaceBeforeSubPathResolver(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	command.ItemRef.ItemID = "todo@other-space"
	resolver := new(capturingSubPathResolver)
	_, err := UpdateRelatedItemTx(WithRelatedSubPathResolver(context.Background(), resolver), nil, time.Time{}, "user1", "family1", object, command)
	if err == nil || resolver.called != 0 {
		t.Fatalf("err=%v resolver calls=%d", err, resolver.called)
	}
}

func TestUpdateRelatedItemTxPropagatesOwnerResolverError(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	want := errors.New("embedded item is source-managed")
	resolver := &capturingSubPathResolver{err: want}
	_, err := UpdateRelatedItemTx(WithRelatedSubPathResolver(context.Background(), resolver), nil, time.Time{}, "user1", "family1", object, command)
	if !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}

func TestUpdateRelationshipsInRelatedItemsPreservesExactSubPath(t *testing.T) {
	_, command := sourceSubPathCommand("todo")
	source := new(dbo4linkage.WithRelatedAndIDs)
	if _, err := source.AddRelationshipAndID(time.Unix(1, 0).UTC(), "user1", "family1", command); err != nil {
		t.Fatal(err)
	}
	target := new(dbo4linkage.WithRelatedAndIDs)
	if err := UpdateRelationshipsInRelatedItems(time.Unix(2, 0).UTC(), "user1", "family1", target, source.Related); err != nil {
		t.Fatal(err)
	}
	child := dbo4linkage.GetRelatedItemByRef(target.Related, command.ItemRef, false)
	if child == nil || len(child.RolesToItem) == 0 {
		t.Fatalf("exact subpath relationship missing: %+v", target.Related)
	}
	parent := command.ItemRef
	parent.SubPath = ""
	parentItem := dbo4linkage.GetRelatedItemByRef(target.Related, parent, false)
	if parentItem == nil || len(parentItem.RolesOfItem) != 0 || len(parentItem.RolesToItem) != 0 {
		t.Fatalf("roleless parent container became a relationship: %+v", parentItem)
	}
}

func TestCallerSuppliedSubPathFailsClosed(t *testing.T) {
	_, command := sourceSubPathCommand("todo")
	if err := ValidateCallerSuppliedItemRef("family1", command.ItemRef); err == nil {
		t.Fatal("caller-supplied embedded path was accepted")
	}
}

func TestCallerSuppliedRelatedMapSubPathFailsClosed(t *testing.T) {
	_, command := sourceSubPathCommand("todo")
	related := make(dbo4linkage.RelatedModules)
	dbo4linkage.GetRelatedItemByRef(related, command.ItemRef, true)
	if err := ValidateCallerSuppliedRelatedRefs("family1", related); err == nil {
		t.Fatal("caller-supplied embedded path in related map was accepted")
	}
}

func TestUpdateRelatedItemTxValidatesBeforeDispatch(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	command.ItemRef.ExtID = ""
	resolver := new(capturingSubPathResolver)
	_, err := UpdateRelatedItemTx(WithRelatedSubPathResolver(context.Background(), resolver), nil, time.Time{}, "user1", "family1", object, command)
	if err == nil || resolver.called != 0 {
		t.Fatalf("err=%v resolver calls=%d", err, resolver.called)
	}
}

func TestUpdateRelatedItemTxRejectsSpacelessSubPath(t *testing.T) {
	object, command := sourceSubPathCommand("todo")
	command.ItemRef.ItemID = "todo@"
	resolver := new(capturingSubPathResolver)
	_, err := UpdateRelatedItemTx(WithRelatedSubPathResolver(context.Background(), resolver), nil, time.Time{}, "user1", "family1", object, command)
	if err == nil || resolver.called != 0 {
		t.Fatalf("err=%v resolver calls=%d", err, resolver.called)
	}
}
