package dto4linkage

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

func TestHierarchyAttachmentCommand_Validate(t *testing.T) {
	valid := HierarchyAttachmentCommand{
		SpaceID:               "space_1",
		Parent:                dbo4linkage.NewItemRefSameSpace("contactus", "contacts", "c1"),
		Child:                 dbo4linkage.NewItemRefSameSpace("contactus", "contacts", "c2"),
		ExpectedParentVersion: 1,
		ExpectedChildVersion:  2,
		RequestID:             "req-123",
	}

	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}

	// Invalid SpaceID
	badSpace := valid
	badSpace.SpaceID = ""
	if err := badSpace.Validate(); err == nil || !strings.Contains(err.Error(), "spaceID") {
		t.Fatalf("expected spaceID error, got: %v", err)
	}

	// Invalid Parent ref
	badParent := valid
	badParent.Parent.ExtID = ""
	if err := badParent.Validate(); err == nil || !strings.Contains(err.Error(), "parent") {
		t.Fatalf("expected parent error, got: %v", err)
	}

	// Parent has space item separator
	badParentSep := valid
	badParentSep.Parent.ItemID = "item@space2"
	if err := badParentSep.Validate(); err == nil || !strings.Contains(err.Error(), "parent.itemID") {
		t.Fatalf("expected parent.itemID error, got: %v", err)
	}

	// Invalid Child ref
	badChild := valid
	badChild.Child.ExtID = ""
	if err := badChild.Validate(); err == nil || !strings.Contains(err.Error(), "child") {
		t.Fatalf("expected child error, got: %v", err)
	}

	// Child has space item separator
	badChildSep := valid
	badChildSep.Child.ItemID = "item@space2"
	if err := badChildSep.Validate(); err == nil || !strings.Contains(err.Error(), "child.itemID") {
		t.Fatalf("expected child.itemID error, got: %v", err)
	}

	// Parent == Child
	sameRef := valid
	sameRef.Child = sameRef.Parent
	if err := sameRef.Validate(); err == nil || !strings.Contains(err.Error(), "must differ from parent") {
		t.Fatalf("expected must differ error, got: %v", err)
	}

	// Expected versions negative
	badParentVer := valid
	badParentVer.ExpectedParentVersion = -1
	if err := badParentVer.Validate(); err == nil || !strings.Contains(err.Error(), "expectedVersion") {
		t.Fatalf("expected expectedVersion error, got: %v", err)
	}

	badChildVer := valid
	badChildVer.ExpectedChildVersion = -1
	if err := badChildVer.Validate(); err == nil || !strings.Contains(err.Error(), "expectedVersion") {
		t.Fatalf("expected expectedVersion error, got: %v", err)
	}

	// RequestID empty
	badReqID := valid
	badReqID.RequestID = "   "
	if err := badReqID.Validate(); err == nil || !strings.Contains(err.Error(), "requestID") {
		t.Fatalf("expected requestID error, got: %v", err)
	}

	// RequestID untrimmed
	badReqUntrimmed := valid
	badReqUntrimmed.RequestID = " req-1 "
	if err := badReqUntrimmed.Validate(); err == nil || !strings.Contains(err.Error(), "requestID") {
		t.Fatalf("expected untrimmed requestID error, got: %v", err)
	}

	// RequestID too long
	badReqLong := valid
	badReqLong.RequestID = strings.Repeat("x", 201)
	if err := badReqLong.Validate(); err == nil || !strings.Contains(err.Error(), "requestID") {
		t.Fatalf("expected long requestID error, got: %v", err)
	}
}

func TestSpaceLinkCommand_AdditionalBranches(t *testing.T) {
	valid := SpaceLinkCommand{
		SourceSpaceID: "family_1",
		TargetSpaceID: "circle_1",
		Action:        SpaceLinkActionAdd,
		Roles: SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleID("origin"),
			Target: dbo4linkage.RelationshipRoleID("circle"),
		},
	}

	// Empty sourceSpaceID
	c := valid
	c.SourceSpaceID = "  "
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "sourceSpaceID") {
		t.Fatalf("expected sourceSpaceID error, got: %v", err)
	}

	// Empty targetSpaceID
	c = valid
	c.TargetSpaceID = "  "
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "targetSpaceID") {
		t.Fatalf("expected targetSpaceID error, got: %v", err)
	}

	// Target equals Source
	c = valid
	c.TargetSpaceID = c.SourceSpaceID
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "must differ from sourceSpaceID") {
		t.Fatalf("expected differ error, got: %v", err)
	}

	// Unsupported action
	c = valid
	c.Action = "invalid_action"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "unsupported Space link action") {
		t.Fatalf("expected unsupported action error, got: %v", err)
	}

	// Action remove
	c = valid
	c.Action = SpaceLinkActionRemove
	if err := c.Validate(); err != nil {
		t.Fatalf("expected remove action to be valid, got: %v", err)
	}

	// SpaceLinkRolePair validation
	p := SpaceLinkRolePair{}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "sourceRole") {
		t.Fatalf("expected empty sourceRole error, got: %v", err)
	}

	p = SpaceLinkRolePair{Source: " role "}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "leading or trailing whitespace") {
		t.Fatalf("expected whitespace sourceRole error, got: %v", err)
	}

	p = SpaceLinkRolePair{Source: "origin"}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "targetRole") {
		t.Fatalf("expected empty targetRole error, got: %v", err)
	}

	p = SpaceLinkRolePair{Source: "origin", Target: " target "}
	if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "leading or trailing whitespace") {
		t.Fatalf("expected whitespace targetRole error, got: %v", err)
	}
}

func TestUpdateRelatedFieldRequest_Validate(t *testing.T) {
	req := UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.ItemRef{},
			},
		},
	}
	// Invalid relationship item roles command
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid RelationshipItemRolesCommand")
	}

	// Valid
	validReq := UpdateRelatedFieldRequest{}
	if err := validReq.Validate(); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
}

func TestUpdateItemRequest_Validate(t *testing.T) {
	req := UpdateItemRequest{SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space_1"}}
	// Invalid ItemRef
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid ItemRef")
	}

	// Invalid UpdateRelatedFieldRequest
	req.ItemRef = dbo4linkage.NewItemRefSameSpace("contactus", "contacts", "c1")
	req.UpdateRelatedFieldRequest = UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.ItemRef{},
			},
		},
	}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid related command")
	}

	// Missing or malformed spaceID is a 400, not a 500 from NewSpaceKey
	req.Related = nil
	for _, spaceID := range []coretypes.SpaceID{"", "bad-space"} {
		req.SpaceID = spaceID
		// apicore.DecodeRequestBody answers any Validate() failure with 400.
		if err := req.Validate(); !validation.IsValidationError(err) {
			t.Fatalf("spaceID=%q: expected a validation error, got: %v", spaceID, err)
		}
	}

	// Valid
	req.SpaceID = "space_1"
	if err := req.Validate(); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
}

func TestUpdateRelatedRequest_Validate(t *testing.T) {
	req := UpdateRelatedRequest{}
	// Invalid SpaceItemRequest
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid SpaceItemRequest")
	}

	// Valid SpaceItemRequest, invalid ModuleCollectionRef
	req.SpaceItemRequest = dto4spaceus.SpaceItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{
			SpaceID: "space_1",
		},
		ID: "item1",
	}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid ModuleCollectionRef")
	}

	// Valid ModuleCollectionRef, invalid UpdateRelatedFieldRequest
	req.ModuleCollectionRef = coretypes.ModuleCollectionRef{
		ModuleID:   "contactus",
		Collection: "contacts",
	}
	req.UpdateRelatedFieldRequest = UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.ItemRef{},
			},
		},
	}
	if err := req.Validate(); err == nil {
		t.Fatal("expected error on invalid UpdateRelatedFieldRequest")
	}

	// Valid
	req.Related = nil
	if err := req.Validate(); err != nil {
		t.Fatalf("expected valid, got: %v", err)
	}
}
