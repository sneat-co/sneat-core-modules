package const4spaceus

import "testing"

func TestIsKnownGroupKind(t *testing.T) {
	for _, k := range []GroupKind{
		GroupKindGeneral,
		GroupKindFriends,
		GroupKindEvent,
		GroupKindHousemates,
	} {
		if !IsKnownGroupKind(k) {
			t.Fatalf("expected %q to be known", k)
		}
	}
	if IsKnownGroupKind("unknown") {
		t.Fatal("expected unknown to not be known")
	}
}
