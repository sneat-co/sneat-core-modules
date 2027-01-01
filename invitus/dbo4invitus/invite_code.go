package dbo4invitus

import (
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"regexp"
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
)

var (
	publicCodePattern   = regexp.MustCompile(fmt.Sprintf(`^[%s]{%d}$`, RoomCodeLetters, PublicCodeLength))
	longInviteIDPattern = regexp.MustCompile(`^mi_[A-Za-z0-9_-]{32}$`)
)

// IsPublicCode reports whether id has the shape of a code of PublicCodeLength.
func IsPublicCode(id string) bool { return publicCodePattern.MatchString(id) }

// IsLongInviteID reports whether id has the shape that
// facade4invitus.NewMassInviteID makes: "mi_" and 32 URL-safe characters. New
// codes are shorter, and links with these IDs go on working.
func IsLongInviteID(id string) bool { return longInviteIDPattern.MatchString(id) }

// RandomCode returns length RoomCodeLetters. Each is equally likely. The caller
// passes crypto/rand.Reader.
func RandomCode(entropy io.Reader, length int) (string, error) {
	code := make([]byte, length)
	for i := range code {
		n, err := rand.Int(entropy, big.NewInt(int64(len(RoomCodeLetters))))
		if err != nil {
			return "", fmt.Errorf("failed to generate an invite code: %w", err)
		}
		code[i] = RoomCodeLetters[n.Int64()]
	}
	return string(code), nil
}
