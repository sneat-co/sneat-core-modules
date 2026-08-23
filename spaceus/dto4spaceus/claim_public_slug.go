package dto4spaceus

import (
	"strings"

	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/strongo/validation"
)

// ClaimPublicSlugRequest claims a public slug for a space.
//
// Namespace is entirely caller-supplied (e.g. NoticeBoard would pass
// "communitycentrum:space") — spaceus never hardcodes one extension's
// namespace into the request. Slug keeps its hyphens: it is normalised by
// slugs.Claim, not by getUniqueSpaceID's hyphen-stripping rules.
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
	if strings.TrimSpace(v.Slug) == "" {
		return validation.NewErrRequestIsMissingRequiredField("slug")
	}
	return nil
}
