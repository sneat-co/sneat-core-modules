package dbo4linkage

import (
	"net/url"
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/acl/dbo4acl"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
)

func TestItemRefConstructorsAndShortRef(t *testing.T) {
	ref := NewItemRefSameSpace("contactus", "contacts", "c1")
	if ref.ExtID != "contactus" || ref.Collection != "contacts" || ref.ItemID != "c1" {
		t.Fatalf("unexpected ref: %+v", ref)
	}

	refFull := NewFullItemRef("contactus", "contacts", "space1", "c1")
	if refFull.ExtID != "contactus" || refFull.Collection != "contacts" || refFull.ItemID != "c1@space1" {
		t.Fatalf("unexpected refFull: %+v", refFull)
	}

	s1 := ShortSpaceModuleItemRef{ID: ""}
	if err := s1.Validate(); err == nil {
		t.Error("expected error for empty ID")
	}

	s2 := ShortSpaceModuleItemRef{ID: "   "}
	if err := s2.Validate(); err == nil {
		t.Error("expected error for whitespace ID")
	}

	sir1 := SpaceItemRef{SpaceID: ""}
	if err := sir1.Validate(); err == nil {
		t.Error("expected error for empty SpaceID")
	}
	sir2 := SpaceItemRef{SpaceID: "s1", ItemRef: ItemRef{ExtID: ""}}
	if err := sir2.Validate(); err == nil {
		t.Error("expected error for invalid ItemRef")
	}
	sir3 := SpaceItemRef{SpaceID: "s1", ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}}
	if err := sir3.Validate(); err != nil {
		t.Errorf("unexpected error for valid SpaceItemRef: %v", err)
	}
}

func TestRolesCommandAndRelationshipItemRolesCommand(t *testing.T) {
	cmd1 := RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Add:     &RolesCommand{},
	}
	if err := cmd1.Validate(); err == nil {
		t.Error("expected error for empty Add roles")
	}

	cmd2 := RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Add:     &RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}},
		Remove:  &RolesCommand{},
	}
	if err := cmd2.Validate(); err == nil {
		t.Error("expected error for empty Remove roles")
	}

	cmd3 := RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Add:     &RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}},
		Remove:  &RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}},
	}
	if err := cmd3.Validate(); err == nil {
		t.Error("expected error for same role in add and remove rolesOfItem")
	}

	cmd4 := RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Add:     &RolesCommand{RolesToItem: []RelationshipRoleID{"r1"}},
		Remove:  &RolesCommand{RolesToItem: []RelationshipRoleID{"r1"}},
	}
	if err := cmd4.Validate(); err == nil {
		t.Error("expected error for same role in add and remove rolesToItem")
	}

	rcSpaces := &RolesCommand{RolesOfItem: []RelationshipRoleID{" r1 "}}
	if err := rcSpaces.Validate(); err == nil {
		t.Error("expected error for leading/trailing space in rolesOfItem")
	}

	rcDup := &RolesCommand{RolesOfItem: []RelationshipRoleID{"r1", "r1"}}
	if err := rcDup.Validate(); err == nil {
		t.Error("expected error for duplicate in rolesOfItem")
	}

	rcSpacesTo := &RolesCommand{RolesToItem: []RelationshipRoleID{" r1 "}}
	if err := rcSpacesTo.Validate(); err == nil {
		t.Error("expected error for leading/trailing space in rolesToItem")
	}

	rcDupTo := &RolesCommand{RolesToItem: []RelationshipRoleID{"r1", "r1"}}
	if err := rcDupTo.Validate(); err == nil {
		t.Error("expected error for duplicate in rolesToItem")
	}

	var rcNil *RolesCommand
	if err := rcNil.Validate(); err != nil {
		t.Errorf("unexpected error for nil RolesCommand: %v", err)
	}

	if opp := GetOppositeRole(""); opp != "" {
		t.Errorf("expected empty string for empty opposite role, got %q", opp)
	}
}

func TestWithRelatedAndIDsAndUserID(t *testing.T) {
	w1 := &WithRelatedAndIDsAndUserID{
		WithUserID: dbmodels.WithUserID{UserID: "   "},
	}
	if err := w1.Validate(); err == nil {
		t.Error("expected error for whitespace UserID")
	}

	w2 := &WithRelatedAndIDsAndUserID{
		WithUserID: dbmodels.WithUserID{UserID: "u1"},
		WithRelatedAndIDs: &WithRelatedAndIDs{
			WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{""}},
		},
	}
	if err := w2.Validate(); err == nil {
		t.Error("expected error for invalid WithRelatedAndIDs")
	}

	wNilWR := &WithRelatedAndIDsAndUserID{
		WithUserID: dbmodels.WithUserID{UserID: "u1"},
	}
	if err := wNilWR.Validate(); err != nil {
		t.Errorf("unexpected error for nil WithRelatedAndIDs: %v", err)
	}

	w3 := &WithRelatedAndIDsAndUserID{
		WithUserID: dbmodels.WithUserID{UserID: "u1"},
		WithRelatedAndIDs: &WithRelatedAndIDs{
			WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{"-"}},
		},
		ACL: &dbo4acl.ACL{
			Users: map[string]dbo4acl.Permissions{
				"": nil,
			},
		},
	}
	if err := w3.Validate(); err == nil {
		t.Error("expected error for invalid ACL")
	}

	w4 := &WithRelatedAndIDsAndUserID{
		WithUserID: dbmodels.WithUserID{UserID: "u1"},
		WithRelatedAndIDs: &WithRelatedAndIDs{
			WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{"-"}},
		},
		ACL: &dbo4acl.ACL{
			Users: map[string]dbo4acl.Permissions{
				"u2": {
					"view": with.CreatedFields{
						CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
						CreatedByField: with.CreatedByField{CreatedBy: "admin"},
					},
				},
			},
		},
	}
	if err := w4.Validate(); err != nil {
		t.Errorf("unexpected error for valid WithRelatedAndIDsAndUserID: %v", err)
	}
}

func TestRelatedSubpathsBranches(t *testing.T) {
	ref := ItemRef{ExtID: "listus", Collection: "lists", ItemID: "list-1", SubPath: "/items/@id=one"}
	var v WithRelated

	// 1. Command that causes no changes (remove non-existent role)
	noChangesCmd := RelationshipItemRolesCommand{
		ItemRef: ref,
		Remove:  &RolesCommand{RolesOfItem: []RelationshipRoleID{"nonexistent"}},
	}
	updates, err := v.processSubPathCommand(time.Now(), "user1", noChangesCmd, false)
	if err != nil || updates != nil {
		t.Fatalf("expected nil, nil for no-change command, got updates=%v err=%v", updates, err)
	}

	// 2. Add subpath item
	addCmd := RelationshipItemRolesCommand{
		ItemRef: ref,
		Add:     &RolesCommand{RolesOfItem: []RelationshipRoleID{"source"}},
	}
	updates, err = v.processSubPathCommand(time.Now(), "user1", addCmd, false)
	if err != nil || len(updates) == 0 {
		t.Fatalf("expected updates for adding subpath, got updates=%v err=%v", updates, err)
	}

	// 3. Remove that subpath role, leading to child == nil
	remCmd := RelationshipItemRolesCommand{
		ItemRef: ref,
		Remove:  &RolesCommand{RolesOfItem: []RelationshipRoleID{"source"}},
	}
	updates, err = v.processSubPathCommand(time.Now(), "user1", remCmd, false)
	if err != nil || len(updates) == 0 {
		t.Fatalf("expected updates for removing subpath role, got updates=%v err=%v", updates, err)
	}
}

func TestWithRelatedAndIDsValidationBranches(t *testing.T) {
	var wr WithRelatedAndIDs
	if wr.RelatedAndIDs() != &wr {
		t.Error("RelatedAndIDs should return receiver")
	}

	wIDs1 := WithRelatedIDs{RelatedIDs: []string{""}}
	if err := wIDs1.Validate(); err == nil {
		t.Error("expected error for empty relatedID in WithRelatedIDs")
	}

	wIDs2 := WithRelatedIDs{RelatedIDs: []string{" spaced "}}
	if err := wIDs2.Validate(); err == nil {
		t.Error("expected error for spaces in relatedID in WithRelatedIDs")
	}

	// withRelated.ValidateRelated returns error
	badWR := WithRelated{Related: RelatedModules{"": {}}}
	if err := ValidateRelatedAndRelatedIDs(badWR, []string{"-"}); err == nil {
		t.Error("expected error for bad withRelated in ValidateRelatedAndRelatedIDs")
	}

	// len(withRelated.Related) == 0 && len(relatedIDs) == 0
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, nil); err == nil {
		t.Error("expected error for empty relatedIDs and empty related")
	}

	// len(withRelated.Related) > 0 && len(relatedIDs) == 0
	nonEmptyWR := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": &RelatedItem{}}}}}
	if err := ValidateRelatedAndRelatedIDs(nonEmptyWR, nil); err == nil {
		t.Error("expected error for missing relatedIDs")
	}

	// relatedIDs[0] is not '*' or '-'
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"invalid"}); err == nil {
		t.Error("expected error for bad first relatedID")
	}

	// relatedIDs[1:] has empty string
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", ""}); err == nil {
		t.Error("expected error for empty string in relatedIDs[1:]")
	}

	// relatedIDs[1:] has suffix '.*'
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "prefix.*"}); err != nil {
		t.Errorf("unexpected error for suffix .*: %v", err)
	}

	// relatedIDs[1:] invalid url query
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "%zz"}); err == nil {
		t.Error("expected error for bad url query in relatedIDs")
	}

	// len(relatedIDValues) == 1: parts != 2
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "m=a=b"}); err == nil {
		t.Error("expected error for parts != 2")
	}

	// len(relatedIDValues) == 1: parts[0] is neither 'm' nor 's'
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "x=1"}); err == nil {
		t.Error("expected error for invalid key")
	}

	// len(relatedIDValues) == 1: parts[0] == 'm', but invalid record ID (spaces)
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "m=   "}); err == nil {
		t.Error("expected error for invalid module record id")
	}

	// len(relatedIDValues) == 3: parts invalid
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "x=1&c=2&s=3"}); err == nil {
		t.Error("expected error for 1st part not m=")
	}
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "m=1&x=2&s=3"}); err == nil {
		t.Error("expected error for 2nd part not c=")
	}
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "m=1&c=2&x=3"}); err == nil {
		t.Error("expected error for 3rd part not s=")
	}

	// case 4, 5: NewItemRefFromQueryString error (e.g. invalid)
	// NewItemRefFromQueryString errors if values have missing fields or invalid keys
	// A 4-part query without 'm':
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", "a=1&b=2&c=3&d=4"}); err == nil {
		t.Error("expected error for NewItemRefFromQueryString failure")
	}

	// 5 parts and missing subpath
	// 5 params: m, c, s, i, extra -> subpath is empty
	vals5NoSubpath := url.Values{"m": {"m1"}, "c": {"c1"}, "s": {"s1"}, "i": {"i1"}, "extra": {"v"}}
	if err := ValidateRelatedAndRelatedIDs(WithRelated{}, []string{"-", vals5NoSubpath.Encode()}); err == nil {
		t.Error("expected error for missing subpath in 5-param relatedID")
	}

	// Subpath selects missing subpath
	vals5MissingSubpath := url.Values{"m": {"m1"}, "c": {"c1"}, "s": {"s1"}, "i": {"i1"}, "p": {"/items/@id=missing"}}
	wrWithParent := WithRelated{Related: RelatedModules{
		"m1": {"c1": {"i1@s1": &RelatedItem{}}},
	}}
	if err := ValidateRelatedAndRelatedIDs(wrWithParent, []string{"-", vals5MissingSubpath.Encode()}); err == nil {
		t.Error("expected error for missing subpath")
	}

	// 4 parts: missing module value in Related
	vals4 := url.Values{"m": {"m1"}, "c": {"c1"}, "s": {"s1"}, "i": {"i1"}}
	if err := ValidateRelatedAndRelatedIDs(WithRelated{Related: RelatedModules{}}, []string{"-", vals4.Encode()}); err == nil {
		t.Error("expected error for missing module")
	}

	// 4 parts: missing collection value in Related
	if err := ValidateRelatedAndRelatedIDs(WithRelated{Related: RelatedModules{"m1": RelatedCollections{}}}, []string{"-", vals4.Encode()}); err == nil {
		t.Error("expected error for missing collection")
	}

	// 4 parts: missing item value in Related
	if err := ValidateRelatedAndRelatedIDs(WithRelated{Related: RelatedModules{"m1": RelatedCollections{"c1": RelatedItems{}}}}, []string{"-", vals4.Encode()}); err == nil {
		t.Error("expected error for missing item")
	}

	// WithRelatedAndIDs.Validate returns error when WithRelatedIDs is invalid
	badWRAI := &WithRelatedAndIDs{WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{""}}}
	if err := badWRAI.Validate(); err == nil {
		t.Error("expected error from WithRelatedAndIDs.Validate")
	}
}

func TestWithRelatedBranches(t *testing.T) {
	// GetRelatedItemByRef: !createIfMissing && len(relatedItems) == 0
	rmEmptyItems := RelatedModules{"m1": RelatedCollections{"c1": RelatedItems{}}}
	if res := GetRelatedItemByRef(rmEmptyItems, ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, false); res != nil {
		t.Error("expected nil for empty relatedItems")
	}

	// GetRelatedItemByRef: child == nil && createIfMissing on existing item with nil SubPaths
	parentItem := NewRelatedItem()
	rmParent := RelatedModules{"m1": RelatedCollections{"c1": {"i1": parentItem}}}
	childItem := GetRelatedItemByRef(rmParent, ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1", SubPath: "/p"}, true)
	if childItem == nil || parentItem.SubPaths["/p"] != childItem {
		t.Errorf("expected child item created on existing parent, got %v", childItem)
	}

	// GetRelatedItemByRef: createIfMissing on nil map with SubPath
	var nilRM RelatedModules
	childFromNil := GetRelatedItemByRef(nilRM, ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1", SubPath: "/p"}, true)
	if childFromNil == nil {
		t.Error("expected child from nilRM")
	}

	// RelatedItem.String()
	var nilRI *RelatedItem
	if s := nilRI.String(); s != "nil" {
		t.Errorf("expected 'nil', got %q", s)
	}
	nonNilRI := &RelatedItem{}
	if s := nonNilRI.String(); s == "" || s == "nil" {
		t.Errorf("unexpected string representation: %q", s)
	}

	// RelatedItem.Validate():
	// 1. empty subpath
	riBadPath := &RelatedItem{SubPaths: map[string]*RelatedItem{"": {}}}
	if err := riBadPath.Validate(); err == nil {
		t.Error("expected error for empty subpath")
	}
	// 2. nested subpaths in child
	riNested := &RelatedItem{SubPaths: map[string]*RelatedItem{
		"/items/@id=one": {SubPaths: map[string]*RelatedItem{"/sub": {}}},
	}}
	if err := riNested.Validate(); err == nil {
		t.Error("expected error for nested subpath")
	}
	// 3. child.Validate() returns error (e.g. child has invalid role)
	riChildErr := &RelatedItem{SubPaths: map[string]*RelatedItem{
		"/items/@id=one": {RolesOfItem: RelationshipRoles{"": nil}},
	}}
	if err := riChildErr.Validate(); err == nil {
		t.Error("expected error for invalid child")
	}
	// 4. validateRelationships empty key
	riEmptyRoleKey := &RelatedItem{RolesOfItem: RelationshipRoles{" ": nil}}
	if err := riEmptyRoleKey.Validate(); err == nil {
		t.Error("expected error for empty role key")
	}
	// 5. validateRelationships nil details
	riNilRoleDetails := &RelatedItem{RolesOfItem: RelationshipRoles{"r1": nil}}
	if err := riNilRoleDetails.Validate(); err == nil {
		t.Error("expected error for nil role details")
	}
	// 6. validateRelationships invalid details
	riBadRoleDetails := &RelatedItem{RolesOfItem: RelationshipRoles{"r1": &RelationshipRole{
		CreatedField: with.CreatedField{Created: with.Created{By: "   "}},
	}}}
	if err := riBadRoleDetails.Validate(); err == nil {
		t.Error("expected error for bad Created in role details")
	}
	// 7. RolesToItem validation error
	riBadToItem := &RelatedItem{RolesToItem: RelationshipRoles{"": nil}}
	if err := riBadToItem.Validate(); err == nil {
		t.Error("expected error for bad RolesToItem")
	}

	// WithRelatedAndIDs.GetRelated()
	wraid := &WithRelatedAndIDs{}
	if wraid.GetRelated() != wraid {
		t.Error("GetRelated() should return self")
	}

	// WithRelated.Validate()
	wr := &WithRelated{}
	if err := wr.Validate(); err != nil {
		t.Errorf("unexpected error on empty WithRelated.Validate(): %v", err)
	}

	// validateWithSpaceID with match
	wrSpace := &WithRelated{
		Related: RelatedModules{"m1": {"c1": {"item1@space1": &RelatedItem{}}}},
	}
	if err := wrSpace.validateWithSpaceID("space1"); err == nil {
		t.Error("expected error for spaceID collision")
	}

	// ValidateWithKey: space bound key with spaceID collision
	spaceBoundKey := record.NewKeyWithParentAndID(
		record.NewKeyWithParentAndID(
			record.NewKeyWithID("spaces", "space1"),
			"ext", "m1"),
		"c1", "item1")
	if err := wrSpace.ValidateWithKey(spaceBoundKey); err == nil {
		t.Error("expected error from ValidateWithKey for space collision")
	}

	// RemoveRelatedItem:
	// ref.SubPath != "" and parent.SubPaths[ref.SubPath] == nil
	wrSubMissing := &WithRelated{
		Related: RelatedModules{"m1": {"c1": {"item1": &RelatedItem{SubPaths: map[string]*RelatedItem{}}}}},
	}
	upds := wrSubMissing.RemoveRelatedItem(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "item1", SubPath: "/missing"})
	if upds != nil {
		t.Errorf("expected nil updates for missing subpath, got %v", upds)
	}

	// len(relatedItems) == 0 in RemoveRelatedItem
	wrEmptyItems := &WithRelated{
		Related: RelatedModules{"m1": {"c1": RelatedItems{}}},
	}
	upds = wrEmptyItems.RemoveRelatedItem(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "item1"})
	if upds != nil {
		t.Errorf("expected nil updates for empty relatedItems, got %v", upds)
	}

	// item not found in relatedItems in RemoveRelatedItem
	wrNotFoundItem := &WithRelated{
		Related: RelatedModules{"m1": {"c1": {"other": &RelatedItem{}}}},
	}
	upds = wrNotFoundItem.RemoveRelatedItem(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "item1"})
	if upds != nil {
		t.Errorf("expected nil updates for not found item, got %v", upds)
	}

	// ValidateRelated:
	// extID == ""
	wrEmptyExt := &WithRelated{Related: RelatedModules{"": {"c1": {"i1": &RelatedItem{}}}}}
	if err := wrEmptyExt.ValidateRelated(nil); err == nil {
		t.Error("expected error for empty extID")
	}
	// collectionID == ""
	wrEmptyCol := &WithRelated{Related: RelatedModules{"m1": {"": {"i1": &RelatedItem{}}}}}
	if err := wrEmptyCol.ValidateRelated(nil); err == nil {
		t.Error("expected error for empty collectionID")
	}
	// itemID == ""
	wrEmptyItem := &WithRelated{Related: RelatedModules{"m1": {"c1": {"": &RelatedItem{}}}}}
	if err := wrEmptyItem.ValidateRelated(nil); err == nil {
		t.Error("expected error for empty itemID")
	}
	// itemID == "itemID"
	wrLiteralItemID := &WithRelated{Related: RelatedModules{"m1": {"c1": {"itemID": &RelatedItem{}}}}}
	if err := wrLiteralItemID.ValidateRelated(nil); err == nil {
		t.Error("expected error for 'itemID'")
	}
	// relatedItem.Validate() error
	wrBadItemVal := &WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": &RelatedItem{RolesOfItem: RelationshipRoles{"": nil}}}}}}
	if err := wrBadItemVal.ValidateRelated(nil); err == nil {
		t.Error("expected error for invalid relatedItem")
	}
	// validateID on subpath returns error
	wrWithSub := &WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": &RelatedItem{SubPaths: map[string]*RelatedItem{"/items/@id=one": {}}}}}}}
	errSub := wrWithSub.ValidateRelated(func(itemKey ItemRef) error {
		if itemKey.SubPath != "" {
			return validation.NewValidationError("subpath error")
		}
		return nil
	})
	if errSub == nil {
		t.Error("expected error from validateID on subpath")
	}
	// validateID on main item returns error
	errMain := wrWithSub.ValidateRelated(func(itemKey ItemRef) error {
		if itemKey.SubPath == "" {
			return validation.NewValidationError("main item error")
		}
		return nil
	})
	if errMain == nil {
		t.Error("expected error from validateID on main item")
	}

	// removeRolesFromRelatedItemWithOppositeRoles:
	// empty roles
	var wrRem WithRelated
	if upds := wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, RolesCommand{}, false); upds != nil {
		t.Error("expected nil updates for empty roles")
	}
	// relatedCollections == nil
	if upds := wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}}, false); upds != nil {
		t.Error("expected nil updates for missing module")
	}
	// relatedItems == nil
	wrRem.Related = RelatedModules{"m1": RelatedCollections{}}
	if upds := wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}}, false); upds != nil {
		t.Error("expected nil updates for missing collection")
	}
	// relatedItem == nil
	wrRem.Related["m1"]["c1"] = RelatedItems{}
	if upds := wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, RolesCommand{RolesOfItem: []RelationshipRoleID{"r1"}}, false); upds != nil {
		t.Error("expected nil updates for missing item")
	}

	// includeOppositeRoles == true:
	// RolesOfItem has parent -> appends child to RolesToItem
	// RolesToItem has child -> appends parent to RolesOfItem
	targetItem := &RelatedItem{
		RolesOfItem: RelationshipRoles{
			RelationshipRoleParent: &RelationshipRole{},
		},
		RolesToItem: RelationshipRoles{
			RelationshipRoleChild: &RelationshipRole{},
		},
	}
	wrRem.Related["m1"]["c1"]["i1"] = targetItem
	remCmdWithOpp1 := RolesCommand{
		RolesOfItem: []RelationshipRoleID{RelationshipRoleParent},
	}
	wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, remCmdWithOpp1, true)

	targetItem2 := &RelatedItem{
		RolesOfItem: RelationshipRoles{
			RelationshipRoleParent: &RelationshipRole{},
		},
		RolesToItem: RelationshipRoles{
			RelationshipRoleChild: &RelationshipRole{},
		},
	}
	if wrRem.Related == nil {
		wrRem.Related = RelatedModules{}
	}
	if wrRem.Related["m1"] == nil {
		wrRem.Related["m1"] = RelatedCollections{}
	}
	wrRem.Related["m1"]["c1"] = RelatedItems{"i1": targetItem2}
	remCmdWithOpp2 := RolesCommand{
		RolesToItem: []RelationshipRoleID{RelationshipRoleParent},
	}
	wrRem.removeRolesFromRelatedItemWithOppositeRoles(ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}, remCmdWithOpp2, true)

	if err := (RelationshipRole{}).Validate(); err != nil {
		t.Errorf("unexpected error for empty RelationshipRole: %v", err)
	}
}
