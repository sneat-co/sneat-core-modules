package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// Refusal codes of DeleteSpace. Each is the prefix of the error message and is
// matched with errors.Is against the exported Err* sentinels below.
const (
	DeleteSpaceCodeNotOwner           = "space_delete_not_owner"
	DeleteSpaceCodeNotGroup           = "space_delete_not_group"
	DeleteSpaceCodeOtherUsers         = "space_delete_other_users"
	DeleteSpaceCodeChildSpaces        = "space_delete_child_spaces"
	DeleteSpaceCodePublicSlug         = "space_delete_public_slug"
	DeleteSpaceCodePendingInvites     = "space_delete_pending_invites"
	DeleteSpaceCodeInvitesUnverified  = "space_delete_invites_unverified"
	DeleteSpaceCodeHostUndeclared     = "space_delete_host_extensions_undeclared"
	DeleteSpaceCodeNoCleanup          = "space_delete_module_without_cleanup"
	DeleteSpaceCodeModuleData         = "space_delete_module_data_remains"
	DeleteSpaceCodeTooManyCoreRecords = "space_delete_too_many_core_records"
)

// notOwnerDetail is the only detail a not-owner refusal carries, so a missing
// Space and a non-owner look identical.
const notOwnerDetail = "caller is not a current owner of the space"

// DeleteSpaceRefusal is the error DeleteSpace returns when a precondition does
// not hold. Nothing is written when it is returned. It wraps facade.ErrForbidden
// (not the owner, including a missing Space) or facade.ErrBadRequest (every
// other refusal), so the HTTP layer answers 403 or 400, and its message starts
// with the stable Code.
type DeleteSpaceRefusal struct {
	Code   string
	Detail string
	class  error
}

func (e *DeleteSpaceRefusal) Error() string {
	if e.Detail == "" {
		return e.Code
	}
	return e.Code + ": " + e.Detail
}

// Unwrap exposes the HTTP class (facade.ErrForbidden or facade.ErrBadRequest).
func (e *DeleteSpaceRefusal) Unwrap() error { return e.class }

// Is matches any DeleteSpaceRefusal with the same Code.
func (e *DeleteSpaceRefusal) Is(target error) bool {
	refusal, ok := target.(*DeleteSpaceRefusal)
	return ok && refusal.Code == e.Code
}

func newDeleteSpaceRefusal(code string, class error) *DeleteSpaceRefusal {
	return &DeleteSpaceRefusal{Code: code, class: class}
}

// Sentinels for errors.Is(err, ErrDeleteSpace...).
var (
	ErrDeleteSpaceNotOwner           = newDeleteSpaceRefusal(DeleteSpaceCodeNotOwner, facade.ErrForbidden)
	ErrDeleteSpaceNotGroup           = newDeleteSpaceRefusal(DeleteSpaceCodeNotGroup, facade.ErrBadRequest)
	ErrDeleteSpaceOtherUsers         = newDeleteSpaceRefusal(DeleteSpaceCodeOtherUsers, facade.ErrBadRequest)
	ErrDeleteSpaceChildSpaces        = newDeleteSpaceRefusal(DeleteSpaceCodeChildSpaces, facade.ErrBadRequest)
	ErrDeleteSpacePublicSlug         = newDeleteSpaceRefusal(DeleteSpaceCodePublicSlug, facade.ErrBadRequest)
	ErrDeleteSpacePendingInvites     = newDeleteSpaceRefusal(DeleteSpaceCodePendingInvites, facade.ErrBadRequest)
	ErrDeleteSpaceInvitesUnverified  = newDeleteSpaceRefusal(DeleteSpaceCodeInvitesUnverified, facade.ErrBadRequest)
	ErrDeleteSpaceHostUndeclared     = newDeleteSpaceRefusal(DeleteSpaceCodeHostUndeclared, facade.ErrBadRequest)
	ErrDeleteSpaceNoCleanup          = newDeleteSpaceRefusal(DeleteSpaceCodeNoCleanup, facade.ErrBadRequest)
	ErrDeleteSpaceModuleData         = newDeleteSpaceRefusal(DeleteSpaceCodeModuleData, facade.ErrBadRequest)
	ErrDeleteSpaceTooManyCoreRecords = newDeleteSpaceRefusal(DeleteSpaceCodeTooManyCoreRecords, facade.ErrBadRequest)
)

func refuseDeleteSpace(sentinel *DeleteSpaceRefusal, format string, args ...any) error {
	return &DeleteSpaceRefusal{Code: sentinel.Code, Detail: fmt.Sprintf(format, args...), class: sentinel.class}
}

// MaxCapabilityReservationsDeletedWithSpace bounds the Core-owned capability
// reservation evidence (spaces/{id}/_capabilityReservations) one DeleteSpace
// transaction removes. More refuses with DeleteSpaceCodeTooManyCoreRecords
// instead of risking Firestore's 500-write transaction limit.
const MaxCapabilityReservationsDeletedWithSpace = 100

// MaxExtRecordsScannedOnSpaceDelete bounds the keys-only scan of
// spaces/{id}/ext that discovers modules holding data. More ext records than
// this refuses with DeleteSpaceCodeTooManyCoreRecords.
const MaxExtRecordsScannedOnSpaceDelete = 100

// DeleteSpace deletes a group Space whose owner is its only remaining user.
//
// It refuses (see the DeleteSpaceCode* constants) unless the caller is a
// current owner (dal4spaceus.ReadSpaceOwnerInSession), the Space type is group,
// Space.UserIDs is exactly [caller], the Space has no child Spaces, no claimed
// public slug and no pending invites, the host has declared its extensions,
// and every module that may hold data in it has a registered cleanup
// participant whose prepared cleanup reports IsEmpty.
//
// Modules asked are the union of: every host-declared or required module,
// every ext record ID found under spaces/{id}/ext, and SpaceDbo.Modules (which
// only ever adds requirements). The ext scan cannot see "phantom" ext parents
// (subcollections under a missing ext/{module} document), which is why the
// host-declared set is mandatory.
//
// In one transaction, after all reads, it then runs each participant's
// DeleteSpaceData, deletes Core's capability reservation evidence, removes the
// Space from the owner's user record (spaces map, spaceIDs and, when it was
// the default, defaultSpaceRef), and deletes spaces/{id}.
func DeleteSpace(ctx facade.ContextWithUser, request dto4spaceus.SpaceRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	actorID := ctx.User().GetUserID()
	return facade.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := prepareSpaceDeletion(ctx, tx, request.SpaceID, actorID)
		if err != nil {
			return err
		}
		return plan.apply(ctx, tx)
	})
}

// spaceDeletionPlan is built from one transaction attempt's reads.
type spaceDeletionPlan struct {
	space        dbo4spaceus.SpaceEntry
	user         dbo4userus.UserEntry
	cleanups     []contract4spaceus.SpaceDataCleanup
	reservations []*dalrecord.Key
}

// prepareSpaceDeletion performs every read and every refusal check.
func prepareSpaceDeletion(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, actorID string) (plan spaceDeletionPlan, err error) {
	// Authorize before revealing anything about the Space, including whether
	// it exists.
	if plan.space, plan.user, err = dal4spaceus.ReadSpaceOwnerInSession(ctx, tx, spaceID, actorID); err != nil {
		if dal4spaceus.IsNotSpaceOwner(err) {
			return plan, refuseDeleteSpace(ErrDeleteSpaceNotOwner, notOwnerDetail)
		}
		return plan, err
	}
	space := plan.space.Data
	if spaceType := coretypes.CanonicalSpaceType(space.Type); spaceType != coretypes.SpaceTypeGroup {
		return plan, refuseDeleteSpace(ErrDeleteSpaceNotGroup, "space type %q can not be deleted, only %q", space.Type, coretypes.SpaceTypeGroup)
	}
	if len(space.UserIDs) != 1 {
		return plan, refuseDeleteSpace(ErrDeleteSpaceOtherUsers, "space has %d users; remove the other members first", len(space.UserIDs))
	}
	if space.PublicSlug != nil {
		return plan, refuseDeleteSpace(ErrDeleteSpacePublicSlug, "space has claimed public slug %q", space.PublicSlug.Slug)
	}

	registry := snapshotSpaceDataRegistry()
	if !registry.hostDeclared {
		return plan, refuseDeleteSpace(ErrDeleteSpaceHostUndeclared, "the host has not declared its extensions (facade4spaceus.DeclareHostExtensions)")
	}
	if registry.invitesReader == nil {
		return plan, refuseDeleteSpace(ErrDeleteSpaceInvitesUnverified, "no pending invites reader is registered")
	}

	extIDs, err := spaceExtRecordIDs(ctx, tx, spaceID)
	if err != nil {
		return plan, err
	}
	participants, err := registry.participantsFor(space, extIDs)
	if err != nil {
		return plan, err
	}
	if err = refuseIfHasChildSpaces(ctx, tx, spaceID); err != nil {
		return plan, err
	}
	if err = refuseIfHasPendingInvites(ctx, tx, registry.invitesReader, spaceID); err != nil {
		return plan, err
	}
	if plan.reservations, err = capabilityReservationKeys(ctx, tx, spaceID); err != nil {
		return plan, err
	}

	for _, participant := range participants {
		request := contract4spaceus.SpaceDataCleanupRequest{SpaceID: spaceID, ModuleID: participant.moduleID, ActorUserID: actorID}
		cleanup, err := participant.participant.PrepareSpaceDataCleanup(ctx, tx, request)
		if err != nil {
			return plan, fmt.Errorf("failed to prepare %s data cleanup: %w", participant.moduleID, err)
		}
		if cleanup == nil || !cleanup.IsEmpty() {
			return plan, refuseDeleteSpace(ErrDeleteSpaceModuleData, "module %s still holds data in the space", participant.moduleID)
		}
		plan.cleanups = append(plan.cleanups, cleanup)
	}
	return plan, nil
}

type moduleParticipant struct {
	moduleID    coretypes.ExtID
	participant contract4spaceus.SpaceDataCleanupParticipant
}

// participantsFor resolves a participant for every module that may hold data
// in the space, in a deterministic order, refusing on the first without one.
func (registry spaceDataRegistrySnapshot) participantsFor(space *dbo4spaceus.SpaceDbo, extIDs []coretypes.ExtID) ([]moduleParticipant, error) {
	moduleIDs := slices.Clone(registry.required)
	moduleIDs = append(moduleIDs, extIDs...)
	for _, module := range space.Modules {
		moduleIDs = append(moduleIDs, coretypes.ExtID(module))
	}
	sort.Slice(moduleIDs, func(i, j int) bool { return moduleIDs[i] < moduleIDs[j] })
	moduleIDs = slices.Compact(moduleIDs)
	participants := make([]moduleParticipant, 0, len(moduleIDs))
	for _, moduleID := range moduleIDs {
		participant := registry.participants[moduleID]
		if participant == nil {
			return nil, refuseDeleteSpace(ErrDeleteSpaceNoCleanup, "module %s has no registered space data cleanup participant", moduleID)
		}
		participants = append(participants, moduleParticipant{moduleID: moduleID, participant: participant})
	}
	return participants, nil
}

// spaceExtRecordIDs runs a bounded keys-only query of spaces/{id}/ext.
func spaceExtRecordIDs(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID) ([]coretypes.ExtID, error) {
	query := dal.From(dal.NewCollectionRef(dbo4spaceus.SpaceModulesCollection, "", dbo4spaceus.NewSpaceKey(spaceID))).
		NewQuery().
		Limit(MaxExtRecordsScannedOnSpaceDelete + 1).
		SelectKeysOnly(reflect.String)
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to query space ext records: %w", err)
	}
	if len(records) > MaxExtRecordsScannedOnSpaceDelete {
		return nil, refuseDeleteSpace(ErrDeleteSpaceTooManyCoreRecords,
			"space has more than %d ext records", MaxExtRecordsScannedOnSpaceDelete)
	}
	ids := make([]coretypes.ExtID, len(records))
	for i, rec := range records {
		ids[i] = coretypes.ExtID(fmt.Sprint(rec.Key().ID))
	}
	return ids, nil
}

func refuseIfHasChildSpaces(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID) error {
	childID, err := firstChildSpaceID(ctx, tx, spaceID)
	if err != nil {
		return err
	}
	if childID != "" {
		return refuseDeleteSpace(ErrDeleteSpaceChildSpaces, "space has child spaces, e.g. %v", childID)
	}
	return nil
}

// firstChildSpaceID returns the ID of one child Space that meets conditions, or
// "" when there is none.
func firstChildSpaceID(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID, conditions ...dal.Condition) (string, error) {
	query := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
		NewQuery().
		Where(append(conditions, dal.WhereField("parentSpaceID", dal.Equal, string(spaceID)))...).
		Limit(1).
		SelectKeysOnly(reflect.String)
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
	if err != nil {
		return "", fmt.Errorf("failed to query child spaces: %w", err)
	}
	if len(records) == 0 {
		return "", nil
	}
	return fmt.Sprint(records[0].Key().ID), nil
}

func refuseIfHasPendingInvites(ctx context.Context, tx dal.ReadSession, reader contract4spaceus.PendingSpaceInvitesReader, spaceID coretypes.SpaceID) error {
	hasPending, err := reader.HasPendingSpaceInvitesInSession(ctx, tx, spaceID)
	if err != nil {
		return fmt.Errorf("failed to check pending invites: %w", err)
	}
	if hasPending {
		return refuseDeleteSpace(ErrDeleteSpacePendingInvites, "revoke the space's pending invites first")
	}
	return nil
}

func capabilityReservationKeys(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID) ([]*dalrecord.Key, error) {
	query := dal.From(dal.NewCollectionRef(dbo4spaceus.CapabilityReservationsCollection, "", dbo4spaceus.NewSpaceKey(spaceID))).
		NewQuery().
		Limit(MaxCapabilityReservationsDeletedWithSpace + 1).
		SelectKeysOnly(reflect.String)
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
	if err != nil {
		return nil, fmt.Errorf("failed to query capability reservations: %w", err)
	}
	if len(records) > MaxCapabilityReservationsDeletedWithSpace {
		return nil, refuseDeleteSpace(ErrDeleteSpaceTooManyCoreRecords,
			"space has more than %d capability reservation records", MaxCapabilityReservationsDeletedWithSpace)
	}
	keys := make([]*dalrecord.Key, len(records))
	for i, rec := range records {
		keys[i] = dbo4spaceus.NewCapabilityReservationEntry(spaceID, fmt.Sprint(rec.Key().ID)).Key
	}
	return keys, nil
}

// apply performs every write of the deletion. It reads nothing.
func (plan spaceDeletionPlan) apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	for _, cleanup := range plan.cleanups {
		if err := cleanup.DeleteSpaceData(ctx, tx); err != nil {
			return fmt.Errorf("failed to delete module data of the space: %w", err)
		}
	}
	if len(plan.reservations) > 0 {
		if err := tx.DeleteMulti(ctx, plan.reservations); err != nil {
			return fmt.Errorf("failed to delete capability reservations: %w", err)
		}
	}
	spaceID := string(plan.space.ID)
	userUpdates := []update.Update{
		update.DeleteByFieldPath(dbo4spaceus.SpacesFiled, spaceID),
		update.ByFieldName("spaceIDs", slices.DeleteFunc(slices.Clone(plan.user.Data.SpaceIDs), func(id string) bool { return id == spaceID })),
	}
	if plan.user.Data.DefaultSpaceID == spaceID {
		userUpdates = append(userUpdates, update.ByFieldName("defaultSpaceRef", ""))
	}
	if err := tx.Update(ctx, plan.user.Key, userUpdates); err != nil {
		return fmt.Errorf("failed to remove the space from the owner's user record: %w", err)
	}
	if err := tx.Delete(ctx, plan.space.Key); err != nil {
		return fmt.Errorf("failed to delete the space record: %w", err)
	}
	return nil
}
