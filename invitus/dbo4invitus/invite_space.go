package dbo4invitus

import (
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/validation"
)

// InviteSpace a summary on space for which an invitation has been created
type InviteSpace struct {
	//ID    coretypes.SpaceID   `json:"id,omitempty" firestore:"id,omitempty"`
	Type  coretypes.SpaceType `json:"type" firestore:"type"`
	Title string              `json:"title,omitempty" firestore:"title,omitempty"`
	// Locale is the space's preferred locale code5 (e.g. "en-UK", "ru-RU"),
	// captured from the space at invite-creation time. It is the REAL recipient
	// locale used to localise the invite message (email subject/body, SMS text),
	// replacing the previous en-UK hardcoded default. Optional/additive: empty
	// when the space has no preferred locale set, in which case the renderer falls
	// back to en-UK (preserving prior English-only behaviour).
	Locale string `json:"locale,omitempty" firestore:"locale,omitempty"`
}

// Validate returns error if not valid
func (v InviteSpace) Validate() error {
	//if v.InviteID == "" {
	//	return validation.NewErrRecordIsMissingRequiredField("id")
	//}
	//if v.ID == "" {
	//	return validation.NewErrRecordIsMissingRequiredField("id")
	//}
	if v.Type == "" {
		return validation.NewErrRecordIsMissingRequiredField("type")
	}
	switch v.Type {
	case "family":
		// Can be empty
	default:
		if v.Title == "" {
			return validation.NewErrRecordIsMissingRequiredField("title")
		}
	}
	return nil
}
