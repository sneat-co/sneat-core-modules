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
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/logus"
	"github.com/strongo/validation"
)

// ErrHostAuthorityRequired refuses a caller who does not hold the granting role
// on the host Space.
//
// It is a SENTINEL OF ITS OWN, and it deliberately does NOT wrap the upstream
// authority error. contract4spaceus.AccessAuthority refuses with
// facade.ErrUnauthorized, and Go's multi-%w would make a wrapped result satisfy
// errors.Is for BOTH sentinels -- at which point apicore.ReturnJSON, which tests
// ErrUnauthorized first, serves this policy refusal as a 401 and signs the SPA
// out. Every other refusal in this module is a 403; this one has to agree with
// them.
//
// It is also uniform, for the same reason ErrWindowAccessDenied is: the upstream
// message names the actor, the required role and the space id, and none of that
// belongs in a response to someone who has just been told they may not act. The
// detail goes to the log instead.
var ErrHostAuthorityRequired = fmt.Errorf(
	"%w: host Space authority is required to grant a window", facade.ErrForbidden)

// ErrHomeSpaceIsNotTheHolders refuses a window whose projection target is not a
// Space the holder actually belongs to. It is uniform: a home Space that does
// not exist, one that is malformed on disk, and one that simply does not list
// the holder all answer identically, so the refusal discloses nothing about
// which Space ids exist.
var ErrHomeSpaceIsNotTheHolders = fmt.Errorf(
	"%w: the home space is not a space the holder belongs to", facade.ErrForbidden)

var (
	newWindowID    = dal4windowus.NewWindowID
	newWindowEntry = dal4windowus.NewWindowEntry
)

// MintWindowRequest is a host-side decision to grant one window. It is a
// SERVER-side command: every field is supplied by a flow that already has
// host authority, never taken from a request body unchecked.
type MintWindowRequest struct {
	// HostSpaceID is the organisation Space granting the window.
	HostSpaceID coretypes.SpaceID

	// SubjectContactID is the contact in the host Space the window is about.
	SubjectContactID string

	// HolderContactID is the contact in the host Space that looks. For
	// relation `self` it is the same contact as the subject.
	HolderContactID string

	// HolderUserID is the Sneat account behind the holder contact.
	HolderUserID string

	// Relation is why the holder may see the subject.
	Relation dbo4windowus.WindowRelation

	// HomeSpaceID is the projection target. It must be CHOSEN. See the
	// refusal in MintWindow.
	HomeSpaceID coretypes.SpaceID

	// Scope is the allow-list of what may be seen.
	Scope []dbo4windowus.WindowScope

	// Status is the grant's initial state. An empty value fails SAFE to
	// `pending`, which discloses nothing. `suspended` and `revoked` are refused
	// -- a grant is not born ended.
	Status dbo4windowus.WindowStatus

	// ExpiresAt is optional.
	ExpiresAt time.Time

	// HostSpaceTitle and SubjectTitle are the two display strings the
	// home-Space mirror carries so the family app can render the grant without
	// a cross-space read it is not authorised to make.
	HostSpaceTitle string
	SubjectTitle   string
}

// MintWindowResult reports what the mint did.
type MintWindowResult struct {
	// WindowID is the deterministic id of the grant.
	WindowID string

	// Created is false when an equivalent grant already existed -- a re-claim.
	Created bool

	// Window is the authoritative record as it now stands.
	Window *dbo4windowus.WindowDbo
}

// windowGrantHostRoles is the canonical Core Space role a caller must hold on
// the HOST Space to grant a window.
//
// "owner" is deliberately the narrowest choice available. Granting one adult the
// right to see one child's school data is a disclosure decision about a minor --
// closer to competios decision 0009's "membership changes and other critical
// settings" than to day-to-day content -- and wave 1 has no caller at all, so
// starting narrow costs nothing and widening it later is a deliberate,
// reviewable act rather than a silent one.
var windowGrantHostRoles = []string{const4contactus.SpaceMemberRoleOwner}

// WindowMinter is THE place a window comes into existence, and it is
// deliberately RELATION-AGNOSTIC: every path that creates a window goes through
// here, including the ones that arrive later with a parent or guardian relation.
// Resolving such a relation from contact edges is separate work; minting one is
// not, and putting the mint downstream of that work produced a deadlock where
// nothing could be built first.
//
// # AUTHORITY IS A CONSTRUCTOR PARAMETER, NOT A DOCSTRING
//
// An earlier revision of this file carried its whole authority guarantee as
// prose -- "every field is supplied by a flow that already has host authority"
// -- and checked only that SOME user was signed in. A review proved the
// consequence by minting as a complete stranger and aiming the resulting mirror
// and Space edge at an unrelated Space. `create_mass_invite` is this fleet's own
// precedent for that exact shape.
//
// So the AccessAuthority is a REQUIRED constructor parameter: a call site
// cannot omit the check, because it cannot build the minter without one.
type WindowMinter struct {
	access contract4spaceus.AccessAuthority
}

// NewWindowMinter wires the mint to Core's current-state Space access reader.
// Callers should normally pass facade4spaceus.NewCurrentSpaceAccessAuthority().
// It panics on nil for the same reason NewSpaceLinkOwnerAuthorizer does: a
// missing authority must be a startup failure, never a silently unguarded write
// path.
func NewWindowMinter(access contract4spaceus.AccessAuthority) WindowMinter {
	if access == nil {
		panic("facade4windowus.NewWindowMinter: access authority is nil")
	}
	return WindowMinter{access: access}
}

// Mint creates (or idempotently re-confirms) one window.
//
// # THE TWO AUTHORITY CHECKS
//
//  1. HOST side: the acting user must currently hold an owner role on
//     HostSpaceID. The school grants the window, so the school must be asking.
//  2. HOME side: the HOLDER must be a member of HomeSpaceID. This is the check
//     that makes WINDOW-MODEL §3's "the holder's own Space" true rather than
//     aspirational. Without it, a holder naming an arbitrary Space id gets a
//     mirror written there, an edge written there, and -- once the projector
//     ships -- a child's timetable projected into a Space nobody involved has
//     any relationship with. HomeSpaceID is destined to be client-supplied on
//     the claim path, so this is not hypothetical.
//
// The home-side read is hoisted into the transaction with every other read, so
// it sees the same snapshot as the write.
//
// # IDEMPOTENCE
//
// A double-claimed invite must yield ONE window. The deterministic windowID does
// half of that; reading the record before inserting does the other half. A
// re-claim returns the existing grant untouched -- the original audit is not
// restamped -- and is reported with Created=false.
//
// A re-claim that CONTRADICTS the existing grant is refused rather than
// upserted. Re-pointing a child's projection at a different family Space, or
// changing the relation, or moving the grant to another account, are deliberate
// host-side acts with their own surfaces; none of them may ride an idempotent
// re-claim.
//
// # ONE TRANSACTION: RECORD, MIRROR AND EDGE
//
// All three commit together, as plan Task 8 requires ("use ApplyTx, not Apply").
// Every read is hoisted above every write, which is possible because
// SpaceLinkFacade.ApplyTx itself does all of its reads before any of its writes,
// so calling it before this function's own writes keeps the whole transaction
// read-before-write:
//
//	R  readWindowTx · LoadGrantMirrorTx · the home Space record
//	R  both linkage records   (inside ApplyTx)
//	W  both linkage records   (inside ApplyTx)
//	W  the window record · the mirror
//
// An earlier revision used two transactions and justified it with the claim that
// Firestore made one impossible. That claim was false, and the failure it
// created was worse than eventual consistency: a role-pair collision on the two
// Spaces wedges the edge permanently, `remove` is refused, and the caller was
// told to "re-run the mint to converge" -- advice that never converges. With one
// transaction that state cannot arise: the collision aborts the whole mint and
// no record is written.
func (m WindowMinter) Mint(ctx facade.ContextWithUser, request MintWindowRequest) (MintWindowResult, error) {
	var result MintWindowResult

	if m.access == nil {
		return result, fmt.Errorf("WindowMinter has no AccessAuthority")
	}
	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return result, fmt.Errorf("%w: minting a window requires an actor", facade.ErrUnauthorized)
	}
	grantedBy := ctx.User().GetUserID()

	// GrantedAt is stamped at storage precision so the result of a first mint
	// carries the same audit time a re-claim later reads back.
	dbo, err := request.newWindowDbo(grantedBy, dal.NormalizeTime(time.Now().UTC()))
	if err != nil {
		return result, err
	}
	windowID, err := newWindowID(dbo.SubjectContactID, dbo.HolderContactID)
	if err != nil {
		return result, err
	}
	result.WindowID = windowID

	// Host authority first, and outside the transaction, exactly as every other
	// Space role-authority adapter in this codebase does it.
	if err = m.access.AuthorizeCurrentRoles(ctx, dbo.HostSpaceID, grantedBy, windowGrantHostRoles); err != nil {
		// The upstream detail is logged, not returned: it carries the actor id,
		// the required role and the space id, and it carries ErrUnauthorized,
		// which would turn this policy refusal into a 401.
		logus.Warningf(ctx, "window mint refused for lack of host Space authority: %v", err)
		return result, ErrHostAuthorityRequired
	}

	if err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		// ---- every read, hoisted above every write -----------------------
		existing, existed, readErr := readWindowTx(txCtx, tx, dbo.HostSpaceID, windowID)
		if readErr != nil {
			return readErr
		}
		mirrorSync, readErr := LoadGrantMirrorTx(txCtx, tx, dbo.HomeSpaceID, windowID)
		if readErr != nil {
			return readErr
		}
		if readErr = assertHolderIsInHomeSpaceTx(txCtx, tx, dbo.HomeSpaceID, dbo.HolderUserID); readErr != nil {
			return readErr
		}

		stored := dbo
		if existed {
			if conflictErr := conflictWith(existing, dbo); conflictErr != nil {
				return conflictErr
			}
			stored = existing
			result.Created = false
		} else {
			result.Created = true
		}
		result.Window = stored

		// The edge is applied against the record this transaction already
		// holds -- the new dbo on a first mint, the persisted record on a
		// re-claim -- so it needs no read of its own and cannot be stale.
		//
		// The actor stays the granting host-side user: the record is the
		// authority for this edge, and pretending the holder made the call
		// would put a fiction in the linkage audit fields.
		linker := facade4linkage.NewSpaceLinkFacade(
			preparedWindowSpaceLinkAuthorizer{windowID: windowID, window: stored})
		if linkErr := linker.ApplyTx(facade.NewContextWithUserID(txCtx, grantedBy), tx, dto4linkage.SpaceLinkCommand{
			SourceSpaceID: stored.HostSpaceID,
			TargetSpaceID: stored.HomeSpaceID,
			Action:        dto4linkage.SpaceLinkActionAdd,
			Roles: dto4linkage.SpaceLinkRolePair{
				Source: const4windowus.SpaceLinkRoleWindowHost,
				Target: const4windowus.SpaceLinkRoleWindowHome,
			},
			Proof: dto4linkage.SpaceLinkProof{ID: windowID},
		}); linkErr != nil {
			return fmt.Errorf("failed to apply the window Space link: %w", linkErr)
		}

		// ---- writes -------------------------------------------------------
		if !existed {
			writeEntry, entryErr := newWindowEntry(dbo.HostSpaceID, windowID, dbo)
			if entryErr != nil {
				return entryErr
			}
			if writeErr := tx.Insert(txCtx, writeEntry.Record); writeErr != nil {
				return fmt.Errorf("failed to create the window record: %w", writeErr)
			}
		}

		return mirrorSync.SaveTx(txCtx, tx, GrantMirrorContent{
			Window:         stored,
			HostSpaceTitle: request.HostSpaceTitle,
			SubjectTitle:   request.SubjectTitle,
			Now:            time.Now().UTC(),
		})
	}); err != nil {
		// Nothing was written: the transaction is all-or-nothing, so there is no
		// partial state to describe and no "re-run to converge" advice to give.
		return MintWindowResult{WindowID: windowID}, err
	}
	return result, nil
}

// assertHolderIsInHomeSpaceTx is the check that makes "the holder's own Space"
// true rather than aspirational. It reads inside the caller's transaction so the
// membership it sees is the membership the write commits against.
//
// A missing, invalid or unrelated home Space all answer the same way, so the
// refusal discloses nothing about which Space ids exist.
func assertHolderIsInHomeSpaceTx(
	ctx context.Context,
	tx dal.ReadSession,
	homeSpaceID coretypes.SpaceID,
	holderUserID string,
) error {
	if err := coretypes.ValidateSpaceID(homeSpaceID); err != nil {
		return validation.NewErrBadRequestFieldValue("homeSpaceID", err.Error())
	}
	if strings.TrimSpace(holderUserID) == "" {
		return validation.NewErrRequestIsMissingRequiredField("holderUserID")
	}
	space := dbo4spaceus.NewSpaceEntry(homeSpaceID)
	if err := tx.Get(ctx, space.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return ErrHomeSpaceIsNotTheHolders
		}
		return fmt.Errorf("failed to read the home Space: %w", err)
	}
	if space.Data == nil || !space.Data.HasUser(holderUserID) {
		return ErrHomeSpaceIsNotTheHolders
	}
	return nil
}

// readWindowTx reads the authoritative record, treating "not there" as a
// value rather than an error.
func readWindowTx(
	ctx context.Context,
	tx dal.ReadSession,
	hostSpaceID coretypes.SpaceID,
	windowID string,
) (*dbo4windowus.WindowDbo, bool, error) {
	entry, err := dal4windowus.NewWindowEntry(hostSpaceID, windowID, nil)
	if err != nil {
		return nil, false, err
	}
	if err = tx.Get(ctx, entry.Record); err != nil {
		if dalrecord.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("failed to read the window record: %w", err)
	}
	if err = entry.Data.Validate(); err != nil {
		return nil, false, fmt.Errorf("stored window record is invalid: %w", err)
	}
	return entry.Data, true, nil
}

// newWindowDbo validates the request and builds the record. Every id is
// validated BEFORE anything can hand it to a key builder that panics.
func (v MintWindowRequest) newWindowDbo(grantedBy string, now time.Time) (*dbo4windowus.WindowDbo, error) {
	if err := coretypes.ValidateSpaceID(v.HostSpaceID); err != nil {
		return nil, validation.NewErrBadRequestFieldValue("hostSpaceID", err.Error())
	}
	// The projection target is CHOSEN, never derived. Defaulting it to "the
	// caller's first family space" would iterate a Go map -- not deterministic
	// across runs -- and would silently pick a Space nobody agreed to.
	if strings.TrimSpace(string(v.HomeSpaceID)) == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("homeSpaceID")
	}
	if err := coretypes.ValidateSpaceID(v.HomeSpaceID); err != nil {
		return nil, validation.NewErrBadRequestFieldValue("homeSpaceID", err.Error())
	}
	if err := dbo4windowus.ValidateContactID("subjectContactID", v.SubjectContactID); err != nil {
		return nil, err
	}
	if err := dbo4windowus.ValidateContactID("holderContactID", v.HolderContactID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(v.HostSpaceTitle) == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("hostSpaceTitle")
	}
	if strings.TrimSpace(v.SubjectTitle) == "" {
		return nil, validation.NewErrRequestIsMissingRequiredField("subjectTitle")
	}

	status := v.Status
	if status == "" {
		// Fail SAFE, not convenient: an unspecified grant discloses nothing
		// until somebody says otherwise.
		status = dbo4windowus.WindowStatusPending
	}
	switch status {
	case dbo4windowus.WindowStatusPending, dbo4windowus.WindowStatusActive:
	default:
		return nil, validation.NewErrBadRequestFieldValue("status",
			"a window is not born "+string(status))
	}

	dbo := &dbo4windowus.WindowDbo{
		HostSpaceID:      v.HostSpaceID,
		SubjectContactID: v.SubjectContactID,
		HolderContactID:  v.HolderContactID,
		HolderUserID:     v.HolderUserID,
		Relation:         v.Relation,
		HomeSpaceID:      v.HomeSpaceID,
		Scope:            append(make([]dbo4windowus.WindowScope, 0, len(v.Scope)), v.Scope...),
		Status:           status,
		GrantedAt:        now,
		GrantedBy:        grantedBy,
		ExpiresAt:        v.ExpiresAt,
	}
	if err := dbo.Validate(); err != nil {
		return nil, err
	}
	return dbo, nil
}

// conflictWith refuses a re-claim that would change what the existing grant IS.
// Only fields that identify the grant are compared: scope and status are the
// host's to change through their own surfaces, and are left alone here.
func conflictWith(existing, incoming *dbo4windowus.WindowDbo) error {
	switch {
	case existing.HomeSpaceID != incoming.HomeSpaceID:
		return validation.NewErrBadRequestFieldValue("homeSpaceID",
			"an existing window for this subject and holder projects into a different home space; re-pointing a projection is a deliberate act, not a re-claim")
	case existing.Relation != incoming.Relation:
		return validation.NewErrBadRequestFieldValue("relation",
			"an existing window for this subject and holder has a different relation")
	case existing.HolderUserID != incoming.HolderUserID:
		return validation.NewErrBadRequestFieldValue("holderUserID",
			"an existing window for this holder contact belongs to a different account")
	case existing.HostSpaceID != incoming.HostSpaceID:
		return validation.NewErrBadRequestFieldValue("hostSpaceID",
			"the stored window belongs to a different host space")
	}
	return nil
}
