package dbo4invitus

import (
	"crypto/rand"
	"errors"
	"regexp"
	"strings"
	"testing"
	"testing/iotest"
)

func TestRandomCode(t *testing.T) {
	seen, letters := map[string]bool{}, map[rune]bool{}
	for range 500 {
		code, err := RandomCode(rand.Reader, AccessCodeLength)
		if err != nil || len(code) != 9 || seen[code] {
			t.Fatalf("%q, %v", code, err)
		}
		seen[code] = true
		for _, letter := range code {
			letters[letter] = true
			if !strings.ContainsRune(RoomCodeLetters, letter) {
				t.Fatalf("%q has %q", code, letter)
			}
		}
	}
	if len(letters) != len(RoomCodeLetters) {
		t.Errorf("only %d of %d letters appear", len(letters), len(RoomCodeLetters))
	}
	broken := errors.New("no entropy")
	if code, err := RandomCode(iotest.ErrReader(broken), 7); code != "" || !errors.Is(err, broken) {
		t.Errorf("%q, %v", code, err)
	}
}

func TestCodeShapes(t *testing.T) {
	long := "mi_" + strings.Repeat("a_-9", 8)
	for id, want := range map[string]struct{ public, long bool }{
		"K7M4PXQ":                       {public: true},
		long:                            {long: true},
		"K7M4PX":                        {}, // a room code
		"K7M4PXQ2":                      {}, // the length of a discount code
		"K7M4PXQ2R":                     {}, // an access code
		"k7m4pxq":                       {},
		"K7M4PXO":                       {},
		"":                              {},
		long + "a":                      {},
		long[:34]:                       {},
		"xx_" + strings.Repeat("a", 32): {},
	} {
		if IsPublicCode(id) != want.public || IsLongInviteID(id) != want.long {
			t.Errorf("%q: public %v, long %v", id, IsPublicCode(id), IsLongInviteID(id))
		}
	}
	// A public code is never taken for a code of another kind.
	if IsRoomCode("K7M4PXQ") || IsDiscountInviteID("K7M4PXQ") || IsFreeShowsID("K7M4PXQ") ||
		IsDiscountInviteID("K7M4PXQ2R") || IsFreeShowsID("K7M4PXQ2R") {
		t.Error("a new length has the shape of an older kind")
	}
}

func TestRandomPersonalInviteID(t *testing.T) {
	seen := map[string]bool{}
	for range 500 {
		id, err := RandomPersonalInviteID(rand.Reader)
		if err != nil || !regexp.MustCompile(`^[A-Za-z0-9]{6}$`).MatchString(id) || seen[id] {
			t.Fatalf("%q, %v", id, err)
		}
		seen[id] = true
	}
}

func TestDerivedCode(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	code := DerivedCode(key, AccessCodeLength, "cm_group", "0", "g1", "u1")
	if !accessCodePattern.MatchString(code) || !IsPublicCode(DerivedCode(key, PublicCodeLength, "u1")) {
		t.Fatal(code)
	}
	if DerivedCode(key, AccessCodeLength, "cm_group", "0", "g1", "u1") != code {
		t.Error("another code for the same request")
	}
	seen := map[string]bool{code: true}
	for _, other := range []string{
		DerivedCode([]byte("another key"), AccessCodeLength, "cm_group", "0", "g1", "u1"),
		DerivedCode(key, AccessCodeLength, "cm_group", "1", "g1", "u1"),
		DerivedCode(key, AccessCodeLength, "cm_group", "0", "g1u", "1"),
		DerivedCode(key, AccessCodeLength, "cm_group", "0", "g1"),
		DerivedCode(key, PublicCodeLength, "cm_group", "0", "g1", "u1"),
	} {
		if seen[other] {
			t.Errorf("%s twice", other)
		}
		seen[other] = true
	}
	count := map[rune]int{}
	for i := range 3000 {
		for _, letter := range DerivedCode(key, AccessCodeLength, string(rune('a'+i%26)), string(rune(i+1))) {
			count[letter]++
		}
	}
	for _, letter := range RoomCodeLetters {
		if n := count[letter]; n < 700 || n > 1250 { // 964 on average
			t.Errorf("%c came %d times", letter, n)
		}
	}
}
