package facade4linkage

import (
	"context"
	"errors"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

// RelatedSubPathUpdateRequest asks an owning extension to update the reciprocal
// Linkage edge on an embedded item. RelatedItemRef retains its exact SubPath;
// ReciprocalCommand points back to ObjectRef and has already had role direction
// reversed by the generic Linkage facade.
type RelatedSubPathUpdateRequest struct {
	Now               time.Time
	ActorUserID       string
	SpaceID           coretypes.SpaceID
	ObjectRef         dbo4linkage.ItemRef
	RelatedItemRef    dbo4linkage.ItemRef
	ReciprocalCommand dbo4linkage.RelationshipItemRolesCommand
}

// RelatedSubPathResolver is host-bound and dispatches to the extension that
// owns RelatedItemRef. It must perform all reads, current membership checks,
// exact stable-subpath resolution and protected-lifecycle validation before
// returning staged updates. It must not write or start a nested transaction.
type RelatedSubPathResolver interface {
	PlanRelatedSubPathUpdate(ctx context.Context, tx dal.ReadwriteTransaction, request RelatedSubPathUpdateRequest) ([]record.Updates, error)
}

type relatedSubPathResolverContextKey struct{}

// WithRelatedSubPathResolver binds the host's extension dispatcher to one
// request context. A nil resolver is rejected so a subpath can never silently
// fall through to its parent document.
func WithRelatedSubPathResolver(ctx context.Context, resolver RelatedSubPathResolver) context.Context {
	if resolver == nil {
		panic("facade4linkage.WithRelatedSubPathResolver: resolver is nil")
	}
	return context.WithValue(ctx, relatedSubPathResolverContextKey{}, resolver)
}

func relatedSubPathResolverFromContext(ctx context.Context) (RelatedSubPathResolver, error) {
	resolver, ok := ctx.Value(relatedSubPathResolverContextKey{}).(RelatedSubPathResolver)
	if !ok || resolver == nil {
		return nil, errors.New("related item subpath requires a host-bound owner resolver")
	}
	return resolver, nil
}
