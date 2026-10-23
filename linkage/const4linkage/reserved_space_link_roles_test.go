package const4linkage

import (
	"reflect"
	"testing"
)

func TestReservedSpaceLinkRoles(t *testing.T) {
	roles := ReservedSpaceLinkRoles()
	if !reflect.DeepEqual(roles, reservedSpaceLinkRoles) {
		t.Fatalf("ReservedSpaceLinkRoles() = %v, want %v", roles, reservedSpaceLinkRoles)
	}

	owner, ok := SpaceLinkRoleOwner(SpaceLinkRoleWindowHost)
	if !ok || owner != "windowus" {
		t.Fatalf("SpaceLinkRoleOwner(%q) = (%q, %v), want (\"windowus\", true)", SpaceLinkRoleWindowHost, owner, ok)
	}

	owner, ok = SpaceLinkRoleOwner("unreservedRole")
	if ok || owner != "" {
		t.Fatalf("SpaceLinkRoleOwner(\"unreservedRole\") = (%q, %v), want (\"\", false)", owner, ok)
	}
}
