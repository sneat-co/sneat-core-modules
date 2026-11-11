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
	"github.com/sneat-co/sneat-go-core/facade"
)

// creationAuthorityGate prevents an enrolled product principal or reserved principal from creating
// an ungated Space through a generic alias that omitted native admission.
// Ordinary principals preserve their existing ungated creation behavior.
func creationAuthorityGate(ctx context.Context, reader dal.ReadSession, userID string) (string, error) {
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
			return "", contract4spaceus.ErrMismatchedGate
		}
		return ownerGate, nil
	}

	return fenceGate, nil
}
