package referral4invitus

import (
	"fmt"
	"regexp"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/strongo/validation"
)

// Limits of the referral codes a client presents at the product's fix point
// (QnAStage: the first "New show"). The browser keeps at most MaxReferralCodes
// public referral codes and never a join invite or any security code, so a
// code here carries no PIN.
const (
	// MaxReferralCodes is the most codes one request may present.
	MaxReferralCodes = 10
	// ReferralCodeLength is the length of a reserved mass invite ID:
	// "mi_" + 32 URL-safe base64 characters (24 bytes). A referral code can
	// also have dbo4invitus.PublicCodeLength characters. A discount voucher
	// or code ID (dbo4invitus.IsDiscountInviteID) is also a referral code.
	ReferralCodeLength = 35
	// MaxSourceLength is the longest channel tag, e.g. "whatsapp".
	MaxSourceLength = 32
)

var (
	referralCodePattern = regexp.MustCompile(`^mi_[A-Za-z0-9_-]{32}$`)
	sourcePattern       = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// isReferralCode accepts a public code, a reserved referral ID or a discount
// voucher/code ID.
func isReferralCode(code string) bool {
	return dbo4invitus.IsPublicCode(code) || len(code) == ReferralCodeLength && referralCodePattern.MatchString(code) || dbo4invitus.IsDiscountInviteID(code)
}

func validSource(source string) bool { return source == "" || sourcePattern.MatchString(source) }

// ReferralCode is one public referral code the person opened, with the
// channel it came through and when it was opened.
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
	if !isReferralCode(v.Code) {
		return validation.NewErrBadRequestFieldValue("code", "is not a referral code")
	}
	if !validSource(v.Source) {
		return validation.NewErrBadRequestFieldValue("source", fmt.Sprintf("must be 1-%d characters of [a-z0-9_-]", MaxSourceLength))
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
	if err := v.validateCount(); err != nil {
		return err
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

func (v ReferralCodes) validateCount() error {
	if len(v) > MaxReferralCodes {
		return validation.NewErrBadRequestFieldValue("referralCodes", fmt.Sprintf("at most %d codes", MaxReferralCodes))
	}
	return nil
}
