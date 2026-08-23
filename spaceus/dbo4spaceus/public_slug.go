package dbo4spaceus

import "github.com/sneat-co/sneat-go-core/slugs"

// PublicSlugTargetKind is the slugs.TargetKind spaceus always claims with:
// every public slug this package claims or renames names a space, so the
// kind is fixed here rather than accepted from callers — unlike Namespace,
// which is opaque and caller-supplied (see facade4spaceus.ClaimPublicSlug).
const PublicSlugTargetKind slugs.TargetKind = "space"

// PublicSlugInfo denormalises the slug claimed for a space via
// slugs.Claim/slugs.Rename onto the space record itself, so rendering the
// space's canonical public URL (e.g. /venue/<slug>) never needs a query: the
// claim document at /slugs/<namespace>/claims/<slug> answers slug -> spaceID
// for routing, and this field answers spaceID -> slug for rendering. See
// sneat-go-core's spec/decisions/0001-slug-claims.md.
//
// A nil PublicSlug on SpaceDbo means the space has not claimed one. That is
// the default for every existing space and remains fully supported — see
// spaceus' public-slug feature, requirement 6 ("purely additive").
type PublicSlugInfo struct {
	// Namespace is the opaque slugs.Namespace the slug was claimed under
	// (e.g. NoticeBoard's "communitycentrum:space"). spaceus never
	// hardcodes a namespace of its own; whichever extension claimed the
	// slug supplied it.
	Namespace slugs.Namespace `json:"namespace" firestore:"namespace"`

	// Slug is the normalised, human-readable slug itself. Unlike the space
	// ID produced by getUniqueSpaceID, hyphens are kept — a readable public
	// URL such as /venue/st-marys-village-hall is the entire point.
	Slug slugs.Slug `json:"slug" firestore:"slug"`
}
