package dal4windowus

import (
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func TestNewWindowIDIsDeterministic(t *testing.T) {
	a, err := NewWindowID("subject-1", "holder-1")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	b, err := NewWindowID("subject-1", "holder-1")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	if a != b {
		t.Fatalf("windowID is not deterministic: %q != %q", a, b)
	}
}

// TestNewWindowIDIsUnambiguous is the reason the id is a hash of
// length-prefixed parts rather than a "{subject}_{holder}" concatenation.
//
// If contact ids may contain the separator, ("a_b","c") and ("a","b_c") produce
// the same id -- so one holder's window would silently overwrite another's, and
// several holders of one subject would NOT coexist, which is this record's whole
// acceptance criterion.
func TestNewWindowIDIsUnambiguous(t *testing.T) {
	first, err := NewWindowID("a_b", "c")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	second, err := NewWindowID("a", "b_c")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	if first == second {
		t.Fatalf("distinct (subject, holder) pairs collided on windowID %q", first)
	}
}

func TestNewWindowIDDistinguishesHolders(t *testing.T) {
	one, err := NewWindowID("subject-1", "mum")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	two, err := NewWindowID("subject-1", "dad")
	if err != nil {
		t.Fatalf("NewWindowID: %v", err)
	}
	if one == two {
		t.Fatal("two holders of one subject collided on the same windowID")
	}
}

func TestNewWindowIDRefusesMalformedIDs(t *testing.T) {
	for _, tt := range []struct{ name, subject, holder string }{
		{"empty subject", "", "holder"},
		{"empty holder", "subject", ""},
		{"padded subject", " subject", "holder"},
		{"slash in holder", "subject", "hol/der"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewWindowID(tt.subject, tt.holder); err == nil {
				t.Fatal("expected a refusal, got nil")
			}
		})
	}
}

// TestNewSubjectStateIDIsUnguessable pins the placement decision: knowing a
// child's contact id must NOT let anyone derive the path of that child's
// safeguarding state, because a document's bare existence at a derivable path
// is itself a disclosure.
func TestNewSubjectStateIDIsUnguessable(t *testing.T) {
	const subjectContactID = "child-42"
	first, err := NewSubjectStateID()
	if err != nil {
		t.Fatalf("NewSubjectStateID: %v", err)
	}
	second, err := NewSubjectStateID()
	if err != nil {
		t.Fatalf("NewSubjectStateID: %v", err)
	}
	if first == second {
		t.Fatal("subject-state ids are not random")
	}
	if strings.Contains(first, subjectContactID) {
		t.Fatalf("subject-state id %q embeds the contact id", first)
	}
	if len(first) < 20 {
		t.Fatalf("subject-state id %q is too short to be unguessable", first)
	}
}

func TestNewWindowKeyRefusesMalformedSpaceID(t *testing.T) {
	for _, spaceID := range []coretypes.SpaceID{"", "Bad Space", coretypes.SpaceID(strings.Repeat("x", 64))} {
		if _, err := NewWindowKey(spaceID, "wid"); err == nil {
			t.Fatalf("expected a refusal for spaceID %q", spaceID)
		}
	}
}

func TestNewWindowKeyPath(t *testing.T) {
	key, err := NewWindowKey("school1", "wid1")
	if err != nil {
		t.Fatalf("NewWindowKey: %v", err)
	}
	if key.Collection() != const4windowus.WindowsCollection {
		t.Fatalf("collection = %q, want %q", key.Collection(), const4windowus.WindowsCollection)
	}
	if key.Parent() == nil || key.Parent().ID != const4windowus.ExtensionID {
		t.Fatalf("window key parent is not the windows space module: %+v", key.Parent())
	}
}

// TestMirrorAndWindowAreDifferentCollectionGroups is why the mirror's last path
// segment is "grants". Sharing a collection group would make the composite
// indexes declared for host windows silently cover home-Space mirrors, and a
// query written for one would match the other.
func TestMirrorAndWindowAreDifferentCollectionGroups(t *testing.T) {
	if const4windowus.GrantsCollection == const4windowus.WindowsCollection {
		t.Fatal("the home-Space mirror shares a collection group with the host window record")
	}
	if const4windowus.SubjectsCollection == const4windowus.WindowsCollection {
		t.Fatal("per-subject state shares a collection group with the host window record")
	}
}
