package dbo4invitus

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
)

// The lengths of the codes that new kinds of invites use. All their characters
// are RoomCodeLetters. Every invite is in one collection, and a reader knows
// the kind of a code from its record. These two lengths are free: 6 is a room
// code or a personal invite, 8 a discount code, 10 a voucher, a free-show code
// or an older mass invite.
const (
	// PublicCodeLength is for a code that people share openly and that opens
	// nothing private, for example a referral code.
	PublicCodeLength = 7
	// AccessCodeLength is for a code that lets its holder do something.
	AccessCodeLength = MaxVisibleCodeLength
	// LongInviteIDLength is the length of the older IDs, see IsLongInviteID.
	LongInviteIDLength = 35
)

var (
	publicCodePattern   = regexp.MustCompile(fmt.Sprintf(`^[%s]{%d}$`, RoomCodeLetters, PublicCodeLength))
	accessCodePattern   = regexp.MustCompile(fmt.Sprintf(`^[%s]{%d}$`, RoomCodeLetters, AccessCodeLength))
	longInviteIDPattern = regexp.MustCompile(`^mi_[A-Za-z0-9_-]{32}$`)
)

// IsPublicCode reports whether id has the shape of a code of PublicCodeLength.
func IsPublicCode(id string) bool { return publicCodePattern.MatchString(id) }

// IsLongInviteID reports whether id has the shape that
// facade4invitus.NewMassInviteID makes: "mi_" and 32 URL-safe characters. New
// codes are shorter, and links with these IDs go on working.
func IsLongInviteID(id string) bool { return longInviteIDPattern.MatchString(id) }

// IsMassInviteCode reports whether id has the shape of a code that CodeRules
// give to an invite of CommittedMe or to an AskStage guest, or of a long ID.
func IsMassInviteCode(id string) bool {
	return IsPublicCode(id) || accessCodePattern.MatchString(id) || IsLongInviteID(id)
}

// RandomCode returns length RoomCodeLetters. Each is equally likely. The caller
// passes crypto/rand.Reader.
func RandomCode(entropy io.Reader, length int) (string, error) {
	return randomText(entropy, RoomCodeLetters, length)
}

// DerivedCode returns the same code of length RoomCodeLetters for the same key
// and fields, so a repeated request finds the invite that it made before, and
// nobody has to store the code first. Only who knows the key can tell the code.
func DerivedCode(key []byte, length int, fields ...string) string {
	mac := hmac.New(sha256.New, key)
	for _, field := range append([]string{"invite code", strconv.Itoa(length)}, fields...) {
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		mac.Write([]byte(field))
	}
	// 256 bits are so many more than a code has that each code is equally likely.
	rest, letters, letter := new(big.Int).SetBytes(mac.Sum(nil)), big.NewInt(int64(len(RoomCodeLetters))), new(big.Int)
	code := make([]byte, length)
	for i := range code {
		rest.DivMod(rest, letters, letter)
		code[i] = RoomCodeLetters[letter.Int64()]
	}
	return string(code)
}

// The ID of a personal invite has this length and these characters.
const (
	PersonalInviteIDLength  = 6
	personalInviteIDLetters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

// RandomPersonalInviteID returns the ID for a new personal invite. The caller
// passes crypto/rand.Reader.
func RandomPersonalInviteID(entropy io.Reader) (string, error) {
	return randomText(entropy, personalInviteIDLetters, PersonalInviteIDLength)
}

func randomText(entropy io.Reader, letters string, length int) (string, error) {
	text := make([]byte, length)
	for i := range text {
		n, err := rand.Int(entropy, big.NewInt(int64(len(letters))))
		if err != nil {
			return "", fmt.Errorf("failed to generate an invite code: %w", err)
		}
		text[i] = letters[n.Int64()]
	}
	return string(text), nil
}
