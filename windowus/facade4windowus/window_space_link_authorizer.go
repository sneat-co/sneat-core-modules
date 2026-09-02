package facade4windowus

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/facade4linkage"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/facade"
)

// ErrSpaceLinkNotAuthorizedByAWindow is the single uniform refusal of the
// window Space-link path. As everywhere else in this module, "no such window",
// "not your window" and "wrong endpoints" answer identically.
var ErrSpaceLinkNotAuthorizedByAWindow = fmt.Errorf(
	"%w: this Space link is not authorized by a window", facade.ErrForbidden)

// WindowSpaceLinkAuthorizer authorizes the school-Space <-> home-Space edge,
// and is the reason `linkage` gains its first product consumer.
//
// # WHY LINKAGE NEEDED A NEW AUTHORIZER AT ALL
//
// SpaceLinkFacade's only shipped authorizer, SpaceLinkOwnerAuthorizer, requires
// the caller to hold `owner` on BOTH endpoint Spaces. A family enrolling at a
// school holds `owner` on neither, so reuse of the facade is real but it is not
// free: this type is the price.
//
// # THE RULE
//
// The per-subject grant stays in the Window record; the edge says only that
// these two Spaces are connected. So the edge is authorized by the record and
// by nothing else:
//
//   - the command must carry windowus's OWN role pair -- host on the source,
//     home on the target -- so a window proof can never authorize somebody
//     else's edge semantics;
//   - the proof id is a windowID, and the record must exist in the SOURCE
//     Space (the host Space; only a host-side server flow ever writes there);
//   - the record must name the acting user as its holder;
//   - its homeSpaceID must be the target Space, and its hostSpaceID the source;
//   - it must not be revoked, suspended or expired.
//
// That is two-sided by construction: the host side is attested by a record only
// the host can create, and the family side by the actor being its holder. A
// caller who merely ASSERTS the link supplies no record and is refused -- which
// is acceptance criterion `family-asserted-link-is-not-authority`.
//
// **That description covers THIS authorizer, the standalone path, only.** On the
// mint path the actor is the granting host-side user by design, and the family
// side is attested more strongly than by an actor's identity -- by
// assertHolderIsInHomeSpaceTx, which requires the holder to be a member of the
// home Space. See preparedWindowSpaceLinkAuthorizer below.
//
// # ORDERING
//
// The interface's contract is that the authorizer runs after Linkage has read
// both endpoint records and before it mutates either, which is what lets an
// owner consume a one-use proof inside tx without violating Firestore's
// read-before-write rule. This implementation only READS in tx, so it is safe
// under that contract with nothing to consume.
//
// # WHAT IS DELIBERATELY NOT HERE
//
// `remove` is refused. Tearing the edge down belongs with revocation and the
// erasure fan-out, which are host-side acts by an actor who is NOT the holder,
// so authorizing removal from the holder's record would be the wrong rule. It
// fails closed until that path exists, rather than shipping a plausible one.
type WindowSpaceLinkAuthorizer struct{}

var _ facade4linkage.SpaceLinkAuthorizer = WindowSpaceLinkAuthorizer{}

// NewWindowSpaceLinkAuthorizer builds the authorizer. It holds no state: every
// decision is read from the host record inside the caller's transaction.
func NewWindowSpaceLinkAuthorizer() WindowSpaceLinkAuthorizer {
	return WindowSpaceLinkAuthorizer{}
}

// NewWindowSpaceLinkFacade constructs windowus's OWN SpaceLinkFacade.
//
// It must never be replaced by swapping the authorizer on the Core one.
// SpaceLinkFacade binds exactly one authorizer at construction and Linkage
// deliberately has no global policy registration; the Core route
// POST /linkage/apply_space_link is backed by a single sync.OnceValue instance
// wrapping SpaceLinkOwnerAuthorizer. Replacing that instance's authorizer would
// hand the window path's approval rules to every caller of a public route --
// the "widen SpaceLinkFacade globally" hazard in its most direct form.
// linkage/api4linkage carries a test asserting the Core route is still on
// SpaceLinkOwnerAuthorizer after this constructor has been called.
func NewWindowSpaceLinkFacade() facade4linkage.SpaceLinkFacade {
	return facade4linkage.NewSpaceLinkFacade(NewWindowSpaceLinkAuthorizer())
}

// AuthorizeSpaceLink implements facade4linkage.SpaceLinkAuthorizer for the
// STANDALONE path: the record is read from storage inside the caller's
// transaction, and the actor must be the window's own holder.
func (WindowSpaceLinkAuthorizer) AuthorizeSpaceLink(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request facade4linkage.SpaceLinkAuthorizationRequest,
) error {
	if tx == nil {
		return fmt.Errorf("window Space link authorization requires a transaction")
	}
	if strings.TrimSpace(request.ActorID) == "" {
		return fmt.Errorf("%w: window Space link authorization requires an actor", facade.ErrUnauthorized)
	}
	if err := checkWindowLinkCommandShape(request); err != nil {
		return err
	}

	windowID := request.Proof.ID

	// Validate the address before the key builder can panic on it.
	entry, err := dal4windowus.NewWindowEntry(request.SourceSpaceID, windowID, nil)
	if err != nil {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	if err = tx.Get(ctx, entry.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return ErrSpaceLinkNotAuthorizedByAWindow
		}
		return fmt.Errorf("failed to read the window backing this Space link: %w", err)
	}
	window := entry.Data
	if window == nil {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	if err = window.Validate(); err != nil {
		return fmt.Errorf("the window backing this Space link is invalid: %w", err)
	}
	// On the standalone path the family side is attested by the actor BEING the
	// holder. (The mint path attests it differently and more strongly -- see
	// preparedWindowSpaceLinkAuthorizer.)
	if window.HolderUserID != request.ActorID {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	return checkWindowAuthorizesLink(window, request)
}

// preparedWindowSpaceLinkAuthorizer authorizes the edge against a window record
// the CALLER'S TRANSACTION ALREADY HOLDS, instead of re-reading it.
//
// This is what lets the whole mint -- record, mirror and edge -- commit in ONE
// transaction. The record-reading authorizer above cannot: on a first mint the
// record does not exist until the transaction writes it, and Firestore forbids
// reading after the first write. That is a property of an authorizer that
// re-reads its own record, NOT a property of Firestore, and the fix is the same
// read-is-a-precondition-of-the-write shape GrantMirrorSync already uses.
//
// Security is not weakened. The window it is handed is either the dbo the mint
// just built under a host-authority check, or the persisted record read by
// readWindowTx earlier in the SAME transaction -- so it is exactly as
// authoritative as a re-read, and it cannot be stale.
//
// It is deliberately UNEXPORTED and constructed only by WindowMinter.Mint, so
// no route can reach it and no caller can hand it a record of their choosing.
type preparedWindowSpaceLinkAuthorizer struct {
	windowID string
	window   *dbo4windowus.WindowDbo
}

var _ facade4linkage.SpaceLinkAuthorizer = preparedWindowSpaceLinkAuthorizer{}

// AuthorizeSpaceLink implements facade4linkage.SpaceLinkAuthorizer.
func (a preparedWindowSpaceLinkAuthorizer) AuthorizeSpaceLink(
	_ context.Context,
	tx dal.ReadwriteTransaction,
	request facade4linkage.SpaceLinkAuthorizationRequest,
) error {
	if tx == nil {
		return fmt.Errorf("window Space link authorization requires a transaction")
	}
	if strings.TrimSpace(request.ActorID) == "" {
		return fmt.Errorf("%w: window Space link authorization requires an actor", facade.ErrUnauthorized)
	}
	if a.window == nil || a.windowID == "" {
		return fmt.Errorf("prepared window Space link authorizer has no window")
	}
	if err := checkWindowLinkCommandShape(request); err != nil {
		return err
	}
	// The command must be about the very record this authorizer was prepared
	// with. Anything else means the mint built the command wrong.
	if request.Proof.ID != a.windowID {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	if err := a.window.Validate(); err != nil {
		return fmt.Errorf("the window backing this Space link is invalid: %w", err)
	}
	return checkWindowAuthorizesLink(a.window, request)
}

// checkWindowLinkCommandShape holds the checks that need no record: the action,
// the role pair windowus owns, and a well-formed proof id.
func checkWindowLinkCommandShape(request facade4linkage.SpaceLinkAuthorizationRequest) error {
	// Removal is not this module's to grant yet -- see WindowSpaceLinkAuthorizer's
	// type comment. Said out loud rather than folded into the uniform refusal,
	// because it is a capability gap and not a policy decision about the caller.
	if request.Action != dto4linkage.SpaceLinkActionAdd {
		return fmt.Errorf(
			"%w: window Space link action %q is not configured; removing the edge belongs with host-side revocation",
			facade.ErrForbidden, request.Action)
	}
	// windowus owns exactly one role pair, and Linkage reserves both strings so
	// the Core route cannot mint one. Anything else here is another module's edge
	// semantics, and a window must not authorize those.
	if request.Roles.Source != const4windowus.SpaceLinkRoleWindowHost ||
		request.Roles.Target != const4windowus.SpaceLinkRoleWindowHome {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	windowID := strings.TrimSpace(request.Proof.ID)
	if windowID == "" || windowID != request.Proof.ID {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	return nil
}

// checkWindowAuthorizesLink holds the checks that need the record: both
// endpoints must be the record's own two Spaces, and the grant must be live.
func checkWindowAuthorizesLink(
	window *dbo4windowus.WindowDbo,
	request facade4linkage.SpaceLinkAuthorizationRequest,
) error {
	if window.HostSpaceID != request.SourceSpaceID || window.HomeSpaceID != request.TargetSpaceID {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	// A `pending` grant may open the edge: the edge only says the two Spaces
	// are connected, and per-subject disclosure stays governed by the record,
	// which discloses nothing while pending. A suspended, revoked or expired
	// grant may not.
	switch window.Status {
	case dbo4windowus.WindowStatusPending, dbo4windowus.WindowStatusActive:
	default:
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	now := request.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !window.ExpiresAt.IsZero() && !now.Before(window.ExpiresAt) {
		return ErrSpaceLinkNotAuthorizedByAWindow
	}
	return nil
}
