package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/strongo/validation"
)

// RenamePublicSlugRequest renames a space's current public slug to NewSlug.
//
// Namespace must match the namespace the space's current public slug is
// claimed under — slugs.Rename operates within a single namespace, so
// RenamePublicSlug refuses a mismatch rather than silently renaming across
// namespaces (see facade4spaceus.RenamePublicSlug).
type RenamePublicSlugRequest struct {
	SpaceRequest
	Namespace slugs.Namespace `json:"namespace"`
	NewSlug   string          `json:"newSlug"`
}

// Validate validates request
func (v RenamePublicSlugRequest) Validate() error {
	if err := v.SpaceRequest.Validate(); err != nil {
		return err
	}
	if err := slugs.ValidateNamespace(v.Namespace); err != nil {
		return validation.NewErrBadRequestFieldValue("namespace", err.Error())
	}
	if v.Namespace.SpaceID != "" {
		return validation.NewErrBadRequestFieldValue("namespace.spaceID", "public space namespaces must be global")
	}
	if strings.TrimSpace(v.NewSlug) == "" {
		return validation.NewErrRequestIsMissingRequiredField("newSlug")
	}
	return nil
}
