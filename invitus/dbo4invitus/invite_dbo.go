package dbo4invitus

import (
	"fmt"
	"net/mail"
	"strings"
	"time"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/models/dbprofile"
	"github.com/strongo/validation"
)

var _ core.Validatable = (*InviteDbo)(nil)

// InviteDbo record - used in PersonalInviteDbo and MassInviteDbo
type InviteDbo struct {
	InviteBase
	// SchemaVersion=UnifiedInviteSchemaVersion opts into the canonical Invite +
	// InviteResponse model. The legacy fields remain during migration.
	SchemaVersion int                  `json:"schemaVersion,omitempty" firestore:"schemaVersion,omitempty"`
	Kind          InviteKind           `json:"kind,omitempty" firestore:"kind,omitempty"`
	Target        *Target              `json:"target,omitempty" firestore:"target,omitempty"`
	Visibility    InviteVisibility     `json:"visibility,omitempty" firestore:"visibility,omitempty"`
	RsvpBy        *time.Time           `json:"rsvpBy,omitempty" firestore:"rsvpBy,omitempty"`
	OperationID   string               `json:"operationID,omitempty" firestore:"operationID,omitempty"`
	RequestID     string               `json:"requestID,omitempty" firestore:"requestID,omitempty"`
	ResponseCount int                  `json:"responseCount,omitempty" firestore:"responseCount,omitempty"`
	Going         int                  `json:"going,omitempty" firestore:"going,omitempty"`
	Maybe         int                  `json:"maybe,omitempty" firestore:"maybe,omitempty"`
	Declined      int                  `json:"declined,omitempty" firestore:"declined,omitempty"`
	Adults        int                  `json:"adults,omitempty" firestore:"adults,omitempty"`
	Children      int                  `json:"children,omitempty" firestore:"children,omitempty"`
	Status        InviteStatus         `json:"status" firestore:"status" `
	Pin           string               `json:"pin,omitempty" firestore:"pin,omitempty"`
	SpaceID       coretypes.SpaceID    `json:"spaceID,omitempty" firestore:"spaceID,omitempty"`
	TargetType    string               `json:"targetType,omitempty" firestore:"targetType,omitempty"`
	TargetIDs     []string             `json:"targetIDs,omitempty" firestore:"targetIDs,omitempty"`
	MessageID     string               `json:"messageID" firestore:"messageID"` // e.g. email message ContactID from AWS SES
	CreatedAt     time.Time            `json:"createdAt" firestore:"createdAt"`
	Created       dbmodels.CreatedInfo `json:"created" firestore:"created"`
	Claimed       time.Time            `json:"claimed,omitempty" firestore:"claimed,omitempty"`
	Revoked       time.Time            `json:"revoked,omitempty" firestore:"revoked,omitempty"`
	Sending       time.Time            `json:"sending,omitempty" firestore:"sending,omitempty"`
	Sent          time.Time            `json:"sent,omitempty" firestore:"sent,omitempty"`
	Expires       time.Time            `json:"expires,omitempty" firestore:"expires,omitempty"`
	Space         *InviteSpace         `json:"space,omitempty" firestore:"space,omitempty"`
	Roles         []string             `json:"roles,omitempty" firestore:"roles,omitempty"`
	FromUserID    string               `json:"fromUserID" firestore:"fromUserID"`
	ToUserID      string               `json:"toUserID,omitempty" firestore:"toUserID,omitempty"`
	Message       string               `json:"message,omitempty" firestore:"message,omitempty"`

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

	// Mass invite fields
	Limit         int `json:"limit,omitempty" firestore:"limit,omitempty"`
	AcceptedCount int `json:"acceptedCount,omitempty" firestore:"acceptedCount,omitempty"`
	DeclinedCount int `json:"declinedCount,omitempty" firestore:"declinedCount,omitempty"`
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
	if v.SchemaVersion == UnifiedInviteSchemaVersion {
		return v.validateUnified()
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
	case "", "tracker", "user", "commitment": // known values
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

	if err := v.From.Validate(); err != nil {
		return validation.NewErrBadRecordFieldValue("from", err.Error())
	}
	if v.To != nil {
		if err := v.To.Validate(); err != nil {
			return validation.NewErrBadRecordFieldValue("to", err.Error())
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
	if err := v.validateType(v.Type); err != nil {
		return err
	}
	if v.Type == InviteTypePersonal && v.ToSpaceContactID == "" {
		return validation.NewErrRecordIsMissingRequiredField("toSpaceContactID")
	}
	if v.ToSpaceContactID != "" {
		if v.ToSpaceContactID[0] == ':' {
			return validation.NewErrBadRecordFieldValue("toSpaceContactID", "starts with ':'")
		}
		if v.ToSpaceContactID[len(v.ToSpaceContactID)-1] == ':' {
			return validation.NewErrBadRecordFieldValue("toSpaceContactID", "ends with ':'")
		}
	}

	switch v.Channel {
	case "email":
		if v.Address != "" {
			if address, err := mail.ParseAddress(v.Address); err != nil {
				return validation.NewErrBadRequestFieldValue("address", fmt.Errorf("field channel is 'email': %w", err).Error())
			} else if address.Name != "" {
				return validation.NewErrBadRecordFieldValue("address", "should not have name, only email address")
			} else if v.Address != strings.ToLower(v.Address) {
				return validation.NewErrBadRecordFieldValue("address", "should be in lower case")
			}
		}
	default:
		if ValidateChannel(v.Channel, true) != nil {
			return validation.NewErrBadRecordFieldValue("channel", "unknown channel value: "+string(v.Channel))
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
	if v.Pin == "" {
		return validation.NewErrRecordIsMissingRequiredField("pin")
	}
	return nil
}

func (v InviteDbo) validateUnified() error {
	if err := v.Kind.Validate(); err != nil {
		return err
	}
	if v.Target == nil {
		return validation.NewErrRecordIsMissingRequiredField("target")
	}
	if err := v.Target.Validate(); err != nil {
		return err
	}
	if err := ValidateChannel(v.Channel, true); err != nil {
		return err
	}
	if v.Status == "" {
		return validation.NewErrRecordIsMissingRequiredField("status")
	}
	if !IsKnownInviteStatus(v.Status) {
		return validation.NewErrBadRecordFieldValue("status", "unknown value: "+string(v.Status))
	}
	if v.Status == InviteStatusAccepted || v.Status == InviteStatusDeclined {
		return validation.NewErrBadRecordFieldValue("status", "accepted/declined are response states in the unified model")
	}
	if strings.TrimSpace(v.FromUserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("fromUserID")
	}
	if v.From.UserID != v.FromUserID {
		return validation.NewErrBadRecordFieldValue("fromUserID", "does not match from.userID")
	}
	switch v.Kind {
	case InviteKindTargeted:
		if strings.TrimSpace(v.ToUserID) == "" {
			return validation.NewErrRecordIsMissingRequiredField("toUserID")
		}
		if v.To == nil || v.To.UserID != v.ToUserID {
			return validation.NewErrBadRecordFieldValue("toUserID", "does not match to.userID")
		}
		if v.Limit != 0 {
			return validation.NewErrBadRecordFieldValue("limit", "is only supported for open invites")
		}
	case InviteKindOpen:
		if v.ToUserID != "" || v.To != nil {
			return validation.NewErrBadRecordFieldValue("toUserID", "must be empty for an open invite")
		}
		if v.Limit < 0 {
			return validation.NewErrBadRecordFieldValue("limit", "must not be negative")
		}
	}
	if err := v.Visibility.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(v.OperationID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("operationID")
	}
	if strings.TrimSpace(v.RequestID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	if v.CreatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("createdAt")
	}
	if v.Expires.Before(v.CreatedAt) && !v.Expires.IsZero() {
		return validation.NewErrBadRecordFieldValue("expires", "must be after createdAt")
	}
	if v.RsvpBy != nil && v.RsvpBy.Before(v.CreatedAt) {
		return validation.NewErrBadRecordFieldValue("rsvpBy", "must be after createdAt")
	}
	for name, count := range map[string]int{
		"responseCount": v.ResponseCount,
		"going":         v.Going,
		"maybe":         v.Maybe,
		"declined":      v.Declined,
		"adults":        v.Adults,
		"children":      v.Children,
	} {
		if count < 0 {
			return validation.NewErrBadRecordFieldValue(name, "must not be negative")
		}
	}
	if v.ResponseCount != v.Going+v.Maybe+v.Declined {
		return validation.NewErrBadRecordFieldValue("responseCount", "must equal going + maybe + declined")
	}
	if v.Kind == InviteKindOpen && v.Limit > 0 && v.ResponseCount > v.Limit {
		return validation.NewErrBadRecordFieldValue("responseCount", "must not exceed limit")
	}
	return nil
}
