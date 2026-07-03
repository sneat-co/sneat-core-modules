package dbo4invitus

import (
	"fmt"
	"net/mail"
	"strings"

	"github.com/strongo/validation"
)

// InviteContact holds invitation contact data
type InviteContact struct {
	Channel InviteChannel `json:"channel,omitempty" firestore:"channel,omitempty"`
	Address string        `json:"address,omitempty" firestore:"address,omitempty"`
	// Phone is the contact's phone number in E.164 form (e.g. "+15551234567").
	// It is the delivery target for the SMS invite channel (notifications-
	// convergence SMS adoption). Optional/additive: it is only required for a
	// channel="sms" recipient (see InviteTo.Validate) and ignored otherwise, so
	// existing email/link/telegram invites are unaffected.
	Phone     string `json:"phone,omitempty" firestore:"phone,omitempty"`
	Title     string `json:"title,omitempty" firestore:"title,omitempty"`
	UserID    string `json:"userID,omitempty" firestore:"userID,omitempty"`
	ContactID string `json:"contactID,omitempty" firestore:"contactID,omitempty"`
}

// Validate returns error if not valid
func (v *InviteContact) Validate() error {
	if err := ValidateChannel(v.Channel, false); err != nil {
		return err
	}
	if v.Channel == "email" && v.Address != "" {
		if _, err := mail.ParseAddress(v.Address); err != nil {
			return validation.NewErrBadRequestFieldValue("address", fmt.Errorf("failed to parse email: %w", err).Error())
		}
	}
	return nil
}

// InviteFrom describes who created the invite
type InviteFrom struct {
	InviteContact
}

// Validate returns error if not valid
func (v InviteFrom) Validate() error {
	if v.UserID == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID")
	}
	//if v.ContactID == "" {
	//	return validation.NewErrRecordIsMissingRequiredField("contactID")
	//}
	if err := v.InviteContact.Validate(); err != nil {
		return err
	}
	return nil
}

// InviteTo record
type InviteTo struct {
	InviteContact
}

// Validate returns error if not valid
func (v *InviteTo) Validate() error {
	if err := v.InviteContact.Validate(); err != nil {
		return err
	}
	if v.Channel == "" {
		return validation.NewErrRecordIsMissingRequiredField("channel")
	}
	if v.Channel == "email" {
		if strings.TrimSpace(v.Address) == "" {
			return validation.NewErrRecordIsMissingRequiredField("address")
		}
		if _, err := mail.ParseAddress(v.Address); err != nil {
			return validation.NewErrBadRecordFieldValue("address", "not a valid email")
		}
	}
	// SMS invite recipients are addressed by phone (E.164), not an email address
	// (notifications-convergence SMS adoption). A phone is therefore required for
	// a channel="sms" recipient — additive: no other channel requires it.
	if v.Channel == "sms" {
		if strings.TrimSpace(v.Phone) == "" {
			return validation.NewErrRecordIsMissingRequiredField("phone")
		}
	}
	const maxTitleLen = 100
	if len(v.Title) > maxTitleLen {
		return validation.NewErrBadRecordFieldValue("title",
			fmt.Sprintf("contact title should not exceed max length of %d, got: %d",
				maxTitleLen, len(v.Title)))
	}
	//if strings.TrimSpace(v.Title) == "" {
	//	return validation.NewErrRecordIsMissingRequiredField("Title")
	//}
	return nil
}
