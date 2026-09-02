package const4linkage

// Space-link roles RESERVED to a specific owner module.
//
// # WHY A RESERVATION LIST EXISTS
//
// dto4linkage.SpaceLinkRolePair.Validate only checks that role strings are
// non-empty and untrimmed, and SpaceLinkOwnerAuthorizer grants ANY role pair to
// a caller who holds "owner" on both endpoint Spaces. So without this list a
// caller who happens to own two Spaces can mint an edge carrying another
// module's role names through the public route POST /linkage/apply_space_link,
// with none of that module's own preconditions met.
//
// That is contained only for as long as no consumer treats the presence of an
// edge as evidence of anything. The moment one does, a forged edge becomes a
// forged grant. Reserving the strings closes it at the Core authorizer, which is
// the only place that can see the attempt.
//
// The reservation lives HERE, in Linkage's own constants, rather than in the
// owning module, so that Core does not import its consumers. The owning module
// aliases these constants (see const4windowus), which keeps exactly one source
// of truth and makes drift a compile error rather than a silent divergence.
const (
	// SpaceLinkRoleWindowHost is the host organisation Space's end of a
	// windowus edge. Reserved to windowus.
	SpaceLinkRoleWindowHost = "windowHost"

	// SpaceLinkRoleWindowHome is the holder's home Space's end of a windowus
	// edge. Reserved to windowus.
	SpaceLinkRoleWindowHome = "windowHome"
)

// reservedSpaceLinkRoles maps a reserved role string to the module that owns
// it. Adding an entry is how a module declares "only my own authorizer may
// create an edge carrying this role".
var reservedSpaceLinkRoles = map[string]string{
	SpaceLinkRoleWindowHost: "windowus",
	SpaceLinkRoleWindowHome: "windowus",
}

// ReservedSpaceLinkRoles returns a copy of the reservation table, role to
// owning module.
func ReservedSpaceLinkRoles() map[string]string {
	reserved := make(map[string]string, len(reservedSpaceLinkRoles))
	for role, owner := range reservedSpaceLinkRoles {
		reserved[role] = owner
	}
	return reserved
}

// SpaceLinkRoleOwner returns the module a role is reserved to, and whether it
// is reserved at all.
func SpaceLinkRoleOwner(role string) (owner string, reserved bool) {
	owner, reserved = reservedSpaceLinkRoles[role]
	return owner, reserved
}
