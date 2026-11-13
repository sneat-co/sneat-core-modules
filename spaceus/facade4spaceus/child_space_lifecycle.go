package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func validNativeReadTransaction(ctx context.Context, tx dal.ReadTransaction, spaceID coretypes.SpaceID) bool {
	if !validSpaceAccessReadSession(ctx, tx, spaceID) {
		return false
	}
	switch any(tx).(type) {
	case dal.DB, dal.TransactionCoordinator, dal.ReadTransactionCoordinator, dal.ReadwriteTransactionCoordinator:
		return false
	default:
		return true
	}
}

func validNativeWriteTransaction(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID) bool {
	return validNativeReadTransaction(ctx, tx, spaceID)
}

func authenticatedUserIDFromContext(ctx context.Context) (uid string, ok bool) {
	if ctx == nil {
		return "", false
	}
	if uCtx, isUserCtx := ctx.(facade.ContextWithUser); isUserCtx && uCtx != nil && uCtx.User() != nil {
		uid = uCtx.User().GetUserID()
		return uid, uid != ""
	}
	defer func() {
		if recover() != nil {
			uid = ""
			ok = false
		}
	}()
	u := facade.GetUserContext(ctx)
	uid = u.GetUserID()
	return uid, uid != ""
}

// ChildSpaceLifecycleAuthority implements contract4spaceus.ChildSpaceLifecycleAuthority.
type ChildSpaceLifecycleAuthority struct {
	now        func() time.Time
	newEpoch   func() (string, error)
	newLineage func() (string, error)
}

var _ contract4spaceus.ChildSpaceLifecycleAuthority = (*ChildSpaceLifecycleAuthority)(nil)

// NewChildSpaceLifecycleAuthority returns the production native child Space
// lifecycle and original-lineage authority.
func NewChildSpaceLifecycleAuthority() *ChildSpaceLifecycleAuthority {
	return &ChildSpaceLifecycleAuthority{
		now:        time.Now,
		newEpoch:   dbo4spaceus.NewSpaceLifecycleEpoch,
		newLineage: dbo4spaceus.NewSpaceLineageID,
	}
}

// ReadSpaceLifecycleAndLineageInSession reads canonical status, LifecycleEpoch,
// and LineageID from the supplied native read transaction only. Missing,
// non-lifecycle, or corrupt metadata fails closed.
func (a *ChildSpaceLifecycleAuthority) ReadSpaceLifecycleAndLineageInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
) (snapshot contract4spaceus.SpaceLifecycleAndLineageSnapshot, err error) {
	if a == nil || !validNativeReadTransaction(ctx, tx, spaceID) {
		return snapshot, fmt.Errorf("%w: invalid Space lifecycle/lineage read transaction", contract4spaceus.ErrChildSpaceLifecycleUnavailable)
	}
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	if err = tx.Get(ctx, space.Record); err != nil {
		return snapshot, fmt.Errorf("%w: Space cannot be read: %w", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if !space.Record.Exists() {
		return snapshot, fmt.Errorf("%w: %w", contract4spaceus.ErrChildSpaceLifecycleUnavailable, dalrecord.ErrRecordNotFound)
	}
	if snapshot, err = spaceLifecycleAndLineageSnapshotFromSpace(space); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, err
	}
	// If a lineage anchor exists under spaces/{id}/ext/spaceus/historyLineages/{lineageID},
	// verify its integrity in the same transaction.
	anchorKey := dbo4spaceus.NewHistoryLineageKey(spaceID, snapshot.LineageID)
	var anchor dbo4spaceus.HistoryLineageDbo
	anchorRec := dalrecord.NewRecordWithData(anchorKey, &anchor)
	if anchorErr := tx.Get(ctx, anchorRec); anchorErr == nil && anchorRec.Exists() {
		if vErr := anchor.Validate(); vErr != nil || anchor.LineageID != snapshot.LineageID || anchor.SpaceID != spaceID {
			return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf(
				"%w: lineage anchor integrity mismatch", contract4spaceus.ErrSpaceLineageUnavailable)
		}
		if snapshot.CreatedByAccountContinuityID != "" && anchor.OriginOwnerAccountContinuityID != "" &&
			anchor.OriginOwnerAccountContinuityID != snapshot.CreatedByAccountContinuityID {
			return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf(
				"%w: lineage anchor owner account continuity mismatch", contract4spaceus.ErrSpaceLineageUnavailable)
		}
	} else if anchorErr != nil && !dalrecord.IsNotFound(anchorErr) {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf(
			"%w: failed reading lineage anchor: %w", contract4spaceus.ErrSpaceLineageUnavailable, anchorErr)
	}
	return snapshot, nil
}

// TransitionChildSpaceStatus atomically transitions a child Space between
// active and archived, rotating LifecycleEpoch while preserving LineageID.
func (a *ChildSpaceLifecycleAuthority) TransitionChildSpaceStatus(
	ctx facade.ContextWithUser,
	request contract4spaceus.ChildSpaceStatusTransitionRequest,
) (snapshot contract4spaceus.SpaceLifecycleAndLineageSnapshot, err error) {
	if a == nil || a.now == nil || a.newEpoch == nil {
		return snapshot, errors.New("child Space lifecycle authority is not configured")
	}
	if ctx == nil || ctx.User() == nil {
		return snapshot, fmt.Errorf("%w: authentication is required", facade.ErrUnauthorized)
	}
	if err = request.Validate(); err != nil {
		return snapshot, err
	}
	actorUID := ctx.User().GetUserID()
	observedAt := a.now().UTC().Truncate(time.Microsecond)
	err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var txErr error
		snapshot, txErr = a.TransitionChildSpaceStatusInTransaction(txCtx, tx, actorUID, observedAt, request)
		return txErr
	})
	return snapshot, err
}

// TransitionChildSpaceStatusInTransaction executes a child Space status
// transition inside a caller-supplied read-write transaction with all reads
// performed strictly before any writes.
func (a *ChildSpaceLifecycleAuthority) TransitionChildSpaceStatusInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	actorUID string,
	now time.Time,
	request contract4spaceus.ChildSpaceStatusTransitionRequest,
) (snapshot contract4spaceus.SpaceLifecycleAndLineageSnapshot, err error) {
	if a == nil || a.newEpoch == nil {
		return snapshot, errors.New("child Space lifecycle authority is not configured")
	}
	if !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return snapshot, fmt.Errorf("%w: valid write transaction is required", contract4spaceus.ErrChildSpaceLifecycleUnavailable)
	}
	if actorUID == "" {
		return snapshot, fmt.Errorf("%w: actorUID is required", facade.ErrUnauthorized)
	}
	if err = request.Validate(); err != nil {
		return snapshot, err
	}
	observedAt := now
	if observedAt.IsZero() {
		if a.now != nil {
			observedAt = a.now()
		} else {
			observedAt = time.Now()
		}
	}
	observedAt = observedAt.UTC().Truncate(time.Microsecond)

	// Phase 1: Reads ONLY.
	child := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	if getErr := tx.Get(ctx, child.Record); getErr != nil || !child.Record.Exists() || child.Data == nil {
		return snapshot, fmt.Errorf("%w: child Space cannot be read: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, getErr)
	}
	if child.Data.ParentSpaceID == "" {
		return snapshot, fmt.Errorf("%w: Space %s is not a child Space", contract4spaceus.ErrChildSpaceLifecycleUnavailable, request.SpaceID)
	}
	parentID := coretypes.SpaceID(child.Data.ParentSpaceID)
	if request.ExpectedParentSpaceID != "" && parentID != request.ExpectedParentSpaceID {
		return snapshot, fmt.Errorf("%w: child Space parent mismatch", contract4spaceus.ErrMismatchedParent)
	}
	parent, err := authorizeChildSpaceLifecycleActorInSession(ctx, tx, child, parentID, actorUID, request.SystemPrincipal)
	if err != nil {
		return snapshot, err
	}
	if snapshot, err = spaceLifecycleAndLineageSnapshotFromSpace(child); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, err
	}
	if request.ExpectedLineageID != "" && snapshot.LineageID != request.ExpectedLineageID {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, contract4spaceus.ErrSpaceLineageMismatch
	}

	effectiveGate := child.Data.InviteGate
	if effectiveGate == "" && parent.Data != nil {
		effectiveGate = parent.Data.InviteGate
	}
	if effectiveGate != "" {
		if gateErr := CheckGatedWrite(ctx, tx, GatedWriteParams{
			SpaceID:      child.ID,
			Gate:         effectiveGate,
			Action:       WriteActionTransitionChildSpaceStatus,
			ActorUserID:  actorUID,
			TargetUserID: actorUID,
			Payload: ChildSpaceLifecycleWritePayload{
				Action:        WriteActionTransitionChildSpaceStatus,
				SpaceID:       child.ID,
				ParentSpaceID: parentID,
				LineageID:     snapshot.LineageID,
				CurrentStatus: string(child.Data.Status),
				TargetStatus:  string(request.TargetStatus),
				ViaSystem:     request.SystemPrincipal != nil,
			},
		}); gateErr != nil {
			return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, gateErr
		}
	}

	// Idempotent no-op preserves both LifecycleEpoch and LineageID without writes.
	if child.Data.Status == request.TargetStatus {
		return snapshot, nil
	}
	if !dbo4spaceus.IsRootSpaceLifecycleStatus(child.Data.Status) {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf(
			"%w: current child Space status %q is not transitionable", facade.ErrBadRequest, child.Data.Status)
	}

	nextEpoch, mintErr := a.newEpoch()
	if mintErr != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("failed to mint child Space lifecycle epoch: %w", mintErr)
	}
	if err = dbo4spaceus.ValidateSpaceLifecycleEpoch(nextEpoch); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, err
	}
	if nextEpoch == child.Data.LifecycleEpoch {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, errors.New("child Space lifecycle epoch did not rotate")
	}

	// Phase 2: Writes ONLY. LineageID is intentionally untouched and preserved.
	preservedLineage := child.Data.LineageID
	child.Data.Status = request.TargetStatus
	child.Data.LifecycleEpoch = nextEpoch
	child.Data.IncreaseVersion(observedAt, actorUID)
	if err = child.Data.Validate(); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("child Space is invalid before lifecycle transition: %w", err)
	}
	if updateErr := tx.Update(ctx, child.Key, []update.Update{
		update.ByFieldName("status", request.TargetStatus),
		update.ByFieldName("lifecycleEpoch", nextEpoch),
		update.ByFieldName("v", child.Data.Version),
		update.ByFieldName("timestamp", observedAt),
		update.ByFieldName("updatedAt", observedAt),
		update.ByFieldName("updatedBy", actorUID),
	}); updateErr != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("failed to transition child Space status: %w", updateErr)
	}
	child.Data.LineageID = preservedLineage
	return spaceLifecycleAndLineageSnapshotFromSpace(child)
}

func authorizeChildSpaceLifecycleActorInSession(
	ctx context.Context,
	tx dal.ReadTransaction,
	child dbo4spaceus.SpaceEntry,
	parentID coretypes.SpaceID,
	actorUID string,
	systemPrincipal *contract4spaceus.VerifySystemPrincipalParams,
) (dbo4spaceus.SpaceEntry, error) {
	var zero dbo4spaceus.SpaceEntry
	parent := dbo4spaceus.NewSpaceEntry(parentID)
	if err := tx.Get(ctx, parent.Record); err != nil || !parent.Record.Exists() || parent.Data == nil {
		return zero, fmt.Errorf("%w: parent Space cannot be read", contract4spaceus.ErrChildSpaceLifecycleUnavailable)
	}
	if err := parent.Data.Validate(); err != nil || parent.Data.Status != dbmodels.StatusActive {
		return zero, fmt.Errorf("%w: parent Space is not active", facade.ErrForbidden)
	}

	if systemPrincipal != nil {
		if systemPrincipal.SpaceID != parentID || systemPrincipal.ExpectedUserID != actorUID {
			return zero, fmt.Errorf("%w: system principal does not match parent Space or actor", facade.ErrForbidden)
		}
		if child.Data.InviteGate == "" || systemPrincipal.Gate != child.Data.InviteGate {
			return zero, fmt.Errorf("%w: system principal gate mismatch for child Space", facade.ErrForbidden)
		}
		if !child.Data.HasUser(actorUID) {
			return zero, fmt.Errorf("%w: system principal is not an owner of child Space", facade.ErrForbidden)
		}
		if err := VerifySystemPrincipalInTransaction(ctx, tx, *systemPrincipal); err != nil {
			return zero, err
		}
		return parent, nil
	}

	// Ordinary child/parent manager verification via canonical Space + User brief.
	if _, _, err := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, child.ID, actorUID); err == nil {
		return parent, nil
	}
	if _, _, err := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, parentID, actorUID); err == nil {
		return parent, nil
	}
	return zero, fmt.Errorf("%w: caller is not an authorized manager of child Space %s", facade.ErrForbidden, child.ID)
}

// PrepareSpaceLegacyLineageEnrollmentInTransaction plans metadata-only
// LifecycleEpoch + LineageID enrollment for a legacy child (or root, when
// AllowRootSpace is true) Space. All reads happen during Prepare; Apply
// executes only metadata writes.
func (a *ChildSpaceLifecycleAuthority) PrepareSpaceLegacyLineageEnrollmentInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	request contract4spaceus.SpaceLegacyLineageEnrollmentRequest,
) (contract4spaceus.PreparedSpaceLegacyLineageEnrollment, error) {
	if a == nil || a.now == nil || a.newEpoch == nil || a.newLineage == nil {
		return nil, errors.New("child Space lifecycle authority is not configured")
	}
	if !validNativeWriteTransaction(ctx, tx, request.SpaceID) {
		return nil, errors.New("space legacy lineage enrollment write transaction is required")
	}
	if err := request.Validate(); err != nil {
		return nil, err
	}

	// Phase 1: Reads ONLY.
	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	if err := tx.Get(ctx, space.Record); err != nil || !space.Record.Exists() || space.Data == nil {
		return nil, fmt.Errorf("%w: Space cannot be read: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if err := space.Data.Validate(); err != nil {
		return nil, fmt.Errorf("%w: Space is invalid: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if !dbo4spaceus.IsRootSpaceLifecycleStatus(space.Data.Status) {
		return nil, fmt.Errorf("%w: Space status %q is not eligible for lifecycle/lineage enrollment",
			contract4spaceus.ErrChildSpaceLifecycleUnavailable, space.Data.Status)
	}
	if !request.AllowRootSpace && space.Data.ParentSpaceID == "" {
		return nil, fmt.Errorf("%w: Space %s is not a child Space", contract4spaceus.ErrChildSpaceLifecycleUnavailable, request.SpaceID)
	}
	if request.AllowRootSpace && space.Data.ParentSpaceID != "" {
		return nil, fmt.Errorf("%w: Space %s is a child Space, not a root Space", contract4spaceus.ErrChildSpaceLifecycleUnavailable, request.SpaceID)
	}
	parentID := coretypes.SpaceID(space.Data.ParentSpaceID)
	if request.ExpectedParentSpaceID != "" && parentID != request.ExpectedParentSpaceID {
		return nil, fmt.Errorf("%w: parent Space mismatch", contract4spaceus.ErrMismatchedParent)
	}

	var parent dbo4spaceus.SpaceEntry
	if !request.AllowRootSpace {
		parent = dbo4spaceus.NewSpaceEntry(parentID)
		if pErr := tx.Get(ctx, parent.Record); pErr != nil || !parent.Record.Exists() || parent.Data == nil {
			return nil, fmt.Errorf("%w: parent Space cannot be read", contract4spaceus.ErrChildSpaceLifecycleUnavailable)
		}
		if pErr := parent.Data.Validate(); pErr != nil || parent.Data.Status != dbmodels.StatusActive {
			return nil, fmt.Errorf("%w: parent Space is not active", facade.ErrForbidden)
		}
	}

	if space.Data.CreatedBy == "" || space.Data.CreatedBy != request.ExpectedOwnerUID || !space.Data.HasUser(request.ExpectedOwnerUID) {
		return nil, fmt.Errorf("%w: expectedOwnerUID does not match live Space creator membership", facade.ErrForbidden)
	}

	effectiveGate := space.Data.InviteGate
	if effectiveGate == "" && parent.Data != nil {
		effectiveGate = parent.Data.InviteGate
	}

	// Authenticate the caller principal in the same transaction; a bare creator UID string never suffices.
	if request.SystemPrincipal != nil {
		expectedSystemSpace := parentID
		if request.AllowRootSpace {
			expectedSystemSpace = space.ID
		}
		if effectiveGate == "" ||
			request.SystemPrincipal.SpaceID != expectedSystemSpace ||
			request.SystemPrincipal.Gate != effectiveGate ||
			request.SystemPrincipal.ExpectedUserID != request.ActorUID {
			return nil, fmt.Errorf("%w: system principal does not match Space gate or actor", facade.ErrForbidden)
		}
		if !space.Data.HasUser(request.ActorUID) && (parent.Data == nil || !parent.Data.HasUser(request.ActorUID)) {
			return nil, fmt.Errorf("%w: system principal is not bound to Space or parent", facade.ErrForbidden)
		}
		if err := VerifySystemPrincipalInTransaction(ctx, tx, *request.SystemPrincipal); err != nil {
			return nil, err
		}
	} else {
		authUID, hasAuth := authenticatedUserIDFromContext(ctx)
		if !hasAuth || authUID != request.ActorUID {
			return nil, fmt.Errorf("%w: authenticated owner context is required for legacy lineage enrollment", facade.ErrUnauthorized)
		}
		if request.ActorUID != request.ExpectedOwnerUID {
			return nil, fmt.Errorf("%w: non-system legacy lineage enrollment requires the authenticated original owner", facade.ErrForbidden)
		}
		if _, _, mErr := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, space.ID, request.ActorUID); mErr != nil {
			if request.AllowRootSpace {
				return nil, fmt.Errorf("%w: caller is not an authorized manager of root Space %s", facade.ErrForbidden, space.ID)
			}
			if _, _, pErr := dal4spaceus.ReadSpaceManagerInSession(ctx, tx, parentID, request.ActorUID); pErr != nil {
				return nil, fmt.Errorf("%w: caller is not an authorized manager of child Space %s", facade.ErrForbidden, space.ID)
			}
		}
	}

	// Verify live canonical original-owner UserDbo and AccountContinuityID in the same transaction.
	owner := dbo4userus.NewUserEntry(request.ExpectedOwnerUID)
	if oErr := tx.Get(ctx, owner.Record); oErr != nil {
		if dalrecord.IsNotFound(oErr) {
			return nil, fmt.Errorf("%w: original owner user record not found", facade.ErrForbidden)
		}
		return nil, fmt.Errorf("%w: failed reading original owner user record: %v", contract4spaceus.ErrSpaceLineageUnavailable, oErr)
	}
	if !owner.Record.Exists() || owner.Data == nil || owner.Data.Validate() != nil {
		return nil, fmt.Errorf("%w: invalid original owner user record", contract4spaceus.ErrSpaceLineageUnavailable)
	}
	if owner.Data.Status != dbmodels.StatusActive || owner.Data.MergedIntoUserID != "" {
		return nil, fmt.Errorf("%w: original owner account is inactive or merged", contract4spaceus.ErrPrivateMembershipMerged)
	}
	// Reserved system owners (when a system-bootstrapped child Space was created by the system UID)
	// carry BootstrapMarker; human owners do not. Both must carry a valid canonical AccountContinuityID.
	if err := dbo4userus.ValidateAccountContinuityID(owner.Data.AccountContinuityID); err != nil {
		return nil, fmt.Errorf("%w: original owner lacks canonical accountContinuityId", contract4spaceus.ErrSpaceLineageUnavailable)
	}
	if owner.Data.AccountContinuityID != request.ExpectedOwnerAccountContinuityID {
		return nil, fmt.Errorf("%w: expectedOwnerAccountContinuityId does not match live owner incarnation", facade.ErrForbidden)
	}
	if space.Data.CreatedByAccountContinuityID != "" && space.Data.CreatedByAccountContinuityID != owner.Data.AccountContinuityID {
		return nil, fmt.Errorf("%w: Space creator account continuity mismatch", facade.ErrForbidden)
	}
	if space.Data.CreatedByAccountContinuityID == "" {
		return nil, fmt.Errorf("%w: original creator account continuity is unproven; retain legacy Space", contract4spaceus.ErrSpaceLineageUnavailable)
	}
	if owner.Data.CreatedAt.IsZero() || space.Data.CreatedAt.IsZero() || owner.Data.CreatedAt.After(space.Data.CreatedAt) {
		return nil, fmt.Errorf("%w: original owner creation provenance is invalid", facade.ErrForbidden)
	}

	// Capture proved identity before any further admitted callback or read.
	validatedOwnerUID := request.ExpectedOwnerUID
	validatedCreatorContinuityID := space.Data.CreatedByAccountContinuityID
	if effectiveGate != "" {
		if gateErr := CheckGatedWrite(ctx, tx, GatedWriteParams{
			SpaceID:      space.ID,
			Gate:         effectiveGate,
			Action:       WriteActionEnrollSpaceLegacyLineage,
			ActorUserID:  request.ActorUID,
			TargetUserID: request.ExpectedOwnerUID,
			Payload: ChildSpaceLifecycleWritePayload{
				Action:        WriteActionEnrollSpaceLegacyLineage,
				SpaceID:       space.ID,
				ParentSpaceID: parentID,
				LineageID:     space.Data.LineageID,
				CurrentStatus: string(space.Data.Status),
				ViaSystem:     request.SystemPrincipal != nil,
			},
		}); gateErr != nil {
			return nil, gateErr
		}
	}

	// A transaction decorator or gate callback can retain the loaded record.
	// Never turn a changed or cleared creator incarnation into a repair write.
	if err := validateLegacyEnrollmentOwnerIdentity(space.Data, owner.Data, validatedOwnerUID, validatedCreatorContinuityID); err != nil {
		return nil, err
	}
	observedAt := a.now().UTC().Truncate(time.Microsecond)
	epoch := space.Data.LifecycleEpoch
	lineageID := space.Data.LineageID
	var updateEpoch, updateLineage, insertAnchor bool

	if epoch == "" {
		mintedEpoch, err := a.newEpoch()
		if err != nil {
			return nil, fmt.Errorf("failed to mint Space lifecycle epoch: %w", err)
		}
		if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(mintedEpoch); err != nil {
			return nil, err
		}
		epoch = mintedEpoch
		updateEpoch = true
	}

	if lineageID == "" {
		mintedLineage, err := a.newLineage()
		if err != nil {
			return nil, fmt.Errorf("failed to mint Space lineage ID: %w", err)
		}
		if err := dbo4spaceus.ValidateSpaceLineageID(mintedLineage); err != nil {
			return nil, err
		}
		if err := validateLegacyEnrollmentOwnerIdentity(space.Data, owner.Data, validatedOwnerUID, validatedCreatorContinuityID); err != nil {
			return nil, err
		}
		lineageID = mintedLineage
		updateLineage = true
		insertAnchor = true
	} else {
		anchorKey := dbo4spaceus.NewHistoryLineageKey(request.SpaceID, lineageID)
		var existingAnchor dbo4spaceus.HistoryLineageDbo
		anchorRec := dalrecord.NewRecordWithData(anchorKey, &existingAnchor)
		anchorErr := tx.Get(ctx, anchorRec)
		if err := validateLegacyEnrollmentOwnerIdentity(space.Data, owner.Data, validatedOwnerUID, validatedCreatorContinuityID); err != nil {
			return nil, err
		}
		if anchorErr != nil {
			if !dalrecord.IsNotFound(anchorErr) {
				return nil, fmt.Errorf("%w: failed reading lineage anchor: %w", contract4spaceus.ErrSpaceLineageUnavailable, anchorErr)
			}
			insertAnchor = true
		} else if vErr := existingAnchor.Validate(); vErr != nil ||
			existingAnchor.LineageID != lineageID ||
			existingAnchor.OriginOwnerUID != validatedOwnerUID ||
			(existingAnchor.OriginOwnerAccountContinuityID != "" && existingAnchor.OriginOwnerAccountContinuityID != validatedCreatorContinuityID) {
			return nil, fmt.Errorf("%w: corrupt or mismatched lineage anchor", contract4spaceus.ErrSpaceLineageUnavailable)
		}
	}

	snapshot := contract4spaceus.SpaceLifecycleAndLineageSnapshot{
		SpaceID:                      space.ID,
		ParentSpaceID:                parentID,
		SpaceType:                    coretypes.CanonicalSpaceType(space.Data.Type),
		InviteGate:                   space.Data.InviteGate,
		Status:                       space.Data.Status,
		LifecycleEpoch:               epoch,
		LineageID:                    lineageID,
		Version:                      space.Data.Version,
		CreatedBy:                    validatedOwnerUID,
		CreatedByAccountContinuityID: validatedCreatorContinuityID,
		CreatedAt:                    space.Data.CreatedAt,
		UpdatedBy:                    space.Data.UpdatedBy,
		UpdatedAt:                    space.Data.UpdatedAt,
	}
	if updateEpoch || updateLineage {
		snapshot.Version++
		snapshot.UpdatedAt = observedAt
	}
	if err := snapshot.Validate(); err != nil {
		return nil, err
	}

	var anchorRec dalrecord.Record
	if insertAnchor {
		anchor := &dbo4spaceus.HistoryLineageDbo{
			Version:                        1,
			SpaceID:                        space.ID,
			ParentSpaceID:                  parentID,
			SpaceType:                      coretypes.CanonicalSpaceType(space.Data.Type),
			InviteGate:                     space.Data.InviteGate,
			LineageID:                      lineageID,
			OriginOwnerUID:                 validatedOwnerUID,
			OriginOwnerAccountContinuityID: validatedCreatorContinuityID,
			EnrollmentMode:                 "legacy_enrolled",
			CreatedAt:                      observedAt,
		}
		if err := anchor.Validate(); err != nil {
			return nil, err
		}
		anchorRec = dalrecord.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(space.ID, lineageID), anchor)
	}

	return &preparedSpaceLegacyLineageEnrollment{
		space:              space,
		ownerData:          owner.Data,
		provedOwnerUID:     validatedOwnerUID,
		provedContinuityID: validatedCreatorContinuityID,
		snapshot:           snapshot,
		epoch:              epoch,
		lineageID:          lineageID,
		updateEpoch:        updateEpoch,
		updateLineage:      updateLineage,
		anchorRec:          anchorRec,
		observedAt:         observedAt,
		tx:                 tx,
	}, nil
}

type preparedSpaceLegacyLineageEnrollment struct {
	ownerData          *dbo4userus.UserDbo
	provedOwnerUID     string
	provedContinuityID string
	space              dbo4spaceus.SpaceEntry
	snapshot           contract4spaceus.SpaceLifecycleAndLineageSnapshot
	epoch              string
	lineageID          string
	updateEpoch        bool
	updateLineage      bool
	anchorRec          dalrecord.Record
	observedAt         time.Time
	tx                 dal.ReadwriteTransaction
	mu                 sync.Mutex
	applied            bool
}

// The entry records may be retained by a transaction decorator. The proved
// scalar identity cannot be rebound by later reads or between Prepare and Apply.
func validateLegacyEnrollmentOwnerIdentity(space *dbo4spaceus.SpaceDbo, owner *dbo4userus.UserDbo, ownerUID, continuityID string) error {
	if space == nil || owner == nil || continuityID == "" || owner.AccountContinuityID != continuityID ||
		space.CreatedBy != ownerUID || space.CreatedByAccountContinuityID != continuityID {
		return fmt.Errorf("%w: original creator account continuity changed during legacy enrollment", contract4spaceus.ErrSpaceLineageUnavailable)
	}
	return nil
}

func (p *preparedSpaceLegacyLineageEnrollment) Snapshot() contract4spaceus.SpaceLifecycleAndLineageSnapshot {
	if p == nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}
	}
	return p.snapshot
}

func (p *preparedSpaceLegacyLineageEnrollment) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if p == nil || p.space.Data == nil || ctx == nil || tx == nil || p.tx == nil || p.observedAt.IsZero() {
		return errors.New("prepared Space legacy lineage enrollment is invalid")
	}
	if !sameRootSpaceLifecycleTransaction(p.tx, tx) {
		return errors.New("prepared Space legacy lineage enrollment must be applied to the transaction that prepared it")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared Space legacy lineage enrollment has already been applied")
	}
	if err := validateLegacyEnrollmentOwnerIdentity(p.space.Data, p.ownerData, p.provedOwnerUID, p.provedContinuityID); err != nil {
		return err
	}
	p.applied = true

	if p.updateEpoch || p.updateLineage {
		var updates []update.Update
		if p.updateEpoch {
			p.space.Data.LifecycleEpoch = p.epoch
			updates = append(updates, update.ByFieldName("lifecycleEpoch", p.epoch))
		}
		if p.updateLineage {
			p.space.Data.LineageID = p.lineageID
			updates = append(updates, update.ByFieldName("lineageId", p.lineageID))
		}

		p.space.Data.IncreaseVersion(p.observedAt, p.space.Data.UpdatedBy)
		if err := p.space.Data.Validate(); err != nil {
			return fmt.Errorf("space is invalid before legacy lineage enrollment: %w", err)
		}
		updates = append(updates,
			update.ByFieldName("v", p.space.Data.Version),
			update.ByFieldName("timestamp", p.observedAt),
			update.ByFieldName("updatedAt", p.observedAt),
		)
		if err := tx.Update(ctx, p.space.Key, updates); err != nil {
			return fmt.Errorf("failed updating Space legacy lifecycle/lineage metadata: %w", err)
		}
	}
	if p.anchorRec != nil {
		if err := tx.Insert(ctx, p.anchorRec); err != nil {
			return fmt.Errorf("failed inserting Space lineage anchor: %w", err)
		}
	}
	return nil
}

func spaceLifecycleAndLineageSnapshotFromSpace(space dbo4spaceus.SpaceEntry) (contract4spaceus.SpaceLifecycleAndLineageSnapshot, error) {
	if !space.Record.Exists() || space.Data == nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: Space does not exist", contract4spaceus.ErrChildSpaceLifecycleUnavailable)
	}
	if err := space.Data.Validate(); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: Space is invalid: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if !dbo4spaceus.IsRootSpaceLifecycleStatus(space.Data.Status) {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: Space status %q is not active or archived", contract4spaceus.ErrChildSpaceLifecycleUnavailable, space.Data.Status)
	}
	if err := dbo4spaceus.ValidateSpaceLifecycleEpoch(space.Data.LifecycleEpoch); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	if err := dbo4spaceus.ValidateSpaceLineageID(space.Data.LineageID); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: %v", contract4spaceus.ErrSpaceLineageUnavailable, err)
	}
	snapshot := contract4spaceus.SpaceLifecycleAndLineageSnapshot{
		SpaceID:                      space.ID,
		ParentSpaceID:                coretypes.SpaceID(space.Data.ParentSpaceID),
		SpaceType:                    coretypes.CanonicalSpaceType(space.Data.Type),
		InviteGate:                   space.Data.InviteGate,
		Status:                       space.Data.Status,
		LifecycleEpoch:               space.Data.LifecycleEpoch,
		LineageID:                    space.Data.LineageID,
		Version:                      space.Data.Version,
		CreatedBy:                    space.Data.CreatedBy,
		CreatedByAccountContinuityID: space.Data.CreatedByAccountContinuityID,
		CreatedAt:                    space.Data.CreatedAt,
		UpdatedBy:                    space.Data.UpdatedBy,
		UpdatedAt:                    space.Data.UpdatedAt,
	}
	if err := snapshot.Validate(); err != nil {
		return contract4spaceus.SpaceLifecycleAndLineageSnapshot{}, fmt.Errorf("%w: %v", contract4spaceus.ErrChildSpaceLifecycleUnavailable, err)
	}
	return snapshot, nil
}
