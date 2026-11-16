package dto4userus

import (
	"fmt"
	"regexp"
	"time"

	"github.com/strongo/validation"
)

// Limits of the referral codes a client presents at registration (backstage
// spec videoroomius-referrals). The browser keeps at most MaxReferralCodes
// public referral codes; it never keeps a join invite or any security code, so
// a code here carries no PIN.
const (
	// MaxReferralCodes is the most codes one registration may present.
	MaxReferralCodes = 10
	// ReferralCodeLength is the length of a reserved mass invite ID:
	// "mi_" + 32 URL-safe base64 characters (24 bytes).
	ReferralCodeLength = 35
	// MaxReferralSourceLength is the longest channel tag, e.g. "whatsapp".
	MaxReferralSourceLength = 32
)

var (
	referralCodePattern   = regexp.MustCompile(`^mi_[A-Za-z0-9_-]{32}$`)
	referralSourcePattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// ReferralCode is one public referral code the visitor opened before signing
// up, with the channel it came through and when it was opened.
type ReferralCode struct {
	Code   string    `json:"code"`
	Source string    `json:"source,omitempty"`
	At     time.Time `json:"at"`
}

// Validate checks the code shape, the optional source tag and the time.
// Refused values are not echoed: they are untrusted client text.
func (v ReferralCode) Validate() error {
	if v.Code == "" {
		return validation.NewErrRequestIsMissingRequiredField("code")
	}
	if len(v.Code) != ReferralCodeLength || !referralCodePattern.MatchString(v.Code) {
		return validation.NewErrBadRequestFieldValue("code", "is not a referral code")
	}
	if v.Source != "" && !referralSourcePattern.MatchString(v.Source) {
		return validation.NewErrBadRequestFieldValue("source", fmt.Sprintf("must be 1-%d characters of [a-z0-9_-]", MaxReferralSourceLength))
	}
	if v.At.IsZero() {
		return validation.NewErrRequestIsMissingRequiredField("at")
	}
	return nil
}

// ReferralCodes is the list a client presents, oldest first.
type ReferralCodes []ReferralCode

// Validate enforces at most MaxReferralCodes valid, distinct codes.
func (v ReferralCodes) Validate() error {
	if len(v) > MaxReferralCodes {
		return validation.NewErrBadRequestFieldValue("referralCodes", fmt.Sprintf("at most %d codes", MaxReferralCodes))
	}
	seen := make(map[string]struct{}, len(v))
	for i, code := range v {
		if err := code.Validate(); err != nil {
			return fmt.Errorf("referralCodes[%d]: %w", i, err)
		}
		if _, dup := seen[code.Code]; dup {
			return validation.NewErrBadRequestFieldValue(fmt.Sprintf("referralCodes[%d]", i), "duplicate code")
		}
		seen[code.Code] = struct{}{}
	}
	return nil
}
