package dbo4linkage

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestReverseCommandValidity(t *testing.T) {
	ref := ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: "c1"}
	source := ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: "c2"}
	// Every shape of role list the validation rules distinguish.
	lists := [][]RelationshipRoleID{
		nil, {}, {"a"}, {"a", "b"}, {"a", "a"}, {""}, {" "}, {" a"}, {"a "}, {"b"}, {"a", ""},
	}
	var cases []*RolesCommand
	cases = append(cases, nil)
	for _, of := range lists {
		for _, to := range lists {
			cases = append(cases, &RolesCommand{RolesOfItem: of, RolesToItem: to})
		}
	}
	itemRefs := []ItemRef{ref, {}, {ExtID: "contactus", Collection: "contacts", ItemID: "c1@"}}
	checked, valid := 0, 0
	for _, itemRef := range itemRefs {
		for _, add := range cases {
			for _, remove := range cases {
				command := RelationshipItemRolesCommand{ItemRef: itemRef, Add: add, Remove: remove}
				name := fmt.Sprintf("%+v/%+v/%+v", itemRef, add, remove)
				reversed := ReverseRelationshipCommand(source, command)
				checked++
				if command.Validate() != nil {
					continue
				}
				valid++
				if err := reversed.Validate(); err != nil {
					t.Fatalf("%s: valid command has invalid reverse: %v", name, err)
				}
				if again := ReverseRelationshipCommand(itemRef, reversed); !reflect.DeepEqual(again, command) {
					t.Fatalf("%s: reverse is not an involution", name)
				}
			}
		}
	}
	if valid == 0 || valid == checked {
		t.Fatalf("degenerate table: %d valid of %d", valid, checked)
	}
	// The validation outcome must also agree in the other direction, so the
	// reverse cannot be stricter OR more lenient than the forward command.
	for _, add := range cases {
		for _, remove := range cases {
			command := RelationshipItemRolesCommand{ItemRef: ref, Add: add, Remove: remove}
			reversed := ReverseRelationshipCommand(source, command)
			if (command.Validate() == nil) != (reversed.Validate() == nil) {
				t.Fatalf("validity differs for %+v/%+v", add, remove)
			}
		}
	}
}

func TestAddReciprocalRelationshipAndID(t *testing.T) {
	now := time.Now()
	sourceRef := ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: "src"}
	targetRef := ItemRef{ExtID: "contactus", Collection: "contacts", ItemID: "dst"}
	command := RelationshipItemRolesCommand{ItemRef: targetRef, Add: &RolesCommand{RolesOfItem: []RelationshipRoleID{"child"}, RolesToItem: []RelationshipRoleID{"parent"}}}

	var source, target WithRelatedAndIDs
	updates, targetUpdates, err := source.AddReciprocalRelationshipAndID(now, "u", "space1", sourceRef, &target, command)
	if err != nil || len(updates) == 0 || len(targetUpdates) == 0 {
		t.Fatalf("updates=%v targetUpdates=%v err=%v", updates, targetUpdates, err)
	}
	if got := source.Related["contactus"]["contacts"]["dst"]; got == nil || got.RolesOfItem["child"] == nil || got.RolesToItem["parent"] == nil {
		t.Fatalf("source edge: %+v", got)
	}
	if got := target.Related["contactus"]["contacts"]["src"]; got == nil || got.RolesOfItem["parent"] == nil || got.RolesToItem["child"] == nil {
		t.Fatalf("target edge: %+v", got)
	}

	t.Run("invalid command changes nothing", func(t *testing.T) {
		var s, d WithRelatedAndIDs
		bad := RelationshipItemRolesCommand{ItemRef: targetRef, Add: &RolesCommand{RolesOfItem: []RelationshipRoleID{"a", "a"}}}
		if u, tu, err := s.AddReciprocalRelationshipAndID(now, "u", "space1", sourceRef, &d, bad); err == nil || u != nil || tu != nil || s.Related != nil || d.Related != nil {
			t.Fatalf("u=%v tu=%v err=%v", u, tu, err)
		}
	})
	t.Run("invalid source ref changes nothing", func(t *testing.T) {
		var s, d WithRelatedAndIDs
		if _, _, err := s.AddReciprocalRelationshipAndID(now, "u", "space1", ItemRef{}, &d, command); err == nil || s.Related != nil || d.Related != nil {
			t.Fatalf("err=%v", err)
		}
	})
}
