package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/strongo/validation"
)

// ClaimPublicSlugRequest claims a public slug for a space.
//
// Namespace explicitly names the extension and public claim kind. The server
// checks its registered profile and the space's extension membership. SpaceID
// inside Namespace is rejected: public-space names use a global owner scope.
type ClaimPublicSlugRequest struct {
	SpaceRequest
	Namespace slugs.Namespace `json:"namespace"`
	Slug      string          `json:"slug"`
}

// Validate validates request
func (v ClaimPublicSlugRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if err := slugs.ValidateNamespace(v.Namespace); err != nil {
		return validation.NewErrBadRequestFieldValue("namespace", err.Error())
	}
	if v.Namespace.SpaceID != "" {
		return validation.NewErrBadRequestFieldValue("namespace.spaceID", "public space namespaces must be global")
	}
	if strings.TrimSpace(v.Slug) == "" {
		return validation.NewErrRequestIsMissingRequiredField("slug")
	}
	return nil
}
