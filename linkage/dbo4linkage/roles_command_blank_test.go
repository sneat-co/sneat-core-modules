package dbo4linkage

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
)

// sneat-co/backstage#709: a blank role ID becomes a relationship key that the
// record's own validation refuses, so it is refused in both directions.
func TestRolesCommandRefusesBlankRoleIDsInBothDirections(t *testing.T) {
	for name, tc := range map[string]struct {
		command RolesCommand
		field   string
	}{
		"empty rolesOfItem":        {RolesCommand{RolesOfItem: []string{""}}, "rolesOfItem[0]"},
		"whitespace rolesOfItem":   {RolesCommand{RolesOfItem: []string{" "}}, "rolesOfItem[0]"},
		"empty rolesToItem":        {RolesCommand{RolesToItem: []string{""}}, "rolesToItem[0]"},
		"whitespace rolesToItem":   {RolesCommand{RolesToItem: []string{"\t\n"}}, "rolesToItem[0]"},
		"empty after a valid role": {RolesCommand{RolesToItem: []string{"reader", ""}}, "rolesToItem[1]"},
		"valid of, empty rolesTo":  {RolesCommand{RolesOfItem: []string{"reader"}, RolesToItem: []string{""}}, "rolesToItem[0]"},
		"empty of, valid rolesTo":  {RolesCommand{RolesOfItem: []string{""}, RolesToItem: []string{"reader"}}, "rolesOfItem[0]"},
		"duplicate does not echo":  {RolesCommand{RolesOfItem: []string{"secret", "secret"}}, "rolesOfItem[1]"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.command.Validate()
			require.Error(t, err)
			require.True(t, validation.IsBadFieldValueError(err))
			require.Contains(t, err.Error(), tc.field)
			require.NotContains(t, err.Error(), "secret")
		})
	}
	command := RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Remove:  &RolesCommand{RolesToItem: []string{""}},
	}
	require.Error(t, command.Validate(), "remove is a RolesCommand too")
	command = RelationshipItemRolesCommand{
		ItemRef: ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i1"},
		Add:     &RolesCommand{RolesToItem: []string{"secret"}},
		Remove:  &RolesCommand{RolesToItem: []string{"secret"}},
	}
	err := command.Validate()
	require.ErrorContains(t, err, "add.rolesToItem")
	require.NotContains(t, err.Error(), "secret")
}
