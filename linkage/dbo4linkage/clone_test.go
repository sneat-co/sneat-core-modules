package dbo4linkage

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

func jsonRoundTrip[T any](t *testing.T, v T) T {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out T
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

func role(by string) *RelationshipRole {
	return &RelationshipRole{CreatedField: with.CreatedField{Created: with.Created{By: by, At: "2026-01-02"}}}
}

func richGraph() WithRelatedAndIDs {
	return WithRelatedAndIDs{
		WithRelated: WithRelated{Related: RelatedModules{
			"contactus": {
				"contacts": {
					"c1": &RelatedItem{
						Associated:  true,
						Note:        "n",
						RolesOfItem: RelationshipRoles{"parent": role("u1"), "nilrole": nil},
						RolesToItem: RelationshipRoles{"child": role("u2")},
						SubPaths: map[string]*RelatedItem{
							"a/b": {Note: "sub", RolesOfItem: RelationshipRoles{"x": role("u3")}},
							"nil": nil,
						},
					},
					"nilitem": nil,
					"empty":   {},
				},
				"nilcollection": nil,
				"emptycoll":     {},
			},
			"nilmodule": nil,
		}},
		WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{"*", "m=a"}},
	}
}

func TestCloneMatchesJSONRoundTrip(t *testing.T) {
	values := map[string]WithRelatedAndIDs{
		"zero":               {},
		"rich":               richGraph(),
		"empty non-nil":      {WithRelated: WithRelated{Related: RelatedModules{}}, WithRelatedIDs: WithRelatedIDs{RelatedIDs: []string{}}},
		"empty nested items": {WithRelated: WithRelated{Related: RelatedModules{"m": {"c": {"i": {SubPaths: map[string]*RelatedItem{}, RolesOfItem: RelationshipRoles{}, RolesToItem: RelationshipRoles{}}}}}}},
	}
	for name, v := range values {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, jsonRoundTrip(t, v), v.Clone())
		})
	}
}

func TestRelationshipItemRolesCommandCloneMatchesJSONRoundTrip(t *testing.T) {
	ref := NewItemRefSameSpace("contactus", "contacts", "c1")
	ref.SubPath = "a/b"
	values := map[string]RelationshipItemRolesCommand{
		"zero":       {},
		"nil roles":  {ItemRef: ref},
		"empty cmds": {ItemRef: ref, Add: &RolesCommand{}, Remove: &RolesCommand{RolesOfItem: []string{}, RolesToItem: []string{}}},
		"full":       {ItemRef: ref, Add: &RolesCommand{RolesOfItem: []string{"a"}, RolesToItem: []string{"b", "c"}}, Remove: &RolesCommand{RolesOfItem: []string{"d"}}},
	}
	for name, v := range values {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, jsonRoundTrip(t, v), v.Clone())
		})
	}
	var nilCmd *RolesCommand
	require.Nil(t, nilCmd.Clone())
	var nilItem *RelatedItem
	require.Nil(t, nilItem.Clone())
}

func TestWithRelatedAndIDsCloneIsDeep(t *testing.T) {
	original := richGraph()
	snapshot := jsonRoundTrip(t, original)
	clone := original.Clone()
	require.Equal(t, snapshot, jsonRoundTrip(t, clone))

	// Mutate the copy at every nesting level.
	clone.RelatedIDs[0] = "changed"
	clone.RelatedIDs = append(clone.RelatedIDs, "extra")
	clone.Related["newmodule"] = RelatedCollections{}
	clone.Related["contactus"]["newcoll"] = RelatedItems{}
	clone.Related["contactus"]["contacts"]["newitem"] = &RelatedItem{}
	item := clone.Related["contactus"]["contacts"]["c1"]
	item.Associated = false
	item.Note = "changed"
	item.RolesOfItem["parent"].Created.By = "changed"
	item.RolesOfItem["added"] = role("x")
	item.RolesToItem["child"].Created.At = "changed"
	item.SubPaths["a/b"].Note = "changed"
	item.SubPaths["a/b"].RolesOfItem["x"].Created.By = "changed"
	item.SubPaths["a/b"].RolesOfItem["y"] = role("y")
	item.SubPaths["added"] = &RelatedItem{}

	require.Equal(t, snapshot, jsonRoundTrip(t, original))
	require.Equal(t, "u1", original.Related["contactus"]["contacts"]["c1"].RolesOfItem["parent"].Created.By)
}

func TestRelationshipItemRolesCommandCloneIsDeep(t *testing.T) {
	original := RelationshipItemRolesCommand{
		ItemRef: NewItemRefSameSpace("contactus", "contacts", "c1"),
		Add:     &RolesCommand{RolesOfItem: []string{"a"}, RolesToItem: []string{"b"}},
		Remove:  &RolesCommand{RolesOfItem: []string{"c"}, RolesToItem: []string{"d"}},
	}
	clone := original.Clone()
	clone.ItemRef.ItemID = "changed"
	clone.Add.RolesOfItem[0] = "changed"
	clone.Add.RolesToItem[0] = "changed"
	clone.Remove.RolesOfItem[0] = "changed"
	clone.Remove.RolesToItem[0] = "changed"
	clone.Add.RolesOfItem = append(clone.Add.RolesOfItem, "more")
	require.Equal(t, "c1", original.ItemRef.ItemID)
	require.Equal(t, []string{"a"}, original.Add.RolesOfItem)
	require.Equal(t, []string{"b"}, original.Add.RolesToItem)
	require.Equal(t, []string{"c"}, original.Remove.RolesOfItem)
	require.Equal(t, []string{"d"}, original.Remove.RolesToItem)
}

func TestRelatedItemCloneTerminatesOnACycleAndKeepsSharedPointersApart(t *testing.T) {
	loop := &RelatedItem{Note: "loop"}
	loop.SubPaths = map[string]*RelatedItem{"/self": loop}
	c := loop.Clone()
	require.NotSame(t, loop, c)
	require.Same(t, c, c.SubPaths["/self"])
	require.Equal(t, "loop", c.Note)

	// The same pointer under two keys is copied twice, as a JSON round trip does.
	shared := &RelatedItem{Note: "s"}
	parent := &RelatedItem{SubPaths: map[string]*RelatedItem{"/a": shared, "/b": shared}}
	pc := parent.Clone()
	require.NotSame(t, pc.SubPaths["/a"], pc.SubPaths["/b"])
	require.Equal(t, jsonRoundTrip(t, parent), pc)

	// Nested (invalid but acyclic) SubPaths are copied exactly as JSON copies them.
	nested := &RelatedItem{SubPaths: map[string]*RelatedItem{"/a": {SubPaths: map[string]*RelatedItem{"/b": {Note: "deep"}}}}}
	require.Equal(t, jsonRoundTrip(t, nested), nested.Clone())
}

// A JSON round trip coerces bytes that are not valid UTF-8 to U+FFFD; the typed
// copy keeps them. Pinned as a known property: production callers only hold
// strings decoded by encoding/json or read from Firestore, both valid UTF-8.
func TestCloneKeepsInvalidUTF8Bytes(t *testing.T) {
	const bad = "a\xffb"
	graph := WithRelatedAndIDs{WithRelated: WithRelated{Related: RelatedModules{
		"m": {"c": {"i": &RelatedItem{Note: bad}}},
	}}}
	require.Equal(t, bad, graph.Clone().Related["m"]["c"]["i"].Note)
	require.Equal(t, "a�b", jsonRoundTrip(t, graph).Related["m"]["c"]["i"].Note)
}
