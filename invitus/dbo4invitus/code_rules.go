package dbo4invitus

import "maps"

// PINRule says whether new invites of a kind get a PIN.
type PINRule string

const (
	PINRequired PINRule = "required"
	// PINNone is only for a kind whose routes limit wrong tries and whose codes
	// no generic route shows. A test holds the proof for each of them.
	PINNone PINRule = "none"
)

// CodeKind is a product and one of its kinds of invites, a target type.
type CodeKind struct{ Product, TargetType string }

// CodeRule is what a new invite of a kind gets.
type CodeRule struct {
	PIN    PINRule
	Length int // of the code
	// Other is the length of the other form that invites of this kind can have, or
	// 0. Whoever makes or ends an invite looks for both forms, so a change of the
	// rule in any direction never gives one thing a second invite.
	Other int
}

// Products that have a rule and no constant elsewhere.
const (
	CommittedMeProductID   = "committedme"
	OneDollarSpotProductID = "onedollarspot"
	IBetICanProductID      = "ibetican"
)

// codeRules is the one place that decides about the PIN and the length (owner,
// 2027-01-01: the PIN is optional for each product). It is only for new
// invites. A reader goes by what an invite is stored with: one that was sent with
// a PIN always needs it. So a change here never opens or breaks a sent link.
var codeRules = map[CodeKind]CodeRule{
	{HextlersProductID, TargetTypeHextlersRoom}: {PINNone, RoomCodeLength, 0},

	{CommittedMeProductID, TargetTypeCMReferral}: {PINNone, PublicCodeLength, LongInviteIDLength},
	{CommittedMeProductID, TargetTypeCMGroup}:    {PINNone, AccessCodeLength, LongInviteIDLength},
	{CommittedMeProductID, TargetTypeCMVoucher}:  {PINNone, AccessCodeLength, LongInviteIDLength},

	{IBetICanProductID, TargetTypeCommitment}: {PINNone, AccessCodeLength, LongInviteIDLength},

	{OneDollarSpotProductID, TargetTypeReferral}: {PINNone, PublicCodeLength, LongInviteIDLength},

	{QnAStageProductID, TargetTypeReferral}:             {PINNone, LongInviteIDLength, 0},
	{QnAStageProductID, TargetTypeQnAStageGuest}:        {PINNone, AccessCodeLength, LongInviteIDLength},
	{QnAStageProductID, TargetTypeQnAStageVoucher}:      {PINNone, VoucherIDLength, 0},
	{QnAStageProductID, TargetTypeQnAStageDiscountCode}: {PINNone, DiscountCodeIDLength, 0},
	{QnAStageProductID, TargetTypeQnAStageFreeShows}:    {PINNone, FreeShowsIDLength, 0},
}

// CodeRuleOf returns the rule for new mass invites of a kind. A kind that is
// not listed needs a PIN.
func CodeRuleOf(product, targetType string) CodeRule {
	if rule, ok := codeRules[CodeKind{product, targetType}]; ok {
		return rule
	}
	return CodeRule{PIN: PINRequired, Length: AccessCodeLength}
}

// NeedsPIN reports whether a new mass invite of this type needs a PIN.
func NeedsPIN(targetType string) bool {
	for kind, rule := range codeRules {
		if kind.TargetType == targetType && rule.PIN == PINNone {
			return false
		}
	}
	return true
}

// IsShortCodeOf reports whether id is a short code that the rules know for
// invites of this type.
func IsShortCodeOf(targetType, id string) bool {
	if IsLongInviteID(id) || !IsMassInviteCode(id) {
		return false
	}
	for kind, rule := range codeRules {
		if kind.TargetType == targetType && (rule.Length == len(id) || rule.Other == len(id)) {
			return true
		}
	}
	return false
}

// CodeRules returns a copy of the rules.
func CodeRules() map[CodeKind]CodeRule { return maps.Clone(codeRules) }

// MayLackPIN reports whether an invite of this type is valid with a PIN and
// without one. It does not depend on codeRules, because an invite that was sent
// without a PIN stays valid when a product asks for PINs again. Such an invite
// is reached only through facade4invitus.ProductKinds. Kinds that never have a
// PIN, for example a room code, have their own validation.
func MayLackPIN(targetType string) bool {
	switch targetType {
	case TargetTypeCMReferral, TargetTypeCMGroup, TargetTypeCMVoucher, TargetTypeQnAStageGuest, TargetTypeCommitment:
		return true
	}
	return false
}
