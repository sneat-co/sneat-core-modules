package dbo4linkage

import (
	"testing"
	"time"

	"github.com/dal-go/record/update"
	"github.com/stretchr/testify/require"
)

// A stored empty or blank role key (written before sneat-co/backstage#709)
// cannot be named in a field path (dal-go panics on an empty component), so
// removing it rewrites the whole related item; an emptied item is deleted.
func TestRemoveStoredBlankRoleKey(t *testing.T) {
	ref := ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}
	for name, key := range map[string]string{"empty": "", "whitespace": "  "} {
		t.Run(name+"/other role kept", func(t *testing.T) {
			v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesOfItem: RelationshipRoles{key: {}, "reader": {}}}}}}}
			var updates []update.Update
			var err error
			require.NotPanics(t, func() {
				updates, err = v.ProcessRelatedCommand(time.Now(), "u1", RelationshipItemRolesCommand{ItemRef: ref, Remove: &RolesCommand{RolesOfItem: []string{key}}})
			})
			require.NoError(t, err)
			require.Equal(t, RelationshipRoles{"reader": {}}, v.Related["m1"]["c1"]["i1"].RolesOfItem)
			require.Equal(t, relatedParentUpdate(ref, v.Related["m1"]["c1"]["i1"]), updates, "the whole item is rewritten")
		})
		t.Run(name+"/item emptied", func(t *testing.T) {
			v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesToItem: RelationshipRoles{key: {}}}}}}}
			updates, err := v.ProcessRelatedCommand(time.Now(), "u1", RelationshipItemRolesCommand{ItemRef: ref, Remove: &RolesCommand{RolesToItem: []string{key}}})
			require.NoError(t, err)
			require.Nil(t, v.Related, "the emptied relationship is removed")
			require.Len(t, updates, 1)
		})
	}
}

// Nil-valued stored keys must not panic or be refused when removed.
func TestRemoveStoredNilValuedRoleKey(t *testing.T) {
	ref := ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}
	remove := func(v *WithRelated, key string) (updates []update.Update, err error) {
		require.NotPanics(t, func() {
			updates, err = v.ProcessRelatedCommand(time.Now(), "u1", RelationshipItemRolesCommand{ItemRef: ref, Remove: &RolesCommand{RolesOfItem: []string{key}}})
		})
		return updates, err
	}
	t.Run("blank key removed", func(t *testing.T) {
		v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesOfItem: RelationshipRoles{"": nil, "reader": {}}}}}}}
		updates, err := remove(&v, "")
		require.NoError(t, err)
		require.Equal(t, RelationshipRoles{"reader": {}}, v.Related["m1"]["c1"]["i1"].RolesOfItem)
		require.Equal(t, relatedParentUpdate(ref, v.Related["m1"]["c1"]["i1"]), updates, "the whole item is rewritten")
	})
	t.Run("non-blank key removed", func(t *testing.T) {
		v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesOfItem: RelationshipRoles{"writer": nil, "reader": {}}}}}}}
		_, err := remove(&v, "writer")
		require.NoError(t, err)
		require.Contains(t, v.Related["m1"]["c1"]["i1"].RolesOfItem, "reader")
	})
}
