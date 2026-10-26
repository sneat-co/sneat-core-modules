package facade4spaceus

import (
	"fmt"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
	"slices"
)

// The server's registered profile binds the global URL namespace to its owner.
func validatePublicSlugNamespace(namespace slugs.Namespace) error {
	if err := slugs.ValidateNamespace(namespace); err != nil {
		return err
	}
	if namespace.SpaceID != "" {
		return fmt.Errorf("%w: public space namespace must be global", facade.ErrBadRequest)
	}
	profile, ok := extension.LookupSpaceProfile(namespace.ExtensionID)
	if !ok || profile.SlugKind == "" || profile.SlugKind != namespace.Kind {
		return fmt.Errorf("%w: namespace does not match its registered extension profile", facade.ErrBadRequest)
	}
	return nil
}

func validatePublicSlugOwner(namespace slugs.Namespace, space *dbo4spaceus.SpaceDbo) error {
	if err := validatePublicSlugNamespace(namespace); err != nil {
		return err
	}
	if !slices.Contains(space.Modules, string(namespace.ExtensionID)) {
		return fmt.Errorf("%w: space does not belong to slug extension", facade.ErrBadRequest)
	}
	return nil
}

// Retired namespace text is never interpreted as ownership. A retained space
// remains loadable, but stale denormalized slug metadata is not authority.
func validateStoredPublicSlug(space *dbo4spaceus.SpaceDbo) error {
	if space.PublicSlug == nil {
		return fmt.Errorf("%w: public slug has no explicit scope", facade.ErrBadRequest)
	}
	if err := validatePublicSlugOwner(space.PublicSlug.Scope, space); err != nil {
		return fmt.Errorf("%w: public slug has no valid explicit scope: %v", facade.ErrBadRequest, err)
	}
	return nil
}
