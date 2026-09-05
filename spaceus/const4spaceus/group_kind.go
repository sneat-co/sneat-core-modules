package const4spaceus

// GroupKind identifies the purpose of a group space without creating another
// top-level space type. An empty value is valid for legacy/general groups.
type GroupKind string

const (
	GroupKindGeneral    GroupKind = "general"
	GroupKindFriends    GroupKind = "friends"
	GroupKindEvent      GroupKind = "event"
	GroupKindHousemates GroupKind = "housemates"
)

func IsKnownGroupKind(v GroupKind) bool {
	switch v {
	case GroupKindGeneral, GroupKindFriends, GroupKindEvent, GroupKindHousemates:
		return true
	default:
		return false
	}
}
