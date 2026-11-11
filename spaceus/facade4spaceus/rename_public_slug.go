package facade4spaceus

import (
	"errors"
	"fmt"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
)

// ErrNoPublicSlugToRename is returned by RenamePublicSlug when the space has
// not claimed a public slug yet. Use ClaimPublicSlug for the first claim.
var ErrNoPublicSlugToRename = errors.New("space has no public slug to rename")

// RenamePublicSlug claims request.NewSlug and tombstones the space's current
// public slug as one atomic operation, via slugs.Rename — exposed rather
// than reimplemented, per the Decision's "Rename support, which slugs
// already makes atomic and tombstoning." The tombstoned slug keeps
// resolving (see ResolvePublicSlug), reporting the new slug as its
// successor, so a caller can 301 rather than 404 anyone who still has the
// old URL.
//
// The namespace is fixed to whatever the slug was originally claimed under:
// request.Namespace must match the space's stored dbo4spaceus.PublicSlugInfo,
// so a caller cannot accidentally rename a slug it does not believe it owns
// under a different namespace.
func RenamePublicSlug(
	ctx facade.ContextWithUser,
	request dto4spaceus.RenamePublicSlugRequest,
) (space dbo4spaceus.SpaceEntry, err error) {
	if err = request.Validate(); err != nil {
		return space, err
	}
	err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, request.SpaceID,
		func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			if err = params.GetRecords(ctx, tx); err != nil {
				return fmt.Errorf("failed to load space: %w", err)
			}
			space = params.Space
			if err := validatePublicSlugOwner(request.Namespace, space.Data); err != nil {
				return err
			}
			current := space.Data.PublicSlug
			if current == nil {
				return fmt.Errorf("%w: use ClaimPublicSlug", ErrNoPublicSlugToRename)
			}
			if err := validateStoredPublicSlug(space.Data); err != nil {
				return err
			}
			if current.Scope != request.Namespace {
				return fmt.Errorf("%w: space's public slug is claimed in namespace %q, not %q",
					facade.ErrBadRequest, current.Scope, request.Namespace)
			}

			var claimedBy string
			if user := ctx.User(); user != nil {
				claimedBy = user.GetUserID()
			}
			if space.Data.InviteGate != "" {
				if err = CheckGatedWrite(ctx, tx, GatedWriteParams{
					SpaceID:      request.SpaceID,
					Gate:         space.Data.InviteGate,
					Action:       WriteActionRenamePublicSlug,
					ActorUserID:  claimedBy,
					TargetUserID: claimedBy,
					Payload:      request,
				}); err != nil {
					return err
				}
			}
			claimed, renameErr := slugs.Rename(
				ctx, tx, request.Namespace, string(current.Slug), request.NewSlug,
				string(request.SpaceID), dbo4spaceus.PublicSlugTargetKind,
				slugs.WithClaimedBy(claimedBy),
			)
			if renameErr != nil {
				// IsSlugTaken lets the caller map this onto its own
				// contract; the old slug is left completely untouched.
				return renameErr
			}

			info := &dbo4spaceus.PublicSlugInfo{Scope: request.Namespace, Slug: claimed}
			space.Data.PublicSlug = info
			if err = dal4spaceus.TxUpdateSpace(ctx, tx, params.Started, space, []update.Update{
				update.ByFieldName("publicSlug", info),
			}); err != nil {
				return fmt.Errorf("failed to store renamed public slug on space record: %w", err)
			}
			return nil
		},
	)
	return space, err
}
