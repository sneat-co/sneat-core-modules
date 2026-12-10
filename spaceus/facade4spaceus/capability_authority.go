package facade4spaceus

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var (
	// ErrCapabilityReservationConflict means a command ID was already bound to
	// different authority inputs. Retrying it with changed inputs is rejected.
	ErrCapabilityReservationConflict = errors.New("capability reservation command conflicts with existing authority")
	// ErrCapabilityReservationExpired means the adapter attempted to use a
	// reservation after its bounded lifetime.
	ErrCapabilityReservationExpired = errors.New("capability reservation has expired")
	// ErrCapabilityReservationNotFound hides persistence detail from adapters.
	ErrCapabilityReservationNotFound = errors.New("capability reservation not found")
)

// customerSpaceMemberRole mirrors the not-yet-released
// const4contactus.SpaceMemberRoleCustomer ("customer", sneat-co/ext-contactus
// PR #8). It is a paying/participating patron of a Space (e.g. a player
// invited to a venue), distinct from const4contactus.SpaceMemberRoleMember,
// which on a venue Space means an employee entitled to manage the venue's
// content (founder ruling, 2026-08-19). Replace this local literal with the
// real constant once this module's go.mod bumps past the ext-contactus
// release that defines it.
const customerSpaceMemberRole = "customer"

// CapabilityAuthority is the production Core Spaces implementation of the
// storage-neutral contract4spaceus.CapabilityAuthority interface.
type CapabilityAuthority struct {
	now   func() time.Time
	newID func() (string, error)
}

var _ contract4spaceus.CapabilityAuthority = (*CapabilityAuthority)(nil)
var _ contract4spaceus.RoleCapabilityAuthority = (*CapabilityAuthority)(nil)
var _ contract4spaceus.ExistingRoleCapabilityAuthority = (*CapabilityAuthority)(nil)
var _ contract4spaceus.TransactionalReservationValidator = (*CapabilityAuthority)(nil)
var _ contract4spaceus.TransactionalRoleCapabilityActivator = (*CapabilityAuthority)(nil)
var _ contract4spaceus.TransactionalPersonalCapabilityActivator = (*CapabilityAuthority)(nil)

type preparedRoleCapabilityActivation struct {
	space      dbo4spaceus.SpaceEntry
	modules    []string
	observedAt time.Time
	actorID    string
	changed    bool
	// briefUpdates bring the members' briefs of the space in step with the
	// new marker; read while planning, written by Apply.
	briefUpdates []dalrecord.Updates
	tx           dal.ReadwriteTransaction
	mu           sync.Mutex
	applied      bool
}

func (p *preparedRoleCapabilityActivation) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if tx == nil || p.space.Data == nil || p.observedAt.IsZero() {
		return errors.New("prepared capability activation is invalid")
	}
	if !sameCapabilityActivationTransaction(p.tx, tx) {
		return errors.New("prepared capability activation must be applied to the transaction that prepared it")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.applied {
		return errors.New("prepared capability activation has already been applied")
	}
	p.applied = true
	if !p.changed {
		return nil
	}
	p.space.Data.Modules = append([]string(nil), p.modules...)
	p.space.Data.IncreaseVersion(p.observedAt, p.actorID)
	if err := p.space.Data.Validate(); err != nil {
		return fmt.Errorf("space record is invalid before capability activation: %w", err)
	}
	if err := tx.Update(ctx, p.space.Key, []update.Update{
		update.ByFieldName("modules", p.modules),
		update.ByFieldName("v", p.space.Data.Version),
		update.ByFieldName("timestamp", p.observedAt),
		update.ByFieldName("updatedAt", p.observedAt),
		update.ByFieldName("updatedBy", p.actorID),
	}); err != nil {
		return err
	}
	return applyBriefUpdates(ctx, tx, p.briefUpdates)
}

// withModules returns a shallow copy of the space carrying modules, for
// computing member briefs before the space itself is written.
func withModules(space *dbo4spaceus.SpaceDbo, modules []string) *dbo4spaceus.SpaceDbo {
	planned := *space
	planned.Modules = modules
	return &planned
}

// planActivation builds the single-use plan. A new marker changes the space's
// modules, which every member's brief carries, so the members are read here,
// in the caller's read phase.
func planActivation(ctx context.Context, tx dal.ReadwriteTransaction, space dbo4spaceus.SpaceEntry, capability, actorID string, observedAt time.Time, known ...dbo4userus.UserEntry) (*preparedRoleCapabilityActivation, error) {
	modules := append([]string(nil), space.Data.Modules...)
	changed := !slices.Contains(modules, capability)
	var briefUpdates []dalrecord.Updates
	if changed {
		modules = append(modules, capability)
		var err error
		if briefUpdates, err = syncMemberBriefsReusing(ctx, tx, space.ID, withModules(space.Data, modules), observedAt.UTC(), known...); err != nil {
			return nil, err
		}
	}
	return &preparedRoleCapabilityActivation{space: space, modules: modules, observedAt: observedAt.UTC(), actorID: actorID, changed: changed, briefUpdates: briefUpdates, tx: tx}, nil
}

func sameCapabilityActivationTransaction(left, right dal.ReadwriteTransaction) bool {
	if left == nil || right == nil {
		return false
	}
	lv, rv := reflect.ValueOf(left), reflect.ValueOf(right)
	return lv.Type() == rv.Type() && lv.Comparable() && rv.Comparable() && lv.Interface() == rv.Interface()
}

// NewCapabilityAuthority returns the production implementation. It uses the
// DALgo transaction worker already used for space mutations; no external
// authority request is made from a transaction callback.
func NewCapabilityAuthority() *CapabilityAuthority {
	return &CapabilityAuthority{
		now:   time.Now,
		newID: newOpaqueReservationID,
	}
}

// PlanRoleCapabilityActivationInTransaction plans an explicit capability
// activation without writing. The caller can therefore finish its own domain
// reads and authorization checks before applying this marker and its domain
// mutation atomically.
func (a *CapabilityAuthority) PlanRoleCapabilityActivationInTransaction(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, request contract4spaceus.ReserveRoleCapabilityRequest, observedAt time.Time) (contract4spaceus.PreparedRoleCapabilityActivation, error) {
	actorID, err := authenticatedActorID(ctx)
	if err != nil {
		return nil, err
	}
	if tx == nil {
		return nil, errors.New("capability activation transaction is nil")
	}
	if observedAt.IsZero() {
		return nil, errors.New("capability activation time is required")
	}
	if err = validateCapabilityRequest(request.ReserveCapabilityRequest); err != nil {
		return nil, err
	}
	requiredRoles, err := normalizedRequiredRoles(request.RequiredRoles)
	if err != nil {
		return nil, err
	}
	space := dbo4spaceus.NewSpaceEntry(request.SpaceID)
	actor := dbo4userus.NewUserEntry(actorID)
	if err = tx.GetMulti(ctx, []dalrecord.Record{space.Record, actor.Record}); err != nil {
		return nil, err
	}
	if err = validateOrdinarySpace(space.Data); err != nil {
		return nil, err
	}
	if err = validateCurrentRoles(request.SpaceID, space.Data, actor.Data, actorID, requiredRoles); err != nil {
		return nil, err
	}
	return planActivation(ctx, tx, space, request.Capability, actorID, observedAt, actor)
}

// PlanPersonalCapabilityActivationInTransaction is deliberately separate from
// the ordinary-Space role path. It uses only the supplied DAL transaction to
// prove current Personal Space ownership and returns the same transaction-
// bound, single-use mutation plan. It neither writes nor calls another service.
func (a *CapabilityAuthority) PlanPersonalCapabilityActivationInTransaction(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, request contract4spaceus.ReserveCapabilityRequest, observedAt time.Time) (contract4spaceus.PreparedRoleCapabilityActivation, error) {
	actorID, err := authenticatedActorID(ctx)
	if err != nil {
		return nil, err
	}
	if a == nil || tx == nil || observedAt.IsZero() {
		return nil, fmt.Errorf("%w: personal capability activation is unavailable", facade.ErrUnauthorized)
	}
	if err := validateCapabilityRequest(request); err != nil {
		return nil, err
	}
	space, owner, err := readVerifiedPersonalSpaceOwner(ctx, tx, actorID, request.SpaceID)
	if err != nil {
		return nil, err
	}
	return planActivation(ctx, tx, space, request.Capability, actorID, observedAt, owner)
}

// Reserve validates current authority and atomically records both the module
// marker and the command-bound reservation.
func (a *CapabilityAuthority) Reserve(ctx facade.ContextWithUser, request contract4spaceus.ReserveCapabilityRequest) (reservation contract4spaceus.Reservation, err error) {
	return a.reserve(ctx, request, nil, false)
}

// ReserveExistingCapability requires the capability marker to exist at the
// transaction snapshot used to persist the reservation. It never adds the
// marker when it is absent.
func (a *CapabilityAuthority) ReserveExistingCapability(ctx facade.ContextWithUser, request contract4spaceus.ReserveCapabilityRequest) (reservation contract4spaceus.Reservation, err error) {
	return a.reserve(ctx, request, nil, true)
}

// ReserveRoleCapability creates a command-bound capability reservation that
// carries an any-of standard Space-role requirement. Role evidence is private
// and never copied into a public Space record or a browser response.
func (a *CapabilityAuthority) ReserveRoleCapability(ctx facade.ContextWithUser, request contract4spaceus.ReserveRoleCapabilityRequest) (reservation contract4spaceus.Reservation, err error) {
	requiredRoles, err := normalizedRequiredRoles(request.RequiredRoles)
	if err != nil {
		return reservation, err
	}
	return a.reserve(ctx, request.ReserveCapabilityRequest, requiredRoles, false)
}

// ReserveExistingRoleCapability is the role-aware require-existing variant.
func (a *CapabilityAuthority) ReserveExistingRoleCapability(ctx facade.ContextWithUser, request contract4spaceus.ReserveRoleCapabilityRequest) (reservation contract4spaceus.Reservation, err error) {
	requiredRoles, err := normalizedRequiredRoles(request.RequiredRoles)
	if err != nil {
		return reservation, err
	}
	return a.reserve(ctx, request.ReserveCapabilityRequest, requiredRoles, true)
}

func (a *CapabilityAuthority) reserve(ctx facade.ContextWithUser, request contract4spaceus.ReserveCapabilityRequest, requiredRoles []string, requiresExistingCapability bool) (reservation contract4spaceus.Reservation, err error) {
	actorID, err := authenticatedActorID(ctx)
	if err != nil {
		return reservation, err
	}
	if err = validateCapabilityRequest(request); err != nil {
		return reservation, err
	}
	if a == nil || a.now == nil || a.newID == nil {
		return reservation, errors.New("capability authority is not configured")
	}
	ttl := normalizedTTL(request.TTL)
	if ttl < time.Microsecond || ttl > contract4spaceus.MaxReservationTTL || ttl%time.Microsecond != 0 {
		return reservation, fmt.Errorf("reservation TTL must be whole microseconds between 1µs and %s", contract4spaceus.MaxReservationTTL)
	}
	// One observed time is carried through a retryable callback. No caller or
	// external authority contributes time while the transaction is running.
	// Firestore rounds stored timestamps down to microseconds. Issue the same
	// exact value we persist; flooring must never extend the authority window.
	observedAt := a.now().UTC()
	issuedAt := observedAt.Truncate(time.Microsecond)
	newID, err := a.newID() // Entropy is obtained before the retryable callback.
	if err != nil {
		return reservation, fmt.Errorf("create opaque reservation ID: %w", err)
	}
	commandDigest := digest(request.CommandID)
	bindingDigest := reservationBindingDigest(request.SpaceID, actorID, request.Capability, request.Purpose, request.Stage, commandDigest, ttl, requiredRoles, requiresExistingCapability)
	evidenceID, err := a.newID() // Entropy is obtained before the retryable callback.
	if err != nil {
		return reservation, fmt.Errorf("create opaque evidence ID: %w", err)
	}

	err = dal4spaceus.RunSpaceWorkerWithUserContext(ctx, request.SpaceID,
		func(txCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4spaceus.SpaceWorkerParams) error {
			evidence := dbo4spaceus.NewCapabilityReservationEntry(request.SpaceID, commandDigest)
			records := []dalrecord.Record{evidence.Record}
			var actor dbo4userus.UserEntry
			if len(requiredRoles) > 0 {
				actor = dbo4userus.NewUserEntry(actorID)
				records = append(records, actor.Record)
			}
			if err := params.GetRecords(txCtx, tx, records...); err != nil {
				return err
			}
			if err := validateOrdinarySpace(params.Space.Data); err != nil {
				return err
			}
			if err := validateCurrentRoles(request.SpaceID, params.Space.Data, actor.Data, actorID, requiredRoles); err != nil {
				return err
			}
			markerMissing := !slices.Contains(params.Space.Data.Modules, request.Capability)
			if requiresExistingCapability && markerMissing {
				return fmt.Errorf("%w: required space capability is not enabled", facade.ErrUnauthorized)
			}
			// Stored evidence is checked first: a conflicting replay must not
			// cost a read of every member.
			if evidence.Record.Exists() {
				if err := evidence.Data.Validate(); err != nil {
					return fmt.Errorf("stored capability evidence is invalid: %w", err)
				}
				if err := validateEvidenceIntegrity(request.SpaceID, evidence); err != nil {
					return err
				}
				if evidence.Data.BindingDigest != bindingDigest {
					return fmt.Errorf("%w", ErrCapabilityReservationConflict)
				}
			}
			// A new marker changes the space's modules, which every member's
			// brief carries. Members are read here, before the evidence write;
			// the acting user's record, if read above, is reused.
			var briefUpdates []dalrecord.Updates
			if markerMissing {
				planned := withModules(params.Space.Data, append(slices.Clone(params.Space.Data.Modules), request.Capability))
				var syncErr error
				if briefUpdates, syncErr = syncMemberBriefsReusing(txCtx, tx, request.SpaceID, planned, params.Started, actor); syncErr != nil {
					return syncErr
				}
			}
			sourceRevision := params.Space.Data.Version
			if markerMissing {
				sourceRevision++
			}
			if evidence.Record.Exists() {
				if observedAt.Before(evidence.Data.ExpiresAt) {
					reservation = reservationFromDbo(request.SpaceID, *evidence.Data)
				} else {
					evidence.Data.GrantID = newID
					evidence.Data.IssuedAt = issuedAt
					evidence.Data.ExpiresAt = evidence.Data.IssuedAt.Add(ttl)
					evidence.Data.TTLNanoseconds = int64(ttl)
					evidence.Data.SpaceRevision = sourceRevision
					if err := tx.Set(txCtx, evidence.Record); err != nil {
						return fmt.Errorf("renew capability reservation: %w", err)
					}
					reservation = reservationFromDbo(request.SpaceID, *evidence.Data)
				}
			} else {
				evidence.Data.EvidenceID = evidenceID
				evidence.Data.GrantID = newID
				evidence.Data.CommandDigest = commandDigest
				evidence.Data.BindingDigest = bindingDigest
				evidence.Data.Capability = request.Capability
				evidence.Data.Purpose = request.Purpose
				evidence.Data.Stage = request.Stage
				evidence.Data.ActorID = actorID
				evidence.Data.RequiredRoles = append([]string(nil), requiredRoles...)
				evidence.Data.RequiresExistingCapability = requiresExistingCapability
				evidence.Data.IssuedAt = issuedAt
				evidence.Data.ExpiresAt = evidence.Data.IssuedAt.Add(ttl)
				evidence.Data.TTLNanoseconds = int64(ttl)
				evidence.Data.SpaceRevision = sourceRevision
				if err := tx.Insert(txCtx, evidence.Record); err != nil {
					return fmt.Errorf("persist capability reservation: %w", err)
				}
				reservation = reservationFromDbo(request.SpaceID, *evidence.Data)
			}
			if markerMissing {
				params.Space.Data.Modules = append(params.Space.Data.Modules, request.Capability)
				params.SpaceUpdates = append(params.SpaceUpdates, update.ByFieldName("modules", params.Space.Data.Modules))
				params.Space.Record.MarkAsChanged()
				params.RecordUpdates = append(params.RecordUpdates, briefUpdates...)
			}
			return nil
		})
	if err != nil {
		return contract4spaceus.Reservation{}, fmt.Errorf("reserve space capability: %w", err)
	}
	return reservation, nil
}

// ValidateReservation resolves only opaque server-issued IDs. It is intended
// for a trusted adapter wired by the host, never for an HTTP handler.
func (a *CapabilityAuthority) ValidateReservation(ctx context.Context, reservation contract4spaceus.Reservation) (err error) {
	if a == nil || a.now == nil {
		return errors.New("capability authority is not configured")
	}
	// Capture time once before entering DALgo's retryable callback. The same
	// rule is exposed to callers of ValidateReservationInTransaction so expiry
	// cannot vary between a caller-owned transaction's retry attempts.
	observedAt := a.now().UTC()
	// Read the mutable space authority and its private evidence in one
	// serializable DAL transaction. The adapter never receives a mixed snapshot.
	return facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return a.ValidateReservationInTransaction(txCtx, tx, reservation, observedAt)
	})
}

// ValidateReservationInTransaction rechecks a reservation's immutable
// evidence and current Space authority in a transaction opened by a trusted
// extension DAL adapter. The caller must commit its own record only after this
// returns nil, using this same transaction. This method never starts a nested
// transaction and never performs external work.
func (a *CapabilityAuthority) ValidateReservationInTransaction(
	ctx context.Context,
	tx dal.ReadwriteTransaction,
	reservation contract4spaceus.Reservation,
	observedAt time.Time,
) error {
	if a == nil || a.now == nil {
		return errors.New("capability authority is not configured")
	}
	if tx == nil {
		return errors.New("capability reservation transaction is nil")
	}
	if observedAt.IsZero() {
		return fmt.Errorf("%w: validation time is required", ErrCapabilityReservationNotFound)
	}
	observedAt = observedAt.UTC()
	if err := dbo4spaceus.ValidateSpaceID(reservation.SpaceID); err != nil ||
		!isOpaqueReservationID(reservation.ID) || !isOpaqueReservationID(reservation.EvidenceID) || !isOpaqueReservationID(reservation.CommandDigest) {
		return fmt.Errorf("%w: malformed reservation", ErrCapabilityReservationNotFound)
	}
	space := dbo4spaceus.NewSpaceEntry(reservation.SpaceID)
	evidence := dbo4spaceus.NewCapabilityReservationEntry(reservation.SpaceID, reservation.CommandDigest)
	records := []dalrecord.Record{space.Record, evidence.Record}
	actor := dbo4userus.NewUserEntry(reservation.ActorID)
	if err := tx.GetMulti(ctx, records); err != nil || !space.Record.Exists() || !evidence.Record.Exists() {
		return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
	}
	if err := space.Data.Validate(); err != nil {
		return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
	}
	if err := evidence.Data.Validate(); err != nil {
		return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
	}
	if err := validateEvidenceIntegrity(reservation.SpaceID, evidence); err != nil {
		return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
	}
	if len(evidence.Data.RequiredRoles) > 0 {
		if err := tx.Get(ctx, actor.Record); err != nil || !actor.Record.Exists() {
			return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
		}
	}
	if err := validateCurrentReservationAuthority(reservation.SpaceID, space.Data, actor.Data, reservation.ActorID, reservation.Capability, evidence.Data.RequiredRoles); err != nil {
		return err
	}
	expected := reservationFromDbo(reservation.SpaceID, *evidence.Data)
	if expected != reservation {
		return fmt.Errorf("%w", ErrCapabilityReservationNotFound)
	}
	// A caller-owned transaction carries an explicit observed time so retries
	// have deterministic expiry semantics. It must nevertheless be a possible
	// use of this exact grant: accepting a time before issuance would let a
	// trusted-adapter bug resurrect an already-issued reservation by time travel.
	if observedAt.Before(evidence.Data.IssuedAt) {
		return fmt.Errorf("%w: validation time predates reservation issuance", ErrCapabilityReservationNotFound)
	}
	if !observedAt.Before(evidence.Data.ExpiresAt) {
		return fmt.Errorf("%w", ErrCapabilityReservationExpired)
	}
	return nil
}

func reservationFromDbo(spaceID coretypes.SpaceID, entry dbo4spaceus.CapabilityReservationDbo) contract4spaceus.Reservation {
	return contract4spaceus.Reservation{ID: entry.GrantID, EvidenceID: entry.EvidenceID, CommandDigest: entry.CommandDigest, SpaceID: spaceID, ActorID: entry.ActorID, Capability: entry.Capability, Purpose: entry.Purpose, Stage: entry.Stage, IssuedAt: entry.IssuedAt, ExpiresAt: entry.ExpiresAt, TTL: time.Duration(entry.TTLNanoseconds), SpaceRevision: entry.SpaceRevision}
}

func reservationBindingDigest(spaceID coretypes.SpaceID, actorID, capability, purpose, stage, commandDigest string, ttl time.Duration, requiredRoles []string, requiresExistingCapability bool) string {
	parts := []string{string(spaceID), actorID, capability, purpose, stage, commandDigest, strconv.FormatInt(int64(ttl), 10)}
	// Preserve the legacy digest for existing membership-only reservation evidence.
	// Role-aware reservations carry one extra canonical role-set component.
	if len(requiredRoles) > 0 {
		parts = append(parts, strings.Join(requiredRoles, ","))
	}
	if requiresExistingCapability {
		parts = append(parts, "require-existing-capability")
	}
	return digest(strings.Join(parts, "\x00"))
}

func validateEvidenceIntegrity(spaceID coretypes.SpaceID, evidence dbo4spaceus.CapabilityReservationEntry) error {
	if evidence.ID != evidence.Data.CommandDigest {
		return errors.New("capability reservation evidence key does not match command digest")
	}
	want := reservationBindingDigest(spaceID, evidence.Data.ActorID, evidence.Data.Capability, evidence.Data.Purpose, evidence.Data.Stage, evidence.Data.CommandDigest, time.Duration(evidence.Data.TTLNanoseconds), evidence.Data.RequiredRoles, evidence.Data.RequiresExistingCapability)
	if evidence.Data.BindingDigest != want {
		return errors.New("capability reservation evidence binding digest is invalid")
	}
	return nil
}

func authenticatedActorID(ctx facade.ContextWithUser) (string, error) {
	if ctx == nil || ctx.User() == nil {
		return "", facade.ErrUnauthenticated
	}
	actorID := strings.TrimSpace(ctx.User().GetUserID())
	if actorID == "" {
		return "", facade.ErrUnauthenticated
	}
	return actorID, nil
}

func validateCapabilityRequest(request contract4spaceus.ReserveCapabilityRequest) error {
	if strings.TrimSpace(string(request.SpaceID)) == "" {
		return errors.New("space ID is required")
	}
	if err := dbo4spaceus.ValidateSpaceID(request.SpaceID); err != nil {
		return fmt.Errorf("invalid space ID: %w", err)
	}
	for _, field := range []struct{ name, value string }{
		{"capability", request.Capability}, {"purpose", request.Purpose}, {"stage", request.Stage}, {"command ID", request.CommandID},
	} {
		if !isSafeAuthorityLabel(field.value) {
			return fmt.Errorf("%s must be 1-64 lowercase letters, digits, '.', '_' or '-'", field.name)
		}
	}
	return nil
}

func validateOrdinarySpace(space *dbo4spaceus.SpaceDbo) error {
	if space == nil {
		return errors.New("space is required")
	}
	if space.Status != dbmodels.StatusActive {
		return fmt.Errorf("%w: target space is not active", facade.ErrUnauthorized)
	}
	if isOrdinarySpaceType(space.Type) {
		return nil
	}
	return fmt.Errorf("%w: target is not an ordinary shared space", facade.ErrUnauthorized)
}

// baseOrdinarySpaceTypes are the shared, member-managed Space types that are
// ordinary regardless of which extensions this process registered. `personal`,
// `system` and `spot` are deliberately absent: the first is one user's own
// space, the second is platform-owned, and the third has no members at all.
var baseOrdinarySpaceTypes = []coretypes.SpaceType{
	coretypes.SpaceTypeFamily,
	coretypes.SpaceTypeGroup,
	coretypes.SpaceTypeCompany,
	coretypes.SpaceTypeSpace,
	coretypes.SpaceTypeClub,
}

// isOrdinarySpaceType reports whether an extension may act on a Space of this
// type.
//
// It is the union of the base types above and every type some extension
// declares it registers, so shipping a product that registers a new kind of
// Space no longer requires editing this file — which is what stranded
// NoticeBoard: it minted `community-center`, and the hard-coded list here (in a
// module NoticeBoard does not own) meant its Spaces could never obtain a
// capability reservation. See sneat-specs decision 0006.
func isOrdinarySpaceType(spaceType coretypes.SpaceType) bool {
	if slices.Contains(baseOrdinarySpaceTypes, spaceType) {
		return true
	}
	return slices.Contains(extension.RegisterableSpaceTypes(), spaceType)
}

func validateCurrentReservationAuthority(spaceID coretypes.SpaceID, space *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo, actorID, capability string, requiredRoles []string) error {
	if err := validateOrdinarySpace(space); err != nil {
		return err
	}
	if !slices.Contains(space.UserIDs, actorID) || !slices.Contains(space.Modules, capability) {
		return fmt.Errorf("%w: current space authority was revoked", facade.ErrUnauthorized)
	}
	return validateCurrentRoles(spaceID, space, actor, actorID, requiredRoles)
}

func validateCurrentRoles(spaceID coretypes.SpaceID, space *dbo4spaceus.SpaceDbo, actor *dbo4userus.UserDbo, actorID string, requiredRoles []string) error {
	if len(requiredRoles) == 0 {
		return nil
	}
	if actor == nil || actor.Spaces == nil {
		return fmt.Errorf("%w: current space role authority was revoked", facade.ErrUnauthorized)
	}
	brief := actor.Spaces[string(spaceID)]
	if brief == nil || !slices.Contains(space.UserIDs, actorID) {
		return fmt.Errorf("%w: current space role authority was revoked", facade.ErrUnauthorized)
	}
	for _, role := range requiredRoles {
		if brief.HasRole(role) {
			return nil
		}
	}
	return fmt.Errorf("%w: current space role authority was revoked", facade.ErrUnauthorized)
}

func normalizedRequiredRoles(values []string) ([]string, error) {
	if len(values) == 0 || len(values) > 10 {
		return nil, errors.New("at least one required standard Space role is required")
	}
	roles := append([]string(nil), values...)
	slices.Sort(roles)
	roles = slices.Compact(roles)
	for _, role := range roles {
		if !isStandardSpaceRole(role) {
			return nil, fmt.Errorf("unknown standard Space role %q", role)
		}
	}
	return roles, nil
}

func isStandardSpaceRole(role string) bool {
	switch role {
	case const4contactus.SpaceMemberRoleMember,
		const4contactus.SpaceMemberRoleExMember,
		const4contactus.SpaceMemberRoleAdult,
		const4contactus.SpaceMemberRoleChild,
		const4contactus.SpaceMemberRoleCreator,
		const4contactus.SpaceMemberRoleOwner,
		const4contactus.SpaceMemberRoleAdmin,
		const4contactus.SpaceMemberRoleContributor,
		const4contactus.SpaceMemberRoleSpectator,
		const4contactus.SpaceMemberRoleExcluded,
		// customerSpaceMemberRole: sneat-co/ext-contactus PR #8 adds
		// const4contactus.SpaceMemberRoleCustomer = "customer" but has not
		// released yet, so go.mod here is deliberately still pinned to the
		// pre-release version (bumping to a pseudo-version breaks CI under
		// strongo/cicd's shallow checkout -- see memory
		// strongo-cicd-pseudoversion-gotcha). Once ext-contactus releases and
		// this module's go.mod bumps, replace this literal with
		// const4contactus.SpaceMemberRoleCustomer.
		customerSpaceMemberRole:
		return true
	default:
		return false
	}
}

func normalizedTTL(ttl time.Duration) time.Duration {
	if ttl == 0 {
		return 2 * time.Minute
	}
	return ttl
}

func isSafeAuthorityLabel(v string) bool {
	if len(v) == 0 || len(v) > 64 || strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

var randRead = rand.Read

func newOpaqueReservationID() (string, error) {
	bytes := make([]byte, 32)
	if _, err := randRead(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

func isOpaqueReservationID(v string) bool {
	if len(v) != base64.RawURLEncoding.EncodedLen(32) {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(v)
	return err == nil && len(decoded) == 32
}
