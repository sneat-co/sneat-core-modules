package facade4linkage

import (
	"context"
	"fmt"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// spaceLinkOwnerRoles is the single Core canonical role a caller must hold on
// both endpoint Spaces to establish or remove a Space link without an
// external claim. Per competios decision 0009, "owner" is reserved for
// membership changes and other critical settings, while "member" governs
// day-to-day content. A Space-to-Space link is a structural association
// between two whole Spaces -- closer to a critical setting than to content,
// and Linkage is Core-level infrastructure shared by every module, not a
// content-management surface for any one of them -- so this authorizer
// requires "owner", not "member".
var spaceLinkOwnerRoles = []string{const4contactus.SpaceMemberRoleOwner}

// SpaceLinkOwnerAuthorizer is the Core Space link authorizer: it grants
// authority to add or remove a Space-to-Space Linkage edge only to a caller
// who currently holds the "owner" role on both endpoint Spaces. It never
// interprets or honours dto4linkage.SpaceLinkProof.ID -- no external one-use
// claim registry exists at the Core level, so any non-empty proof ID is
// refused rather than silently accepted or misinterpreted. A domain module
// that needs a claim-based path (e.g. an invited co-owner who does not yet
// hold direct authority over both Spaces) must inject its own
// SpaceLinkAuthorizer per the interface's design; this implementation only
// ever covers the "empty Proof.ID" / direct-dual-authority branch documented
// on dto4linkage.SpaceLinkProof.
type SpaceLinkOwnerAuthorizer struct {
	access contract4spaceus.AccessAuthority
}

var _ SpaceLinkAuthorizer = SpaceLinkOwnerAuthorizer{}

// NewSpaceLinkOwnerAuthorizer wires the authorizer to Core's existing current-
// state Space access reader. Callers should normally pass
// facade4spaceus.NewCurrentSpaceAccessAuthority() -- this authorizer never
// reads Space or User persistence records directly, matching every other
// product authority adapter in this codebase (see e.g.
// competios/backend/integration4spaces).
func NewSpaceLinkOwnerAuthorizer(access contract4spaceus.AccessAuthority) SpaceLinkOwnerAuthorizer {
	if access == nil {
		panic("facade4linkage.NewSpaceLinkOwnerAuthorizer: access authority is nil")
	}
	return SpaceLinkOwnerAuthorizer{access: access}
}

// AuthorizeSpaceLink implements SpaceLinkAuthorizer. It deliberately reads
// current Space/role state through contract4spaceus.AccessAuthority using ctx
// rather than the supplied tx: this mirrors every other Space role-authority
// adapter in the codebase (competios/backend/integration4spaces.
// TournamentSeriesAuthority and CompetitionAuthority), which likewise call
// AccessAuthority.AuthorizeCurrentRoles from outside the caller's write
// transaction. The tx parameter exists on the interface for an owner module
// that must atomically consume an external one-use claim in the same
// transaction as the Linkage write; this authorizer has no such claim state
// to protect, so it does not use tx.
func (a SpaceLinkOwnerAuthorizer) AuthorizeSpaceLink(
	ctx context.Context,
	_ dal.ReadwriteTransaction,
	request SpaceLinkAuthorizationRequest,
) error {
	if a.access == nil {
		return fmt.Errorf("SpaceLinkOwnerAuthorizer has no AccessAuthority")
	}
	if strings.TrimSpace(request.ActorID) == "" {
		return fmt.Errorf("%w: Space link authorization requires an actor", facade.ErrUnauthorized)
	}
	// Reserved roles are refused BEFORE the owner check, so holding "owner" on
	// both endpoint Spaces buys nothing here. Without this, a caller who happens
	// to own two Spaces could mint an edge carrying another module's role names
	// through the public route with none of that module's preconditions met --
	// a forged edge that becomes a forged grant the moment any consumer reads
	// an edge as evidence.
	for role, end := range map[dbo4linkage.RelationshipRoleID]string{
		request.Roles.Source: "sourceRole",
		request.Roles.Target: "targetRole",
	} {
		if owner, reserved := const4linkage.SpaceLinkRoleOwner(string(role)); reserved {
			return fmt.Errorf(
				"%w: %s %q is reserved to the %s module, which owns its own SpaceLinkAuthorizer",
				facade.ErrForbidden, end, role, owner)
		}
	}
	if request.Proof.ID != "" {
		return fmt.Errorf(
			"%w: SpaceLinkOwnerAuthorizer supports only direct dual-Space owner authority; external claim proofs are not configured",
			facade.ErrUnauthorized)
	}
	if err := a.access.AuthorizeCurrentRoles(ctx, request.SourceSpaceID, request.ActorID, spaceLinkOwnerRoles); err != nil {
		return fmt.Errorf("source Space owner authority required: %w", err)
	}
	if err := a.access.AuthorizeCurrentRoles(ctx, request.TargetSpaceID, request.ActorID, spaceLinkOwnerRoles); err != nil {
		return fmt.Errorf("target Space owner authority required: %w", err)
	}
	return nil
}
