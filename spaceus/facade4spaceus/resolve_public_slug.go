package facade4spaceus

import (
	"context"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
)

// ResolvedPublicSlug is what ResolvePublicSlug returns. It distinguishes a
// slug that was never claimed from one that was claimed and has since been
// released — by RenamePublicSlug or a future release path — per
// slugs.Resolve's contract, so a public-URL router can serve a 404 for the
// first case and a 301 for the second rather than conflating them.
type ResolvedPublicSlug struct {
	// Space is the loaded space. Populated only when Tombstoned is false.
	Space dbo4spaceus.SpaceEntry

	// Tombstoned reports whether the slug used to point at a space but was
	// released (see slugs.ClaimInfo.Tombstoned).
	Tombstoned bool

	// SuccessorSlug is set when Tombstoned is true and the release was a
	// RenamePublicSlug, so the caller can redirect rather than 404.
	SuccessorSlug slugs.Slug
}

// ResolvePublicSlug looks up (namespace, slug) — as claimed via
// ClaimPublicSlug or RenamePublicSlug — and loads the space it names.
//
// It takes no user context because resolving a public slug is how an
// unauthenticated visitor reaches a public URL in the first place; a caller
// that then needs an authorised view of the space can follow up with
// GetSpace.
//
// A slug that was never claimed reports an error for which
// slugs.IsSlugNotFound is true — route that to a 404. A slug that was
// claimed and later released reports Tombstoned true, with SuccessorSlug set
// when the release was a rename — route that to a 301.
func ResolvePublicSlug(ctx context.Context, getter dal.ReadSession, namespace slugs.Namespace, slug string) (resolved ResolvedPublicSlug, err error) {
	if err := validatePublicSlugNamespace(namespace); err != nil {
		return resolved, err
	}
	claim, err := slugs.Resolve(ctx, getter, namespace, slug)
	if err != nil {
		return resolved, err
	}
	if claim.TargetKind != dbo4spaceus.PublicSlugTargetKind {
		// Public namespace ownership does not make a non-space target valid.
		return resolved, fmt.Errorf("public slug %q in namespace %q names a %q, not a space",
			slug, namespace, claim.TargetKind)
	}
	if claim.Tombstoned {
		resolved.Tombstoned = true
		resolved.SuccessorSlug = claim.SuccessorSlug
		return resolved, nil
	}
	if resolved.Space, err = GetSpaceByID(ctx, getter, coretypes.SpaceID(claim.TargetID)); err != nil {
		return resolved, fmt.Errorf("public slug %q in namespace %q resolved to space %q but it could not be loaded: %w",
			slug, namespace, claim.TargetID, err)
	}
	if err := validateStoredPublicSlug(resolved.Space.Data); err != nil {
		return resolved, err
	}
	if resolved.Space.Data.PublicSlug.Scope != namespace {
		return resolved, fmt.Errorf("%w: public slug scope mismatch", facade.ErrBadRequest)
	}
	if err := validatePublicSlugOwner(namespace, resolved.Space.Data); err != nil {
		return resolved, err
	}
	return resolved, nil
}
