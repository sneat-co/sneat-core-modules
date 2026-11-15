package dbo4linkage

import (
	"testing"
	"time"

	"github.com/dal-go/record/update"
	"github.com/stretchr/testify/require"
)

// Any STORED role key can be removed, including a nil-valued, blank or
// untrimmed one written before sneat-co/backstage#709. A blank or untrimmed
// key cannot be named in a field path (dal-go panics on an empty component),
// so its removal rewrites the whole related item; an emptied item is deleted.
func TestRemoveStoredRoleKey(t *testing.T) {
	ref := ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"}
	fieldPathDelete := update.ByFieldPath([]string{relatedField, "m1", "c1", "i1", "rolesOfItem", "writer"}, update.DeleteField)
	for name, tc := range map[string]struct {
		key         string
		value       *RelationshipRole
		wholeRecord bool
	}{
		"empty":      {key: "", wholeRecord: true},
		"whitespace": {key: "  ", value: &RelationshipRole{}, wholeRecord: true},
		"untrimmed":  {key: " writer ", value: &RelationshipRole{}, wholeRecord: true},
		"nil-valued": {key: "writer", value: nil},
	} {
		t.Run(name+"/other role kept", func(t *testing.T) {
			v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesOfItem: RelationshipRoles{tc.key: tc.value, "reader": {}}}}}}}
			var updates []update.Update
			var err error
			require.NotPanics(t, func() {
				updates, err = v.ProcessRelatedCommand(time.Now(), "u1", RelationshipItemRolesCommand{ItemRef: ref, Remove: &RolesCommand{RolesOfItem: []string{tc.key}}})
			})
			require.NoError(t, err)
			require.Equal(t, RelationshipRoles{"reader": {}}, v.Related["m1"]["c1"]["i1"].RolesOfItem)
			if tc.wholeRecord {
				require.Equal(t, relatedParentUpdate(ref, v.Related["m1"]["c1"]["i1"]), updates, "the whole item is rewritten")
			} else {
				require.Equal(t, []update.Update{fieldPathDelete}, updates)
			}
		})
		t.Run(name+"/item emptied", func(t *testing.T) {
			v := WithRelated{Related: RelatedModules{"m1": {"c1": {"i1": {RolesToItem: RelationshipRoles{tc.key: tc.value}}}}}}
			updates, err := v.ProcessRelatedCommand(time.Now(), "u1", RelationshipItemRolesCommand{ItemRef: ref, Remove: &RolesCommand{RolesToItem: []string{tc.key}}})
			require.NoError(t, err)
			require.Nil(t, v.Related, "the emptied relationship is removed")
			require.Len(t, updates, 1)
		})
	}
}
