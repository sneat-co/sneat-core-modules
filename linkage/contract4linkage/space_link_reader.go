// Package contract4linkage contains stable, storage-neutral contracts for
// trusted readers of generic Space linkage edges.
package contract4linkage

import (
	"context"

	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// DirectedSpaceLink identifies one exact directed linkage pair. The role
// names intentionally retain no global business meaning: a product must bind
// them to its own policy rather than treating any generic Linkage edge as an
// official relationship.
type DirectedSpaceLink struct {
	SourceSpaceID coretypes.SpaceID
	TargetSpaceID coretypes.SpaceID
	Roles         dto4linkage.SpaceLinkRolePair
}

// DirectedSpaceLinkReader is implemented by Core Linkage. It is intended for
// trusted, server-side policy adapters; browser input must never choose its
// source, target, or role pair. A false result covers an absent, reversed,
// differently typed, or legacy-ambiguous edge.
type DirectedSpaceLinkReader interface {
	HasDirectedSpaceLink(context.Context, DirectedSpaceLink) (bool, error)
}
