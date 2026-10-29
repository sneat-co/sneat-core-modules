package facade4spaceus

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"sync"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
)

// Refusal codes of DeleteSpace. Each is the prefix of the error message and is
// matched with errors.Is against the exported Err* sentinels below.
const (
	DeleteSpaceCodeSpaceNotFound      = "space_delete_space_not_found"
	DeleteSpaceCodeNotOwner           = "space_delete_not_owner"
	DeleteSpaceCodeNotGroup           = "space_delete_not_group"
	DeleteSpaceCodeOtherUsers         = "space_delete_other_users"
	DeleteSpaceCodeChildSpaces        = "space_delete_child_spaces"
	DeleteSpaceCodePublicSlug         = "space_delete_public_slug"
	DeleteSpaceCodePendingInvites     = "space_delete_pending_invites"
	DeleteSpaceCodeInvitesUnverified  = "space_delete_invites_unverified"
	DeleteSpaceCodeNoCleanup          = "space_delete_module_without_cleanup"
	DeleteSpaceCodeModuleData         = "space_delete_module_data_remains"
	DeleteSpaceCodeTooManyCoreRecords = "space_delete_too_many_core_records"
)

// DeleteSpaceRefusal is the error DeleteSpace returns when a precondition does
// not hold. Nothing is written when it is returned. It wraps facade.ErrForbidden
// (not the owner) or facade.ErrBadRequest (every other refusal), so the HTTP
// layer answers 403 or 400, and its message starts with the stable Code.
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
	ErrDeleteSpaceSpaceNotFound      = newDeleteSpaceRefusal(DeleteSpaceCodeSpaceNotFound, facade.ErrBadRequest)
	ErrDeleteSpaceNotOwner           = newDeleteSpaceRefusal(DeleteSpaceCodeNotOwner, facade.ErrForbidden)
	ErrDeleteSpaceNotGroup           = newDeleteSpaceRefusal(DeleteSpaceCodeNotGroup, facade.ErrBadRequest)
	ErrDeleteSpaceOtherUsers         = newDeleteSpaceRefusal(DeleteSpaceCodeOtherUsers, facade.ErrBadRequest)
	ErrDeleteSpaceChildSpaces        = newDeleteSpaceRefusal(DeleteSpaceCodeChildSpaces, facade.ErrBadRequest)
	ErrDeleteSpacePublicSlug         = newDeleteSpaceRefusal(DeleteSpaceCodePublicSlug, facade.ErrBadRequest)
	ErrDeleteSpacePendingInvites     = newDeleteSpaceRefusal(DeleteSpaceCodePendingInvites, facade.ErrBadRequest)
	ErrDeleteSpaceInvitesUnverified  = newDeleteSpaceRefusal(DeleteSpaceCodeInvitesUnverified, facade.ErrBadRequest)
	ErrDeleteSpaceNoCleanup          = newDeleteSpaceRefusal(DeleteSpaceCodeNoCleanup, facade.ErrBadRequest)
	ErrDeleteSpaceModuleData         = newDeleteSpaceRefusal(DeleteSpaceCodeModuleData, facade.ErrBadRequest)
	ErrDeleteSpaceTooManyCoreRecords = newDeleteSpaceRefusal(DeleteSpaceCodeTooManyCoreRecords, facade.ErrBadRequest)
)

func refuseDeleteSpace(sentinel *DeleteSpaceRefusal, format string, args ...any) error {
	return &DeleteSpaceRefusal{Code: sentinel.Code, Detail: fmt.Sprintf(format, args...), class: sentinel.class}
}

// MaxCapabilityReservationsDeletedWithSpace bounds the Core-owned capability
// reservation evidence (spaces/{id}/_capabilityReservations) one DeleteSpace
// transaction removes. More than this refuses the deletion with
// DeleteSpaceCodeTooManyCoreRecords instead of risking Firestore's 500-write
// transaction limit.
const MaxCapabilityReservationsDeletedWithSpace = 100

// alwaysPresentSpaceDataModules are modules whose records CreateSpace writes
// for EVERY Space, whether or not they appear in SpaceDbo.Modules: the
// contactus contributor inserts the Space's contactus record and the creator's
// member contact. Deletion therefore needs their participants too.
var alwaysPresentSpaceDataModules = []coretypes.ExtID{const4contactus.ExtensionID}

var spaceDataCleanupParticipants = struct {
	sync.RWMutex
	byModule map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant
}{byModule: make(map[coretypes.ExtID]contract4spaceus.SpaceDataCleanupParticipant)}

// RegisterSpaceDataCleanupParticipant registers the cleanup participant of a
// module that stores data in Spaces. A module (or the host composing it)
// calls it once at startup; registering again for the same module replaces
// the previous participant.
func RegisterSpaceDataCleanupParticipant(moduleID coretypes.ExtID, participant contract4spaceus.SpaceDataCleanupParticipant) {
	if moduleID == "" {
		panic("RegisterSpaceDataCleanupParticipant: moduleID is empty")
	}
	if participant == nil {
		panic("RegisterSpaceDataCleanupParticipant: participant is nil")
	}
	spaceDataCleanupParticipants.Lock()
	defer spaceDataCleanupParticipants.Unlock()
	spaceDataCleanupParticipants.byModule[moduleID] = participant
}

func getSpaceDataCleanupParticipant(moduleID coretypes.ExtID) contract4spaceus.SpaceDataCleanupParticipant {
	spaceDataCleanupParticipants.RLock()
	defer spaceDataCleanupParticipants.RUnlock()
	return spaceDataCleanupParticipants.byModule[moduleID]
}

var pendingSpaceInvites = struct {
	sync.RWMutex
	reader contract4invitus.PendingSpaceInvitesReader
}{}

// RegisterPendingSpaceInvitesReader wires the invitus reader DeleteSpace uses
// to refuse a Space that still has pending invites. invitus.Extension()
// registers facade4invitus.NewSpaceInvites(). Without a reader DeleteSpace
// refuses with DeleteSpaceCodeInvitesUnverified.
func RegisterPendingSpaceInvitesReader(reader contract4invitus.PendingSpaceInvitesReader) {
	if reader == nil {
		panic("RegisterPendingSpaceInvitesReader: reader is nil")
	}
	pendingSpaceInvites.Lock()
	defer pendingSpaceInvites.Unlock()
	pendingSpaceInvites.reader = reader
}

func getPendingSpaceInvitesReader() contract4invitus.PendingSpaceInvitesReader {
	pendingSpaceInvites.RLock()
	defer pendingSpaceInvites.RUnlock()
	return pendingSpaceInvites.reader
}

// DeleteSpace deletes a group Space whose owner is its only remaining user.
//
// It refuses (see the DeleteSpaceCode* constants) unless the caller is the
// Space owner, the Space type is group, Space.UserIDs is exactly [caller], the
// Space has no child Spaces, no claimed public slug and no pending invites,
// and every module that holds data in it (SpaceDbo.Modules plus
// alwaysPresentSpaceDataModules) has a registered cleanup participant whose
// prepared cleanup reports IsEmpty.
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
	plan.space = dbo4spaceus.NewSpaceEntry(spaceID)
	plan.user = dbo4userus.NewUserEntry(actorID)
	if err = tx.GetMulti(ctx, []dalrecord.Record{plan.space.Record, plan.user.Record}); err != nil {
		return plan, fmt.Errorf("failed to load space and user records: %w", err)
	}
	if !plan.space.Record.Exists() {
		return plan, refuseDeleteSpace(ErrDeleteSpaceSpaceNotFound, "space %s does not exist", spaceID)
	}
	space := plan.space.Data
	if !plan.user.Record.Exists() || !slices.Contains(space.UserIDs, actorID) {
		return plan, refuseDeleteSpace(ErrDeleteSpaceNotOwner, "caller is not a member of the space")
	}
	if brief := plan.user.Data.GetUserSpaceInfoByID(spaceID); brief == nil || !brief.HasRole(const4contactus.SpaceMemberRoleOwner) {
		return plan, refuseDeleteSpace(ErrDeleteSpaceNotOwner, "caller is not an owner of the space")
	}
	if spaceType := coretypes.CanonicalSpaceType(space.Type); spaceType != coretypes.SpaceTypeGroup {
		return plan, refuseDeleteSpace(ErrDeleteSpaceNotGroup, "space type %q can not be deleted, only %q", space.Type, coretypes.SpaceTypeGroup)
	}
	if len(space.UserIDs) != 1 {
		return plan, refuseDeleteSpace(ErrDeleteSpaceOtherUsers, "space has %d users; remove the other members first", len(space.UserIDs))
	}
	if space.PublicSlug != nil {
		return plan, refuseDeleteSpace(ErrDeleteSpacePublicSlug, "space has claimed public slug %q", space.PublicSlug.Slug)
	}

	participants, err := spaceDataCleanupParticipantsFor(space)
	if err != nil {
		return plan, err
	}

	if err = refuseIfHasChildSpaces(ctx, tx, spaceID); err != nil {
		return plan, err
	}
	if err = refuseIfHasPendingInvites(ctx, tx, spaceID); err != nil {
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

// spaceDataCleanupParticipantsFor resolves a participant for every module that
// holds data in the space, in a deterministic order, refusing on the first
// module without one.
func spaceDataCleanupParticipantsFor(space *dbo4spaceus.SpaceDbo) ([]moduleParticipant, error) {
	moduleIDs := slices.Clone(alwaysPresentSpaceDataModules)
	for _, module := range space.Modules {
		if moduleID := coretypes.ExtID(module); !slices.Contains(moduleIDs, moduleID) {
			moduleIDs = append(moduleIDs, moduleID)
		}
	}
	sort.Slice(moduleIDs, func(i, j int) bool { return moduleIDs[i] < moduleIDs[j] })
	participants := make([]moduleParticipant, 0, len(moduleIDs))
	for _, moduleID := range moduleIDs {
		participant := getSpaceDataCleanupParticipant(moduleID)
		if participant == nil {
			return nil, refuseDeleteSpace(ErrDeleteSpaceNoCleanup, "module %s has no registered space data cleanup participant", moduleID)
		}
		participants = append(participants, moduleParticipant{moduleID: moduleID, participant: participant})
	}
	return participants, nil
}

func refuseIfHasChildSpaces(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID) error {
	query := dal.From(dal.NewRootCollectionRef(dbo4spaceus.SpacesCollection, "")).
		NewQuery().
		WhereField("parentSpaceID", dal.Equal, string(spaceID)).
		Limit(1).
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithIncompleteKey(dbo4spaceus.SpacesCollection, reflect.String, new(dbo4spaceus.SpaceDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, tx)
	if err != nil {
		return fmt.Errorf("failed to query child spaces: %w", err)
	}
	if len(records) > 0 {
		return refuseDeleteSpace(ErrDeleteSpaceChildSpaces, "space has child spaces, e.g. %v", records[0].Key().ID)
	}
	return nil
}

func refuseIfHasPendingInvites(ctx context.Context, tx dal.ReadSession, spaceID coretypes.SpaceID) error {
	reader := getPendingSpaceInvitesReader()
	if reader == nil {
		return refuseDeleteSpace(ErrDeleteSpaceInvitesUnverified, "no pending invites reader is registered")
	}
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
		SelectIntoRecord(func() dalrecord.Record {
			return dalrecord.NewRecordWithIncompleteKey(dbo4spaceus.CapabilityReservationsCollection, reflect.String, new(dbo4spaceus.CapabilityReservationDbo))
		})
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
		keys[i] = dbo4spaceus.NewCapabilityReservationEntry(spaceID, rec.Key().ID.(string)).Key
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
