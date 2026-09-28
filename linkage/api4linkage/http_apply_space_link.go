package api4linkage

import (
	"net/http"
	"sync"

	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/sneat-co/sneat-go-core/facade"
)

// coreSpaceLinkFacade is the Core-default Space link write path.
//
// SpaceLinkFacade deliberately has no global policy registration: an owner
// module that needs a claim-based path constructs its own facade with its own
// SpaceLinkAuthorizer. What this route adds is the one policy Core itself can
// state without knowing any module's domain — a caller who currently holds
// "owner" on both endpoint Spaces may link or unlink them directly. Anything
// beyond that, including every external claim proof, is refused here (see
// facade4linkage.SpaceLinkOwnerAuthorizer) and belongs on the owning module's
// own route.
//
// Built once, lazily: NewCurrentSpaceAccessAuthority holds no per-request
// state and reads current Space membership and roles fresh on every call.
var coreSpaceLinkFacade = sync.OnceValue(func() facade4linkage.SpaceLinkFacade {
	return facade4linkage.NewSpaceLinkFacade(
		facade4linkage.NewSpaceLinkOwnerAuthorizer(facade4spaceus.NewCurrentSpaceAccessAuthority()),
	)
})

// httpApplySpaceLink adds or removes one directed Space-to-Space Linkage edge.
//
// The request body is dto4linkage.SpaceLinkCommand, whose Validate() runs
// before any record is read. The actor is never taken from the body: it is the
// authenticated user, exactly as SpaceLinkFacade.Apply requires.
//
// The command is idempotent by construction — re-applying the same directed
// role pair is a null action, and a *different* pair on an existing edge is
// rejected rather than merged, because WithRelatedAndIDs stores role sets
// rather than pair instances and a second pair could not later be removed
// safely.
var applySpaceLink = func(ctx facade.ContextWithUser, request dto4linkage.SpaceLinkCommand) error {
	return coreSpaceLinkFacade().Apply(ctx, request)
}

func httpApplySpaceLink(w http.ResponseWriter, r *http.Request) {
	var request dto4linkage.SpaceLinkCommand
	apicore.HandleAuthenticatedRequestWithBody(w, r, &request, verify.DefaultJsonWithAuthRequired, http.StatusNoContent,
		func(ctx facade.ContextWithUser) (any, error) {
			return nil, applySpaceLink(ctx, request)
		})
}
