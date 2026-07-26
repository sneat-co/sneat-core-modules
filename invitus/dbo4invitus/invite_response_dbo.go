package dbo4invitus

import (
	"strings"
	"time"

	"github.com/strongo/validation"
)

// InviteResponseDbo is the canonical, editable answer to an Invite. It is
// intentionally not a space membership operation.
type InviteResponseDbo struct {
	InviteID        string         `json:"inviteID" firestore:"inviteID"`
	Target          Target         `json:"target" firestore:"target"`
	TargetKey       string         `json:"targetKey" firestore:"targetKey"`
	ResponderUserID string         `json:"responderUserID" firestore:"responderUserID"`
	Status          ResponseStatus `json:"status" firestore:"status"`

	Adults   int    `json:"adults,omitempty" firestore:"adults,omitempty"`
	Children int    `json:"children,omitempty" firestore:"children,omitempty"`
	Dietary  string `json:"dietary,omitempty" firestore:"dietary,omitempty"`
	Comment  string `json:"comment,omitempty" firestore:"comment,omitempty"`

	SelfIdentifiedName       string `json:"selfIdentifiedName,omitempty" firestore:"selfIdentifiedName,omitempty"`
	SelfIdentifiedFamilyName string `json:"selfIdentifiedFamilyName,omitempty" firestore:"selfIdentifiedFamilyName,omitempty"`
	ViaAccount               bool   `json:"viaAccount" firestore:"viaAccount"`

	SubmittedAt time.Time `json:"submittedAt" firestore:"submittedAt"`
	UpdatedAt   time.Time `json:"updatedAt" firestore:"updatedAt"`
	OperationID string    `json:"operationID" firestore:"operationID"`
	RequestID   string    `json:"requestID" firestore:"requestID"`
}

func (v InviteResponseDbo) Validate() error {
	if strings.TrimSpace(v.InviteID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("inviteID")
	}
	if err := v.Target.Validate(); err != nil {
		return err
	}
	if v.TargetKey == "" {
		return validation.NewErrRecordIsMissingRequiredField("targetKey")
	}
	if expected := v.Target.IndexKey(); v.TargetKey != expected {
		return validation.NewErrBadRecordFieldValue("targetKey", "does not match target")
	}
	if strings.TrimSpace(v.ResponderUserID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("responderUserID")
	}
	if err := v.Status.Validate(); err != nil {
		return err
	}
	if v.Adults < 0 {
		return validation.NewErrBadRecordFieldValue("adults", "must not be negative")
	}
	if v.Children < 0 {
		return validation.NewErrBadRecordFieldValue("children", "must not be negative")
	}
	if v.Status == ResponseStatusNo && (v.Adults != 0 || v.Children != 0) {
		return validation.NewErrBadRecordFieldValue("status", "a no response cannot include headcount")
	}
	if len(v.Dietary) > 1_000 {
		return validation.NewErrBadRecordFieldValue("dietary", "must not exceed 1000 characters")
	}
	if len(v.Comment) > 2_000 {
		return validation.NewErrBadRecordFieldValue("comment", "must not exceed 2000 characters")
	}
	if v.SubmittedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("submittedAt")
	}
	if v.UpdatedAt.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("updatedAt")
	}
	if strings.TrimSpace(v.OperationID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("operationID")
	}
	if strings.TrimSpace(v.RequestID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("requestID")
	}
	return nil
}
