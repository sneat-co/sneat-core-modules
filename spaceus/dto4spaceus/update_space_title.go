package dto4spaceus

import (
	"strings"

	"github.com/strongo/validation"
)

// UpdateSpaceTitleRequest changes a space's display title.
type UpdateSpaceTitleRequest struct {
	SpaceRequest
	Title string `json:"title"`
}

// Validate validates the request without applying space-type-specific rules.
func (v UpdateSpaceTitleRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(v.Title) == "" {
		return validation.NewErrRequestIsMissingRequiredField("title")
	}
	if v.Title != strings.TrimSpace(v.Title) {
		return validation.NewErrBadRequestFieldValue("title", "must not have leading or trailing whitespace")
	}
	return nil
}
