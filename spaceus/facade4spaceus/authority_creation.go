// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"strings"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

// creationAuthorityGate prevents an enrolled product principal or reserved principal from creating
// an ungated Space through a generic alias that omitted native admission.
// Ordinary principals preserve their existing ungated creation behavior.
func creationAuthorityGate(ctx context.Context, reader dal.ReadSession, userID string) (string, error) {
	return creationAuthorityGateForChild(ctx, reader, userID, "")
}

// Only the staged child worker supplies an intended parent. Ordinary/register
// calls retain the strict principal gate fence through creationAuthorityGate.
func creationAuthorityGateForChild(ctx context.Context, reader dal.ReadSession, userID, intendedParent string) (string, error) {
	if reader == nil {
		return "", facade.ErrUnauthorized
	}

	var reservedClaim contract4authority.ReservedPrincipalClaim
	reservedClaimKey := contract4authority.ReservedPrincipalClaimKey(userID)
	reservedErr := reader.Get(ctx, record.NewRecordWithData(reservedClaimKey, &reservedClaim))
	if reservedErr != nil && !record.IsNotFound(reservedErr) {
		return "", facade.ErrUnauthorized
	}
	hasReservedClaim := (reservedErr == nil)

	var pClaim struct {
		Version int    `firestore:"version" json:"version"`
		Gate    string `firestore:"gate" json:"gate"`
		Marker  string `firestore:"marker" json:"marker"`
	}
	pClaimKey := contract4authority.PrincipalClaimKey(userID)
	pClaimErr := reader.Get(ctx, record.NewRecordWithData(pClaimKey, &pClaim))
	if pClaimErr != nil && !record.IsNotFound(pClaimErr) {
		return "", facade.ErrUnauthorized
	}
	hasPrincipalClaim := (pClaimErr == nil)

	admission, hasAdmission := contract4authority.FromContext(ctx)
	tp, hasTP := contract4authority.TrustedPrincipalFromContext(ctx)
	gateOwner, hasGateOwner := contract4spaceus.GateOwnerFromContext(ctx)

	var fenceGate string

	if !hasReservedClaim && !hasPrincipalClaim {
		// Genuine absence: neither claim exists
		if !hasAdmission && !hasTP {
			fenceGate = "" // Genuine ordinary principal
		} else {
			// Context carrying admission or trusted principal without any registered claim is unauthorized
			return "", facade.ErrUnauthorized
		}
	} else if hasReservedClaim || (hasPrincipalClaim && pClaim.Marker != "") {
		// Reserved principal route: reserved claim exists or principal claim carries marker
		// Incomplete or corrupt reservation fails closed
		if !hasReservedClaim || !hasPrincipalClaim {
			return "", facade.ErrUnauthorized
		}
		if reservedClaim.Version != 1 || reservedClaim.UID != userID || reservedClaim.Gate == "" || reservedClaim.Marker == "" {
			return "", facade.ErrUnauthorized
		}
		if pClaim.Version != 1 || pClaim.Gate != reservedClaim.Gate || pClaim.Marker != reservedClaim.Marker {
			return "", facade.ErrUnauthorized
		}
		// Must have coherent owning native verifier (trusted principal). Cannot fall through to legacy admission!
		if !hasTP || tp.AuthorityID() != userID {
			return "", facade.ErrUnauthorized
		}
		if tp.Gate() != reservedClaim.Gate || tp.Marker() != reservedClaim.Marker {
			return "", facade.ErrUnauthorized
		}
		if err := tp.VerifyCurrent(ctx, reader); err != nil {
			return "", facade.ErrUnauthorized
		}
		fenceGate = tp.Gate()
	} else {
		// Legacy delegated admission path (principal claim exists, no reservation)
		if pClaim.Version != 1 {
			return "", facade.ErrUnauthorized
		}
		if !hasAdmission || admission.AuthorityID() != userID {
			return "", facade.ErrUnauthorized
		}
		gate := admission.InviteGate()
		if pClaim.Gate != "" && gate != pClaim.Gate {
			return "", facade.ErrUnauthorized
		}
		if len(gate) != 56 || !strings.HasPrefix(gate, "da1.") || dbo4spaceus.ValidateInviteGate(gate) != nil {
			return "", facade.ErrUnauthorized
		}
		if err := admission.VerifyCurrent(ctx, reader); err != nil {
			return "", facade.ErrUnauthorized
		}
		fenceGate = gate
	}

	// Trusted in-process gate-owner composition path (supplies authorized creation binding, NEVER bypasses the T04 fence)
	if hasGateOwner {
		if gateOwner.Gate() == "" {
			return "", contract4spaceus.ErrMismatchedGate
		}
		if gateOwner.CreatorUserID() == "" || gateOwner.CreatorUserID() != userID {
			return "", contract4spaceus.ErrMismatchedCreator
		}
		if gateOwner.Module() == "" {
			return "", contract4spaceus.ErrMismatchedModule
		}
		ownerGate := gateOwner.Gate()
		if err := contract4spaceus.ValidateModuleGateOwnership(ownerGate, gateOwner.Module()); err != nil {
			return "", err
		}
		if err := dbo4spaceus.ValidateInviteGate(ownerGate); err != nil {
			return "", facade.ErrUnauthorized
		}
		if err := gateOwner.ValidateGateOwnership(ctx, reader); err != nil {
			return "", facade.ErrUnauthorized
		}
		if fenceGate != "" && ownerGate != fenceGate {
			// A child gate is separate from current parent authority. This is
			// restricted to a CURRENT reserved native system principal anchored
			// to the exact trusted parent, with both gates owned by one module.
			// The staged worker still requires the explicit create-child policy
			// before preparing any records, on creation AND receipt replay.
			if intendedParent == "" || !hasTP || !hasReservedClaim || !gateOwner.IsSystemCreator() || gateOwner.ParentSpaceID() != intendedParent || reservedClaim.SpaceID != intendedParent {
				return "", contract4spaceus.ErrMismatchedGate
			}
			if err := contract4spaceus.ValidateModuleGateOwnership(fenceGate, gateOwner.Module()); err != nil {
				return "", err
			}
			parent := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(intendedParent))
			if err := reader.Get(ctx, parent.Record); err != nil {
				return "", facade.ErrUnauthorized
			}
			if parent.Data.Validate() != nil || parent.Data.Status != dbmodels.StatusActive || parent.Data.Type != coretypes.SpaceTypeCompany || parent.Data.ParentSpaceID != "" || parent.Data.InviteGate != fenceGate || parent.Data.BootstrapMarker != tp.Marker() || !parent.Data.HasUserID(userID) {
				return "", facade.ErrUnauthorized
			}
		}
		return ownerGate, nil
	}

	return fenceGate, nil
}

// A distinct intended or persisted child gate requires explicit native policy;
// phase two cannot downgrade that decision by losing its context GateOwner.
// Ordinary and same-gate callers retain the existing legacy policy behavior.
func checkChildCreationPolicy(ctx context.Context, tx dal.ReadSession, p GatedWriteParams, childGate string) error {
	principal, hasPrincipal := contract4authority.TrustedPrincipalFromContext(ctx)
	if hasPrincipal && childGate != "" && childGate != principal.Gate() {
		return contract4spaceus.CheckExplicitGatedWrite(ctx, tx, p)
	}
	return CheckGatedWrite(ctx, tx, p)
}
