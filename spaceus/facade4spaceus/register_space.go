package facade4spaceus

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/slugs"
)

// ErrExtensionRegistersNoSpaces is returned when the named extension declared
// no space-registration profile. It is a client error, not a server one: the
// caller asked to register for a product that does not register Spaces.
var ErrExtensionRegistersNoSpaces = errors.New("extension declares no space registration profile")

// RegisterSpace registers a Space for one extension — a school on
// school-portal.app, a venue on gametable.space, a centre on noticeboard.cc, a
// club on sneat.club — from that extension's declared registration profile.
//
// It is the single operation every product's registration flow calls, and it
// replaces the per-product facades that each did a different subset of the work
// (see sneat-specs decision 0006). What it does:
//
//  1. Creates the Space, with the type taken from the profile rather than the
//     request, so a client cannot name a type the extension does not own.
//  2. Records the extension id in SpaceDbo.Modules — the marker that makes this
//     Space a venue/school/centre/club and the axis every module-scoped
//     authorization check reads.
//  3. Stores the registering organisation's country.
//  4. Claims the public slug in the namespace the profile declares.
//
// # Atomicity
//
// Steps 2-4 share one transaction; step 1 owns its own, because CreateSpace
// runs a user worker and claiming a slug runs a space worker, and a Space
// cannot be read by a space worker before it exists. So this is idempotently
// *resumable* rather than atomic: if configuration fails after the Space was
// created, retrying with the same RequestID replays step 1 onto the same Space
// and re-runs the rest, each part of which converges (appending a marker that
// is present, or claiming a slug this Space already holds, are both no-ops).
//
// A caller that retries with a *different* RequestID gets a second Space, which
// is why the registration client mints that id when the form opens rather than
// when it is submitted.
func RegisterSpace(
	ctx facade.ContextWithUser,
	request dto4spaceus.RegisterSpaceRequest,
) (
	response dto4spaceus.RegisterSpaceResponse,
	err error,
) {
	if err = request.Validate(); err != nil {
		return response, err
	}

	profile, ok := extension.LookupSpaceProfile(request.ExtensionID)
	if !ok {
		return response, fmt.Errorf("%w: %s", ErrExtensionRegistersNoSpaces, request.ExtensionID)
	}

	created, err := createSpaceWithCreatorRoles(ctx, dto4spaceus.CreateSpaceRequest{
		Type:      profile.SpaceType,
		Title:     request.Title,
		RequestID: request.RequestID,
	}, profile.CreatorRoles)
	if err != nil {
		return response, fmt.Errorf("failed to create space for extension %s: %w", request.ExtensionID, err)
	}
	response.SpaceID = created.Space.ID

	if err = configureRegisteredSpace(ctx, request, profile, &response); err != nil {
		return response, err
	}
	return response, nil
}

// configureRegisteredSpace performs the part of registration that operates on
// an existing Space: the module marker, the country, and the public slug. Every
// write it makes is a no-op when already applied, so it is safe to re-run after
// a failed registration attempt.
func configureRegisteredSpace(
	ctx facade.ContextWithUser,
	request dto4spaceus.RegisterSpaceRequest,
	profile extension.SpaceRegistrationProfile,
	response *dto4spaceus.RegisterSpaceResponse,
) error {
	moduleID := string(request.ExtensionID)

	err := dal4spaceus.RunSpaceWorkerWithUserContext(ctx, response.SpaceID,
		func(txCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			if err := params.GetRecords(txCtx, tx); err != nil {
				return fmt.Errorf("failed to load the space just created: %w", err)
			}
			space := params.Space
			gate, err := creationAuthorityGate(txCtx, tx, ctx.User().GetUserID())
			if err != nil || space.Data.InviteGate != gate {
				return facade.ErrUnauthorized
			}
			if space.Data.InviteGate != "" {
				if err := CheckGatedWrite(txCtx, tx, GatedWriteParams{
					SpaceID:      response.SpaceID,
					Gate:         space.Data.InviteGate,
					Action:       WriteActionRegisterSpace,
					ActorUserID:  ctx.User().GetUserID(),
					TargetUserID: ctx.User().GetUserID(),
					Payload:      request,
				}); err != nil {
					return err
				}
			}

			if !slices.Contains(space.Data.Modules, moduleID) {
				space.Data.Modules = append(space.Data.Modules, moduleID)
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("modules", space.Data.Modules))
				space.Record.MarkAsChanged()
			}

			if request.CountryID != "" && space.Data.CountryID != request.CountryID {
				space.Data.CountryID = request.CountryID
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("countryID", request.CountryID))
				space.Record.MarkAsChanged()
			}

			if err := claimRegisteredSlug(txCtx, tx, request, profile, params, response); err != nil {
				return err
			}

			response.Modules = append([]string(nil), space.Data.Modules...)
			return nil
		})
	if err != nil {
		return fmt.Errorf("space %s was created but could not be registered for %s: %w",
			response.SpaceID, request.ExtensionID, err)
	}
	return nil
}

// claimRegisteredSlug claims the requested public slug, if the extension has a
// namespace to claim it in and the Space does not already hold one.
//
// A Space that already has a slug keeps it: re-claiming would orphan the
// previous claim document, which is what ClaimPublicSlug refuses outright and
// RenamePublicSlug exists for. On a registration replay that is exactly right —
// the operator gets back the slug they already have.
func claimRegisteredSlug(
	ctx facade.ContextWithUser,
	tx dal.ReadwriteTransaction,
	request dto4spaceus.RegisterSpaceRequest,
	profile extension.SpaceRegistrationProfile,
	params *dal4spaceus.SpaceWorkerParams,
	response *dto4spaceus.RegisterSpaceResponse,
) error {
	space := params.Space

	if space.Data.PublicSlug != nil {
		if err := validateStoredPublicSlug(space.Data); err != nil {
			return err
		}
		expected := slugs.Namespace{ExtensionID: request.ExtensionID, Kind: profile.SlugKind}
		if space.Data.PublicSlug.Scope != expected {
			return fmt.Errorf("%w: existing public slug belongs to a different extension namespace", facade.ErrBadRequest)
		}
		response.PublicSlug = string(space.Data.PublicSlug.Slug)
		return nil
	}
	// A product with no public URL scheme has nothing to claim, and a caller
	// that supplied no slug is not asking for one. Neither is an error.
	if profile.SlugKind == "" || request.Slug == "" {
		return nil
	}

	var claimedBy string
	if user := ctx.User(); user != nil {
		claimedBy = user.GetUserID()
	}
	claimed, err := slugs.Claim(
		ctx, tx, slugs.Namespace{ExtensionID: request.ExtensionID, Kind: profile.SlugKind}, request.Slug,
		string(response.SpaceID), dbo4spaceus.PublicSlugTargetKind,
		slugs.WithClaimedBy(claimedBy),
	)
	if err != nil {
		// Surfaced as-is so the caller can map slugs.IsSlugTaken onto its own
		// contract — a taken slug is a form-level "choose another", not a
		// failed registration the operator can do nothing about.
		return err
	}

	info := &dbo4spaceus.PublicSlugInfo{Scope: slugs.Namespace{ExtensionID: request.ExtensionID, Kind: profile.SlugKind}, Slug: claimed}
	space.Data.PublicSlug = info
	params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("publicSlug", info))
	space.Record.MarkAsChanged()
	response.PublicSlug = string(claimed)
	return nil
}
