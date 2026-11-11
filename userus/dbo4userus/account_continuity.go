package dbo4userus

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
)

// AccountContinuityIDBytes is the size of the immutable server-owned user
// account-incarnation continuity identifier (128 bits).
const AccountContinuityIDBytes = 16

// AccountContinuityIDLength is the canonical lowercase hexadecimal length of
// an account-incarnation continuity identifier.
const AccountContinuityIDLength = AccountContinuityIDBytes * 2

var readAccountContinuityRandom = rand.Read

// NewAccountContinuityID mints a fresh server-owned opaque 128-bit user
// account-incarnation continuity identifier encoded as lowercase hexadecimal.
//
// A recreated user account at the same UID always mints a distinct value so
// prior private or older shared history continuity can never be inherited by
// UID equality alone.
func NewAccountContinuityID() (string, error) {
	var token [AccountContinuityIDBytes]byte
	if _, err := readAccountContinuityRandom(token[:]); err != nil {
		return "", fmt.Errorf("failed to mint account continuity ID: %w", err)
	}
	return hex.EncodeToString(token[:]), nil
}

// ValidateAccountContinuityID validates a required canonical 128-bit lowercase
// hexadecimal account continuity identifier. Empty values are invalid here;
// legacy UserDbo records awaiting explicit enrollment are permitted by
// UserDbo.Validate only while empty.
func ValidateAccountContinuityID(id string) error {
	if id == "" {
		return fmt.Errorf("account continuity ID is required")
	}
	if len(id) != AccountContinuityIDLength {
		return fmt.Errorf("account continuity ID must be %d lowercase hexadecimal characters", AccountContinuityIDLength)
	}
	if id != strings.ToLower(id) {
		return fmt.Errorf("account continuity ID must be lowercase hexadecimal")
	}
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) != AccountContinuityIDBytes {
		return fmt.Errorf("account continuity ID must be %d lowercase hexadecimal characters", AccountContinuityIDLength)
	}
	return nil
}

// IsValidAccountContinuityID reports whether id is a canonical 128-bit
// lowercase hexadecimal account continuity identifier.
func IsValidAccountContinuityID(id string) bool {
	return ValidateAccountContinuityID(id) == nil
}
