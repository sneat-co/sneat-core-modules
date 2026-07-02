package dbo4linkage

import "testing"

func TestGetOppositeRole(t *testing.T) {
	tests := []struct {
		name string
		role RelationshipRoleID
		want RelationshipRoleID
	}{
		{name: "empty", role: "", want: ""},
		{name: "unknown", role: "unknown-role", want: ""},
		{name: "spouse_is_its_own_opposite", role: RelationshipRoleSpouse, want: RelationshipRoleSpouse},
		{name: "parent_to_child", role: RelationshipRoleParent, want: RelationshipRoleChild},
		{name: "child_to_parent", role: RelationshipRoleChild, want: RelationshipRoleParent},
		{name: "manager_to_direct_report", role: RelationshipRoleManager, want: RelationshipRoleDirectReport},
		{name: "direct_report_to_manager", role: RelationshipRoleDirectReport, want: RelationshipRoleManager},
		// Space↔space relationship roles are symmetric: each is its own opposite,
		// so reciprocal edges are auto-added by addRolesToRelatedItem().
		{name: "friend_is_its_own_opposite", role: RelationshipRoleFriend, want: RelationshipRoleFriend},
		{name: "neighbour_is_its_own_opposite", role: RelationshipRoleNeighbour, want: RelationshipRoleNeighbour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := GetOppositeRole(tt.role); got != tt.want {
				t.Errorf("GetOppositeRole(%q) = %q, want %q", tt.role, got, tt.want)
			}
		})
	}
}
