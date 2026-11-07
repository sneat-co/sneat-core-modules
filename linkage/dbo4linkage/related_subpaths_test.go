package dbo4linkage

import (
	"encoding/json/v2"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestEmbeddedRelationshipsPreserveParentAndSiblings(t *testing.T) {
	var data WithRelatedAndIDs
	parent := ItemRef{ExtID: "listus", Collection: "lists", ItemID: "list-1"}
	first, second := parent, parent
	first.SubPath, second.SubPath = "/items/@id=one", "/items/@id=two"
	add := func(ref ItemRef, role string) {
		t.Helper()
		if _, err := data.AddRelationshipAndID(time.Now(), "actor", "space", RelationshipItemRolesCommand{ItemRef: ref, Add: &RolesCommand{RolesOfItem: []string{role}}}); err != nil {
			t.Fatal(err)
		}
	}
	add(parent, "container")
	add(first, "source")
	add(second, "source")
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	var loaded WithRelatedAndIDs
	if err = json.Unmarshal(encoded, &loaded); err != nil {
		t.Fatal(err)
	}
	data = loaded
	if err = data.Validate(); err != nil {
		t.Fatal(err)
	}
	if GetRelatedItemByRef(data.Related, first, false).RolesOfItem["source"] == nil {
		t.Fatal("missing exact first relationship")
	}
	missing := first
	missing.SubPath = "/items/@id=missing"
	if GetRelatedItemByRef(data.Related, missing, false) != nil {
		t.Fatal("missing child fell back to parent")
	}
	RemoveRelatedAndID("space", &data.WithRelated, &data.WithRelatedIDs, first)
	if GetRelatedItemByRef(data.Related, first, false) != nil {
		t.Fatal("first not removed")
	}
	if GetRelatedItemByRef(data.Related, second, false) == nil {
		t.Fatal("sibling removed")
	}
	if GetRelatedItemByRef(data.Related, parent, false).RolesOfItem["container"] == nil {
		t.Fatal("parent role removed")
	}
	RemoveRelatedAndID("space", &data.WithRelated, &data.WithRelatedIDs, parent)
	if GetRelatedItemByRef(data.Related, second, false) == nil {
		t.Fatal("parent removal removed child")
	}
	if len(GetRelatedItemByRef(data.Related, parent, false).RolesOfItem) != 0 {
		t.Fatal("parent role retained")
	}
	RemoveRelatedAndID("space", &data.WithRelated, &data.WithRelatedIDs, second)
	if len(data.Related) != 0 || !reflect.DeepEqual(data.RelatedIDs, []string{NoRelatedID}) {
		t.Fatalf("empty container retained: %+v", data)
	}
}

func TestEmbeddedRoleCorrectionAndIndex(t *testing.T) {
	var data WithRelatedAndIDs
	ref := ItemRef{ExtID: "debtus", Collection: "sourceObligations", ItemID: "source@other", SubPath: "/latestReceipt/obligations/@lineID=a~1b"}
	command := RelationshipItemRolesCommand{ItemRef: ref, Add: &RolesCommand{RolesOfItem: []string{"before"}}}
	if _, err := data.ApplyDirectedRelationshipAndID(time.Now(), "actor", "space", command); err != nil {
		t.Fatal(err)
	}
	legacy := "m=debtus&c=sourceObligations&s=other&i=source"
	embedded := "p=" + url.QueryEscape(ref.SubPath) + "&" + legacy
	for _, id := range []string{legacy, embedded, "s=other"} {
		if !slices.Contains(data.RelatedIDs, id) {
			t.Fatalf("missing %q in %v", id, data.RelatedIDs)
		}
	}
	command.Remove, command.Add = &RolesCommand{RolesOfItem: []string{"before"}}, &RolesCommand{RolesOfItem: []string{"after"}}
	if _, err := data.ApplyDirectedRelationshipAndID(time.Now(), "actor", "space", command); err != nil {
		t.Fatal(err)
	}
	child := GetRelatedItemByRef(data.Related, ref, false)
	if child.RolesOfItem["before"] != nil || child.RolesOfItem["after"] == nil {
		t.Fatal("incorrect child role correction")
	}
	if err := data.Validate(); err != nil {
		t.Fatal(err)
	}
	var refs []ItemRef
	if err := data.ValidateRelated(func(ref ItemRef) error { refs = append(refs, ref); return nil }); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(refs, ref) {
		t.Fatalf("exact child omitted: %+v", refs)
	}
	data.RelatedIDs = append(data.RelatedIDs, "p=%2Fitems%2F%40id%3Dmissing&"+legacy)
	if err := data.Validate(); err == nil {
		t.Fatal("orphan child index accepted")
	}
}

func TestEmbeddedRelationshipRejectsMalformedAndNestedPaths(t *testing.T) {
	for _, item := range []*RelatedItem{nil, {SubPaths: map[string]*RelatedItem{"/items/0": {}}}, {SubPaths: map[string]*RelatedItem{"/items/@id=x": nil}}, {SubPaths: map[string]*RelatedItem{"/items/@id=x": {SubPaths: map[string]*RelatedItem{"/field": {}}}}}} {
		if err := item.Validate(); err == nil {
			t.Fatalf("accepted invalid item %+v", item)
		}
	}
	var data WithRelated
	if changes, err := data.ProcessRelatedCommand(time.Now(), "actor", RelationshipItemRolesCommand{ItemRef: ItemRef{ExtID: "listus", Collection: "lists", ItemID: "list", SubPath: "/items/0"}, Add: &RolesCommand{RolesOfItem: []string{"source"}}}); err == nil || len(changes) != 0 || data.Related != nil {
		t.Fatal("invalid command mutated relationships")
	}
}
