package dbo4invitus

type InviteType string

const (
	InviteTypePersonal InviteType = "personal" // To a specific person
	InviteTypePrivate  InviteType = "private"  // To a single person
	InviteTypeMass     InviteType = "mass"     // To a group of people

	// InviteTypeSpaceFriendship is a non-joining invite that connects 2 spaces
	// (e.g. 2 family spaces) with a symmetric relationship like "friend".
	// Claiming it does NOT join the claimer to the inviting space.
	InviteTypeSpaceFriendship InviteType = "spaceFriendship"
)
