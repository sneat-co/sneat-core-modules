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

// ErrPublicSlugAlreadyClaimed is returned by ClaimPublicSlug when the space
// already has a live public slug. Use RenamePublicSlug instead: claiming
// again would silently orphan the previous slugs claim document (it would
// never be tombstoned), which is exactly the failure mode
// slugs' REQ:release-leaves-tombstone exists to prevent.
var ErrPublicSlugAlreadyClaimed = errors.New("space already has a public slug")

// ClaimPublicSlug claims a globally unique, human-readable public slug for a
// space via slugs.Claim, alongside the space record, inside the same
// transaction — so a claim can never be written without its space, or a
// space without its claim (slugs' REQ:claim-joins-the-caller-transaction).
// The claimed slug is also denormalised onto the space record itself (see
// dbo4spaceus.PublicSlugInfo) so rendering the space's canonical public URL
// never needs a query.
//
// The server validates the explicit global namespace against the extension's
// registered profile and the target space's module membership.
//
// This is a different contract from getUniqueSpaceID (used by CreateSpace to
// derive the space's ID): that function generates an ID and resolves
// collisions with an automatic suffix, stripping hyphens in the process.
// ClaimPublicSlug claims exactly the slug the caller supplies — hyphens kept
// — and refuses outright on conflict; it never invents an alternative. See
// sneat-go-core's spec/decisions/0001-slug-claims.md.
func ClaimPublicSlug(
	ctx facade.ContextWithUser,
	request dto4spaceus.ClaimPublicSlugRequest,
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
			if space.Data.PublicSlug != nil {
				if err := validateStoredPublicSlug(space.Data); err != nil {
					return err
				}
				return fmt.Errorf("%w: %q in namespace %q; use RenamePublicSlug to change it",
					ErrPublicSlugAlreadyClaimed, space.Data.PublicSlug.Slug, space.Data.PublicSlug.Scope)
			}

			var claimedBy string
			if user := ctx.User(); user != nil {
				claimedBy = user.GetUserID()
			}
			if space.Data.InviteGate != "" {
				if err = CheckGatedWrite(ctx, tx, GatedWriteParams{
					SpaceID:      request.SpaceID,
					Gate:         space.Data.InviteGate,
					Action:       WriteActionClaimPublicSlug,
					ActorUserID:  claimedBy,
					TargetUserID: claimedBy,
					Payload:      request,
				}); err != nil {
					return err
				}
			}
			claimed, claimErr := slugs.Claim(
				ctx, tx, request.Namespace, request.Slug,
				string(request.SpaceID), dbo4spaceus.PublicSlugTargetKind,
				slugs.WithClaimedBy(claimedBy),
			)
			if claimErr != nil {
				// IsSlugTaken / IsSlugReserved let the caller map this onto
				// its own contract (e.g. an HTTP 409 or 400).
				return claimErr
			}

			info := &dbo4spaceus.PublicSlugInfo{Scope: request.Namespace, Slug: claimed}
			space.Data.PublicSlug = info
			if err = dal4spaceus.TxUpdateSpace(ctx, tx, params.Started, space, []update.Update{
				update.ByFieldName("publicSlug", info),
			}); err != nil {
				return fmt.Errorf("failed to store claimed public slug on space record: %w", err)
			}
			return nil
		},
	)
	return space, err
}
