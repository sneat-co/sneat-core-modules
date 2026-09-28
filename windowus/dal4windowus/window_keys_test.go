package dal4windowus

import (
	"errors"
	"os"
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
// safeguarding state, because a document's bare existence at a derivable path is
// itself a disclosure.
//
// It pins the SHAPE, not just "two ids differ": exact length, the exact
// alphabet, and enough distinct ids to fail a low-entropy generator. A review
// noted the earlier version would have passed a math/rand implementation seeded
// from the clock. The entropy source itself is crypto/rand and cannot be
// asserted from outside the package, so
// TestSubjectStateIDSourceIsCryptoRand reads the import.
func TestNewSubjectStateIDIsUnguessable(t *testing.T) {
	const (
		subjectContactID = "child-42"
		// 20 random bytes, base32 without padding: ceil(20*8/5) = 32 chars.
		wantLength = 32
		samples    = 256
	)
	seen := make(map[string]bool, samples)
	for i := 0; i < samples; i++ {
		id, err := NewSubjectStateID()
		if err != nil {
			t.Fatalf("NewSubjectStateID: %v", err)
		}
		if len(id) != wantLength {
			t.Fatalf("subject-state id %q has length %d, want %d", id, len(id), wantLength)
		}
		if strings.Trim(id, "abcdefghijklmnopqrstuvwxyz234567") != "" {
			t.Fatalf("subject-state id %q is outside the lowercase base32 alphabet", id)
		}
		if strings.Contains(id, subjectContactID) {
			t.Fatalf("subject-state id %q embeds the contact id", id)
		}
		if seen[id] {
			t.Fatalf("subject-state id %q repeated within %d draws", id, samples)
		}
		seen[id] = true
	}
	// A generator with materially less entropy than advertised shows up as a
	// narrow character distribution long before it shows up as a collision.
	distinctChars := map[rune]bool{}
	for id := range seen {
		for _, r := range id {
			distinctChars[r] = true
		}
	}
	if len(distinctChars) < 30 {
		t.Fatalf("only %d distinct characters across %d ids: the generator is not uniform", len(distinctChars), samples)
	}
}

// TestSubjectStateIDSourceIsCryptoRand asserts the one property the black-box
// test above cannot: the entropy comes from crypto/rand, not math/rand. An
// unguessable id built on a clock-seeded PRNG is guessable, and every black-box
// assertion would still pass.
func TestSubjectStateIDSourceIsCryptoRand(t *testing.T) {
	source, err := os.ReadFile("window_keys.go")
	if err != nil {
		t.Fatalf("read window_keys.go: %v", err)
	}
	text := string(source)
	if !strings.Contains(text, `"crypto/rand"`) {
		t.Fatal("dal4windowus no longer imports crypto/rand")
	}
	if strings.Contains(text, `"math/rand"`) || strings.Contains(text, `"math/rand/v2"`) {
		t.Fatal("dal4windowus imports math/rand: an unguessable id must not come from a PRNG")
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

func TestNewSubjectStateID_Error(t *testing.T) {
	orig := randRead
	defer func() { randRead = orig }()
	randRead = func(b []byte) (int, error) {
		return 0, errors.New("simulated error")
	}
	_, err := NewSubjectStateID()
	if err == nil {
		t.Fatal("expected error from NewSubjectStateID, got nil")
	}
}
