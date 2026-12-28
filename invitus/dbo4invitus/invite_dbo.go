package dbo4invitus

import (
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/models/dbprofile"
	"github.com/strongo/validation"
)

var _ core.Validatable = (*InviteDbo)(nil)

// CommittedMe (sneat-co/commitius) invite target types. Invitus carries the
// claimable token; CommittedMe owns every rule about what a claim grants.
const (
	TargetTypeCMReferral = "cm_referral" // TargetIDs = [referrerUserID]
	TargetTypeCMGroup    = "cm_group"    // TargetIDs = [groupID, inviterUserID]
	TargetTypeCMVoucher  = "cm_voucher"  // TargetIDs = [voucherID, codeGeneration]
)

// TargetTypeReferral is the product-neutral referral code shared by every
// product of a referral program (backstage spec videoroomius-referrals).
// TargetIDs = [productID, referrerUserID]. A referral invite is a public code
// that grants nothing, so unlike every other invite it carries NO PIN: Validate
// refuses one. It is a mass invite minted only in process with a reserved ID.
const TargetTypeReferral = "referral"

// ReferralTargetIDsCount is the exact number of TargetIDs of a referral invite.
const ReferralTargetIDsCount = 2

// TargetTypeQnAStageGuest is QnAStage's single-use link inviting one guest to
// one show. TargetIDs = [spaceID, showID, inviterUserID]. It is a spaceless
// mass invite with Limit 1 minted only in process with a reserved ID: the
// Space is named in TargetIDs, never bound, so a claim never confers Space
// membership. QnAStage owns every rule about what a claim grants.
const TargetTypeQnAStageGuest = "qnastage_guest"

// QnAStageGuestTargetIDsCount is the exact number of TargetIDs of an QnAStage
// guest invite.
const QnAStageGuestTargetIDsCount = 3

// IsProductOwnedTargetType reports whether only the owning product may mint
// invites of this target type through an in-process API. The public
// create_mass_invite route lets the caller pick target IDs and a PIN.
func IsProductOwnedTargetType(targetType string) bool {
	switch targetType {
	case TargetTypeCMReferral, TargetTypeCMGroup, TargetTypeCMVoucher, TargetTypeReferral, TargetTypeQnAStageGuest,
		TargetTypeQnAStageVoucher, TargetTypeQnAStageDiscountCode, TargetTypeQnAStageFreeShows, TargetTypeHextlersHostDays:
		return true
	}
	return false
}

// IsProductClaimedTargetType reports whether only the invite's own product may
// claim it or change its status. Their owners write them directly, so the
// generic claim refuses them and they cannot carry an InviteGift.
func IsProductClaimedTargetType(targetType string) bool {
	return targetType == TargetTypeReferral || targetType == TargetTypeQnAStageFreeShows ||
		targetType == TargetTypeHextlersHostDays || DiscountTargetProduct(targetType) != ""
}

// InviteDbo record - used in PersonalInviteDbo and MassInviteDbo
type InviteDbo struct {
	InviteBase
	Status     InviteStatus         `json:"status" firestore:"status" `
	Pin        string               `json:"pin,omitempty" firestore:"pin,omitempty"`
	SpaceID    coretypes.SpaceID    `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`
	TargetType string               `json:"targetType,omitempty" firestore:"targetType,omitempty"`
	TargetIDs  []string             `json:"targetIDs,omitempty" firestore:"targetIDs,omitempty"`
	MessageID  string               `json:"messageID" firestore:"messageID"` // e.g. email message ContactID from AWS SES
	CreatedAt  time.Time            `json:"createdAt" firestore:"createdAt"`
	Created    dbmodels.CreatedInfo `json:"created" firestore:"created"`
	Claimed    time.Time            `json:"claimed,omitempty" firestore:"claimed,omitempty"`
	Revoked    time.Time            `json:"revoked,omitempty" firestore:"revoked,omitempty"`
	Sending    time.Time            `json:"sending,omitempty" firestore:"sending,omitempty"`
	Sent       time.Time            `json:"sent,omitempty" firestore:"sent,omitempty"`
	Expires    time.Time            `json:"expires,omitempty" firestore:"expires,omitempty"`
	Space      *InviteSpace         `json:"space,omitempty" firestore:"space,omitempty"`
	Roles      []string             `json:"roles,omitempty" firestore:"roles,omitempty"`
	FromUserID string               `json:"fromUserID" firestore:"fromUserID"`
	ToUserID   string               `json:"toUserID,omitempty" firestore:"toUserID,omitempty"`
	Message    string               `json:"message,omitempty" firestore:"message,omitempty"`

	// Environment is present only on private Hextlers hosting invitations.
	Environment string `json:"environment,omitempty" firestore:"environment,omitempty"`

	HostClaim *HextlersClaim `json:"hostClaim,omitempty" firestore:"hostClaim,omitempty"`

	AcceptedByUserIDs []string `json:"acceptedByUserIDs,omitempty" firestore:"acceptedByUserIDs,omitempty"`
	DeclinedByUserIDs []string `json:"declinedByUserIDs,omitempty" firestore:"declinedByUserIDs,omitempty"`

	InlineQueryID   string `json:"inlineQueryID,omitempty" firestore:"inlineQueryID,omitempty"`
	InlineMessageID string `json:"inlineMessageID,omitempty" firestore:"inlineMessageID,omitempty"`

	// TODO: Document purpose
	Attempts int `json:"attempts,omitempty" firestore:"attempts,omitempty"`

	// Personal invite fields
	Address          string            `json:"address,omitempty" firestore:"address,omitempty"` // Can be empty for a channel=link
	ToSpaceContactID string            `json:"toSpaceContactId" firestore:"toSpaceContactId"`   // in format "<SPACE_ID>:<MEMBER_ID>"
	ToAvatar         *dbprofile.Avatar `json:"toAvatar,omitempty" firestore:"toAvatar,omitempty"`

	// MemberRole is the const4contactus.SpaceMemberRole granted to the
	// invitee's contact-in-space record when this personal invite is claimed
	// (see facade4invitus.updateContactusSpaceRecord). It is distinct from
	// Roles above, which seeds the invitee's own account-level Space roles
	// (dbo4userus.UserSpaceBrief.Roles) and is unrelated to space-content
	// authority.
	//
	// Empty means the invite predates this field (or intentionally omits it),
	// and the claim path falls back to const4contactus.SpaceMemberRoleMember
	// -- today's behaviour -- so every invite pending before this field
	// existed keeps working unchanged. A caller creating a player invite sets
	// this to "customer" so the invitee is added as a customer, never a
	// member (founder ruling, 2026-08-19: on a venue Space, member means
	// employee and can manage venue content).
	MemberRole string `json:"memberRole,omitempty" firestore:"memberRole,omitempty"`

	// Product is the product the invite was minted for (a wallet product slug,
	// e.g. "committedme"). Invite types stay product-neutral and one type can
	// serve two products, so the creating product states it. An attached Gift is
	// credited to this product's wallet and requires it at creation. Empty means
	// the invite predates this field: it can still be accepted but carries no gift.
	Product string `json:"product,omitempty" firestore:"product,omitempty"`

	// Gate is the invite gate of the Space (dbo4spaceus.SpaceDbo.InviteGate)
	// stamped when the invite was minted. Empty means ungated. A claim treats
	// the invite as gated by Gate, or by its Space's current InviteGate when
	// Gate is empty, and refuses it unless the caller passed the matching
	// facade4invitus.AllowGate. The copy lets claim paths that never load the
	// Space (facade4invitus.ClaimInvite) refuse a gated invite with no extra
	// read.
	Gate string `json:"gate,omitempty" firestore:"gate,omitempty"`

	// Mass invite fields
	Limit         int `json:"limit,omitempty" firestore:"limit,omitempty"`
	AcceptedCount int `json:"acceptedCount,omitempty" firestore:"acceptedCount,omitempty"`
	DeclinedCount int `json:"declinedCount,omitempty" firestore:"declinedCount,omitempty"`

	// ReservedCount is the number of checkouts holding a reserved claim of
	// an QnAStage discount code (D2). AcceptedCount counts its consumed ones.
	ReservedCount int `json:"reservedCount,omitempty" firestore:"reservedCount,omitempty"`

	// DiscountClaim is the one claim of an QnAStage voucher (D1).
	DiscountClaim *DiscountClaim `json:"discountClaim,omitempty" firestore:"discountClaim,omitempty"`

	// GrantUnits is the number of free shows on a QnAStage free-show code or
	// the fixed whole days on a Hextlers hosting invitation. GrantBand is the
	// audience band on a free-show code.
	GrantUnits int    `json:"grantUnits,omitempty" firestore:"grantUnits,omitempty"`
	GrantBand  string `json:"grantBand,omitempty" firestore:"grantBand,omitempty"`

	// Gift is an optional wallet promo credit granted once to each person who
	// accepts this invite. Only a generic-claimable product-owned mass invite
	// may carry one.
	Gift *InviteGift `json:"gift,omitempty" firestore:"gift,omitempty"`
}

func (v InviteDbo) IsClaimed() bool {
	return !v.Claimed.IsZero() || v.Status == InviteStatusAccepted || v.Status == InviteStatusDeclined
}

func (v InviteDbo) validateType(expected InviteType) error {
	if v.Type == "" {
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	if v.Type != expected {
		return validation.NewErrBadRecordFieldValue("type", fmt.Sprintf("expected to have value '%s', got: %s", expected, v.Type))
	}
	return nil
}

// Validate validates record
func (v InviteDbo) Validate() error {
	if v.TargetType == TargetTypeHextlersHostDays {
		return v.validateHextlersHosting()
	}
	if v.Environment != "" || v.HostClaim != nil {
		return validation.NewErrBadRecordFieldValue("environment", "only private hosting invitations carry environment or claim evidence")
	}
	if err := v.InviteBase.Validate(); err != nil {
		return err
	}

	if v.Status == "" {
		return validation.NewErrRecordIsMissingRequiredField("status")
	} else if !IsKnownInviteStatus(v.Status) {
		return validation.NewErrBadRecordFieldValue("status", "unknown value: "+string(v.Status))
	}

	if v.TargetType == "" && len(v.TargetIDs) > 0 {
		return validation.NewErrRecordIsMissingRequiredField("targetType")
	}
	if v.FromUserID == "" {
		return validation.NewErrRecordIsMissingRequiredField("fromUserID")
	}
	if v.From.UserID != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("fromUserID", "does not match from.UserID")
	}
	if len(v.TargetIDs) == 0 && v.TargetType != "" {
		return validation.NewErrRecordIsMissingRequiredField("targetIDs")
	}
	switch v.TargetType {
	case "", "tracker", "user", "commitment", // known values
		TargetTypeCMReferral, TargetTypeCMGroup, TargetTypeCMVoucher, // CommittedMe (commitius) invites
		TargetTypeReferral,                                        // product-neutral referral code
		TargetTypeQnAStageGuest,                                   // QnAStage show guest
		TargetTypeQnAStageVoucher, TargetTypeQnAStageDiscountCode, // QnAStage first-purchase discounts
		TargetTypeQnAStageFreeShows: // QnAStage free-show codes
	default:
		return validation.NewErrBadRecordFieldValue("targetType", "unknown value: "+v.TargetType)
	}
	for i, targetID := range v.TargetIDs {
		if targetID == "" {
			return validation.NewErrRecordIsMissingRequiredField(fmt.Sprintf("targetIDs[%d]", i))
		}
		if strings.TrimSpace(targetID) != targetID {
			return validation.NewErrBadRecordFieldValue(fmt.Sprintf("targetIDs[%d]", i), "should not have leading or trailing spaces")
		}
	}

	if v.SpaceID == "" && v.Space != nil {
		return validation.NewErrRecordIsMissingRequiredField("spaceID")
	}

	if err := v.Created.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("created", err.Error())
	}

	if v.Space != nil {
		if err := v.Space.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("space", err.Error())
		}
	}

	if v.SpaceID != "" && len(v.Roles) == 0 {
		return validation.NewErrRecordIsMissingRequiredField("roles")
	}
	for i, role := range v.Roles {
		if strings.TrimSpace(role) == "" {
			return validation.NewErrRecordIsMissingRequiredField(fmt.Sprintf("roles[%d]", i))
		}
	}
	// MemberRole is intentionally not checked against a well-known-role list
	// here: this package must stay decoupled from const4contactus's exact
	// release, matching how Roles above is validated. It is only ever
	// rejected for being present-but-blank.
	if v.MemberRole != "" && strings.TrimSpace(v.MemberRole) == "" {
		return validation.NewErrBadRecordFieldValue("memberRole", "should not be blank")
	}
	if err := dbo4spaceus.ValidateInviteGate(v.Gate); err != nil {
		return validation.NewErrBadRecordFieldValue("gate", err.Error())
	}
	if v.Type == InviteTypePersonal && v.ToSpaceContactID == "" {
		return validation.NewErrRecordIsMissingRequiredField("toSpaceContactID")
	}
	// A mass invite must not carry the PERSONAL claim path's target proof.
	// InviteBase.Validate already refuses `to` on a mass invite, but
	// toSpaceContactID lives on this struct and was permitted on any type --
	// so a mass record could be stored carrying the very field
	// validatePersonalInviteClaimTarget matches against. Refuse it at the
	// source rather than relying on the sibling `to` rule, whose own comment
	// contemplates being relaxed to store a distribution channel.
	if v.Type == InviteTypeMass && v.ToSpaceContactID != "" {
		return validation.NewErrBadRecordFieldValue("toSpaceContactID",
			"mass invite can not have 'toSpaceContactID' value")
	}
	if v.ToSpaceContactID != "" {
		if v.ToSpaceContactID[0] == ':' {
			return validation.NewErrBadRecordFieldValue("toSpaceContactID", "starts with ':'")
		}
		if v.ToSpaceContactID[len(v.ToSpaceContactID)-1] == ':' {
			return validation.NewErrBadRecordFieldValue("toSpaceContactID", "ends with ':'")
		}
	}

	if v.Channel == "email" && v.Address != "" {
		if address, err := mail.ParseAddress(v.Address); err != nil {
			return validation.NewErrBadRequestFieldValue("address", fmt.Errorf("field channel is 'email': %w", err).Error())
		} else if address.Name != "" {
			return validation.NewErrBadRecordFieldValue("address", "should not have name, only email address")
		} else if v.Address != strings.ToLower(v.Address) {
			return validation.NewErrBadRecordFieldValue("address", "should be in lower case")
		}
	}
	if !v.ComposeOnly && v.Type == InviteTypePersonal && v.Address == "" {
		// SMS invites are addressed by phone (E.164), not an email-derived Address,
		// so an sms recipient satisfies the "has a delivery target" requirement via
		// To.Phone instead (notifications-convergence SMS adoption). Additive: every
		// other channel still requires Address exactly as before.
		isSmsWithPhone := v.Channel == "sms" && v.To != nil && strings.TrimSpace(v.To.Phone) != ""
		if !isSmsWithPhone {
			return validation.NewErrRecordIsMissingRequiredField("address")
		}
	}
	if v.ReservedCount < 0 {
		return validation.NewErrBadRecordFieldValue("reservedCount", "can not be negative")
	}
	if v.AcceptedCount < 0 {
		return validation.NewErrBadRecordFieldValue("acceptedCount", "can not be negative")
	}
	if v.Product != "" && !productSlugPattern.MatchString(v.Product) {
		return validation.NewErrBadRecordFieldValue("product", "must be a lowercase slug like committedme")
	}
	if v.Gift != nil {
		if err := v.validateGift(); err != nil {
			return err
		}
	}
	if v.TargetType == TargetTypeQnAStageFreeShows {
		return v.validateFreeShows()
	}
	if v.GrantUnits != 0 || v.GrantBand != "" {
		return validation.NewErrBadRecordFieldValue("grantUnits", "only free-show or private hosting invitations carry grant units")
	}
	if DiscountTargetProduct(v.TargetType) != "" {
		return v.validateDiscountInvite()
	}
	if v.DiscountClaim != nil || v.ReservedCount != 0 {
		return validation.NewErrBadRecordFieldValue("discountClaim", "only a discount invite carries a claim or reservedCount")
	}
	if v.TargetType == TargetTypeReferral {
		return v.validateReferral()
	}
	if v.Pin == "" {
		return validation.NewErrRecordIsMissingRequiredField("pin")
	}
	if v.TargetType == TargetTypeQnAStageGuest {
		return v.validateQnAStageGuest()
	}
	return nil
}

// validateQnAStageGuest checks what only an QnAStage guest invite must
// satisfy: a single-use, spaceless mass invite naming exactly
// [spaceID, showID, inviterUserID], minted by that inviter.
func (v InviteDbo) validateQnAStageGuest() error {
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("type", "an QnAStage guest invite must be a mass invite")
	}
	if v.Limit != 1 {
		return validation.NewErrBadRecordFieldValue("limit", "an QnAStage guest invite is single use (limit 1)")
	}
	if len(v.TargetIDs) != QnAStageGuestTargetIDsCount {
		return validation.NewErrBadRecordFieldValue("targetIDs", "an QnAStage guest invite needs exactly [spaceID, showID, inviterUserID]")
	}
	if v.TargetIDs[2] != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("targetIDs", "the inviter must be the invite's creator")
	}
	// The Space is named in TargetIDs only: a bound Space (SpaceID, and so
	// Space, which requires SpaceID) would let a claim confer membership.
	if v.SpaceID != "" {
		return validation.NewErrBadRecordFieldValue("spaceID", "an QnAStage guest invite is spaceless")
	}
	if len(v.Roles) > 0 || v.MemberRole != "" {
		return validation.NewErrBadRecordFieldValue("roles", "an QnAStage guest invite grants no Space role")
	}
	return nil
}

// validateReferral checks what only a referral invite must satisfy: a public,
// PIN-less, spaceless mass invite naming exactly [productID, referrerUserID].
func (v InviteDbo) validateReferral() error {
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("type", "a referral invite must be a mass invite")
	}
	if v.Pin != "" {
		return validation.NewErrBadRecordFieldValue("pin", "a referral invite is a public code and must not have a PIN")
	}
	if len(v.TargetIDs) != ReferralTargetIDsCount {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a referral invite needs exactly [productID, referrerUserID]")
	}
	if v.TargetIDs[1] != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("targetIDs", "the referrer must be the invite's creator")
	}
	if v.SpaceID != "" {
		return validation.NewErrBadRecordFieldValue("spaceID", "a referral invite is spaceless")
	}
	return nil
}
