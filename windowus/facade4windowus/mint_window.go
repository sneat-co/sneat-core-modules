package facade4windowus

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/windowus/const4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dal4windowus"
	"github.com/sneat-co/sneat-core-modules/windowus/dbo4windowus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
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

// MintWindow is THE place a window comes into existence, and it is deliberately
// RELATION-AGNOSTIC: every path that creates a window goes through here,
// including the ones that arrive later with a parent or guardian relation.
// Resolving such a relation from contact edges is separate work; minting one is
// not, and putting the mint downstream of that work produced a deadlock where
// nothing could be built first.
//
// # IDEMPOTENCE
//
// A double-claimed invite must yield ONE window. The deterministic windowID
// does half of that; reading the record before inserting does the other half.
// A re-claim returns the existing grant untouched -- the original audit is not
// restamped -- and is reported with Created=false.
//
// A re-claim that CONTRADICTS the existing grant is refused rather than
// upserted. Re-pointing a child's projection at a different family Space, or
// changing the relation, or moving the grant to another account, are deliberate
// host-side acts with their own surfaces; none of them may ride an idempotent
// re-claim.
//
// # WHY TWO TRANSACTIONS
//
// The Space edge is authorized BY the window record (see
// WindowSpaceLinkAuthorizer), and Firestore forbids reading a document after
// the first write in a transaction -- so the edge cannot be authorized in the
// same transaction that creates the record it is authorized by. The record
// therefore commits first, then the edge.
//
// That ordering is not a compromise, it is the required direction: a failure
// between the two leaves a grant with no edge, never an edge with no grant. The
// system fails towards the authoritative grant. Re-running the mint converges
// the missing edge, which is tested.
func MintWindow(ctx facade.ContextWithUser, request MintWindowRequest) (MintWindowResult, error) {
	var result MintWindowResult

	if ctx.User() == nil || ctx.User().GetUserID() == "" {
		return result, fmt.Errorf("%w: minting a window requires an actor", facade.ErrUnauthorized)
	}
	grantedBy := ctx.User().GetUserID()

	dbo, err := request.newWindowDbo(grantedBy, time.Now().UTC())
	if err != nil {
		return result, err
	}
	windowID, err := dal4windowus.NewWindowID(dbo.SubjectContactID, dbo.HolderContactID)
	if err != nil {
		return result, err
	}
	result.WindowID = windowID

	// --- transaction 1: the authoritative record, then its mirror ----------
	if err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		// Hoist EVERY read above the first write: the in-memory test database
		// mirrors Firestore, which fails a transaction that reads after it
		// writes.
		existing, existed, readErr := readWindowTx(txCtx, tx, dbo.HostSpaceID, windowID)
		if readErr != nil {
			return readErr
		}
		mirrorSync, readErr := LoadGrantMirrorTx(txCtx, tx, dbo.HomeSpaceID, windowID)
		if readErr != nil {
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

		if !existed {
			writeEntry, entryErr := dal4windowus.NewWindowEntry(dbo.HostSpaceID, windowID, dbo)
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
		return result, err
	}

	// --- transaction 2: the Space edge, authorized by the record above ------
	//
	// The actor is the HOLDER, not the granting staff member: the edge's
	// authorizer proves the family side by the actor being the window's holder.
	// Applying it is idempotent, which is what lets a re-run converge.
	holderCtx := facade.NewContextWithUserID(ctx, result.Window.HolderUserID)
	if err = NewWindowSpaceLinkFacade().Apply(holderCtx, dto4linkage.SpaceLinkCommand{
		SourceSpaceID: result.Window.HostSpaceID,
		TargetSpaceID: result.Window.HomeSpaceID,
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: const4windowus.SpaceLinkRoleWindowHost,
			Target: const4windowus.SpaceLinkRoleWindowHome,
		},
		Proof: dto4linkage.SpaceLinkProof{ID: windowID},
	}); err != nil {
		return result, fmt.Errorf(
			"the window record is committed but its Space link was not applied (re-run the mint to converge): %w", err)
	}
	return result, nil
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
