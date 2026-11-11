package facade4spaceus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCapabilityAuthority_ReservesAtomicallyAndIdempotently(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	clock := time.Date(2026, time.August, 5, 12, 0, 0, 0, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }

	request := capabilityRequest(spaceID)
	first, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	require.NotEmpty(t, first.ID)
	require.NotEmpty(t, first.EvidenceID)
	require.NotEmpty(t, first.CommandDigest)
	require.Equal(t, actorID, first.ActorID)
	require.Equal(t, request.SpaceID, first.SpaceID)
	require.Equal(t, clock.Add(2*time.Minute), first.ExpiresAt)
	require.NoError(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), first))

	second, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	require.Equal(t, first, second, "identical command retries must return the original reservation")

	stored := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), stored.Record))
	require.Equal(t, []string{"games"}, stored.Data.Modules)
	publicJSON, err := json.Marshal(stored.Data)
	require.NoError(t, err)
	require.NotContains(t, string(publicJSON), first.ID)
	require.NotContains(t, string(publicJSON), first.EvidenceID)
	require.NotContains(t, string(publicJSON), "capabilityReservations")

	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.Get(context.Background(), evidence.Record))
	require.Equal(t, first.EvidenceID, evidence.Data.EvidenceID)
	require.Equal(t, first.ID, evidence.Data.GrantID)
	require.NotContains(t, evidence.Data.CommandDigest, request.CommandID)
	require.False(t, evidence.Data.RequiresExistingCapability)
	evidenceJSON, err := json.Marshal(evidence.Data)
	require.NoError(t, err)
	require.NotContains(t, string(evidenceJSON), "requiresExistingCapability", "legacy evidence must retain its serialized shape")

	for name, mutate := range map[string]func(*contract4spaceus.ReserveCapabilityRequest){
		"capability": func(r *contract4spaceus.ReserveCapabilityRequest) { r.Capability = "other-games" },
		"purpose":    func(r *contract4spaceus.ReserveCapabilityRequest) { r.Purpose = "other-purpose" },
		"stage":      func(r *contract4spaceus.ReserveCapabilityRequest) { r.Stage = "other-stage" },
		"ttl":        func(r *contract4spaceus.ReserveCapabilityRequest) { r.TTL = time.Minute },
	} {
		t.Run("conflict_"+name, func(t *testing.T) {
			conflict := request
			mutate(&conflict)
			_, err = authority.Reserve(ctx, conflict)
			require.ErrorIs(t, err, ErrCapabilityReservationConflict)
		})
	}
	insertCapabilityMember(t, db, spaceID, "member_2")
	otherCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "member_2")
	_, err = authority.Reserve(otherCtx, request)
	require.ErrorIs(t, err, ErrCapabilityReservationConflict)
}

func TestCapabilityAuthority_RejectsNonOrdinaryAndUnauthorizedTargets(t *testing.T) {
	const actorID = "member_1"
	tests := []struct {
		name      string
		spaceType coretypes.SpaceType
		status    dbmodels.Status
		members   []string
		want      error
	}{
		{name: "personal", spaceType: coretypes.SpaceTypePersonal, status: dbmodels.StatusActive, members: []string{actorID}, want: facade.ErrUnauthorized},
		{name: "system", spaceType: coretypes.SpaceTypeSystem, status: dbmodels.StatusActive, members: []string{actorID}, want: facade.ErrUnauthorized},
		{name: "spot", spaceType: coretypes.SpaceTypeSpot, status: dbmodels.StatusActive, members: []string{actorID}, want: facade.ErrUnauthorized},
		{name: "archived", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusArchived, members: []string{actorID}, want: facade.ErrUnauthorized},
		{name: "deleted", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusDeleted, members: []string{actorID}, want: facade.ErrUnauthorized},
		{name: "non_member", spaceType: coretypes.SpaceTypeGroup, status: dbmodels.StatusActive, members: []string{"other"}, want: facade.ErrUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			spaceID := coretypes.SpaceID("space_" + tt.name)
			insertCapabilitySpace(t, db, spaceID, tt.spaceType, tt.status, tt.members...)
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			_, err := NewCapabilityAuthority().Reserve(ctx, capabilityRequest(spaceID))
			require.ErrorIs(t, err, tt.want)
		})
	}
}

func TestCapabilityAuthority_FailsClosedForExpiredOrForgedReservation(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	clock := time.Date(2026, time.August, 5, 12, 0, 0, 0, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	reservation, err := authority.Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err)

	forged := reservation
	forged.Stage = "forged"
	require.ErrorIs(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), forged), ErrCapabilityReservationNotFound)

	clock = reservation.ExpiresAt
	require.ErrorIs(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation), ErrCapabilityReservationExpired)

	// A retry after a process restart renews the grant for the same immutable
	// command receipt; it does not lose the conflict history or the marker.
	restarted := NewCapabilityAuthority()
	restarted.now = func() time.Time { return clock }
	changedTTL := capabilityRequest(spaceID)
	changedTTL.TTL = time.Minute
	_, err = restarted.Reserve(ctx, changedTTL)
	require.ErrorIs(t, err, ErrCapabilityReservationConflict)
	renewed, err := restarted.Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err)
	require.NotEqual(t, reservation.ID, renewed.ID)
	require.Equal(t, reservation.EvidenceID, renewed.EvidenceID)
	require.Equal(t, reservation.CommandDigest, renewed.CommandDigest)
	require.NoError(t, restarted.ValidateReservation(facade.WithSneatDB(context.Background(), db), renewed))
}

func TestCapabilityAuthority_FailsClosedForCorruptEvidence(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_4")
		actorID = "member_1"
	)
	tests := []struct {
		name   string
		update func(reservation contract4spaceus.Reservation) update.Update
	}{
		{name: "binding_digest", update: func(contract4spaceus.Reservation) update.Update {
			return update.ByFieldName("bindingDigest", "corrupt")
		}},
		{name: "command_digest", update: func(contract4spaceus.Reservation) update.Update {
			return update.ByFieldName("commandDigest", digest("other-command"))
		}},
		{name: "ttl", update: func(contract4spaceus.Reservation) update.Update {
			return update.ByFieldName("ttlNanoseconds", int64(0))
		}},
		{name: "expiry", update: func(reservation contract4spaceus.Reservation) update.Update {
			return update.ByFieldName("expiresAt", reservation.ExpiresAt.Add(time.Nanosecond).Format(time.RFC3339Nano))
		}},
		{name: "expiry_storage_quantum", update: func(reservation contract4spaceus.Reservation) update.Update {
			return update.ByFieldName("expiresAt", reservation.ExpiresAt.Add(time.Microsecond))
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			authority := NewCapabilityAuthority()
			reservation, err := authority.Reserve(ctx, capabilityRequest(spaceID))
			require.NoError(t, err)
			evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, reservation.CommandDigest)
			require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(ctx, evidence.Key, []update.Update{tt.update(reservation)})
			}))
			if strings.HasPrefix(tt.name, "expiry") {
				// Assert actual typed read-back retains corrupted evidence value before asserting refusal
				readBack := dbo4spaceus.NewCapabilityReservationEntry(spaceID, reservation.CommandDigest)
				require.NoError(t, db.Get(context.Background(), readBack.Record))
				require.False(t, readBack.Data.ExpiresAt.Equal(reservation.ExpiresAt))
			}

			require.ErrorIs(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation), ErrCapabilityReservationNotFound)
		})
	}
}

func TestCapabilityAuthority_ValidationFailsWhenCurrentAuthorityIsRevoked(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_2")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	authority := NewCapabilityAuthority()
	reservation, err := authority.Reserve(ctx, capabilityRequest(spaceID))
	require.NoError(t, err)

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{
			update.ByFieldName("userIDs", []string{}),
		})
	}))
	require.ErrorIs(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation), facade.ErrUnauthorized)
}

func TestCapabilityAuthority_ValidateReservationInTransaction_CommitsWithCallerRecord(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_tx_1")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	clock := time.Date(2026, time.August, 5, 12, 0, 0, 0, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	reservation, err := authority.Reserve(
		facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID),
		capabilityRequest(spaceID),
	)
	require.NoError(t, err)

	// This represents an extension-owned MatchUps bootstrap record. Core's
	// validator receives only DAL's transaction, never that record's DBO.
	callerRecord := dalrecord.NewRecordWithData(
		dalrecord.NewKeyWithID("extensionBootstrap", "bootstrap_1"),
		&transactionValidationCallerRecord{State: "committed"},
	)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := authority.ValidateReservationInTransaction(txCtx, tx, reservation, clock); err != nil {
			return err
		}
		return tx.Insert(txCtx, callerRecord)
	}))

	stored := dalrecord.NewRecordWithData(callerRecord.Key(), new(transactionValidationCallerRecord))
	require.NoError(t, db.Get(context.Background(), stored))
	require.Equal(t, "committed", stored.Data().(*transactionValidationCallerRecord).State)
}

func TestCapabilityAuthority_ValidateReservationInTransaction_FailsClosed(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_tx_2")
		actorID = "member_1"
	)
	clock := time.Date(2026, time.August, 5, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		mutate    func(t *testing.T, db dal.DB, reservation contract4spaceus.Reservation)
		modify    func(reservation *contract4spaceus.Reservation)
		observed  func(reservation contract4spaceus.Reservation) time.Time
		wantError error
	}{
		{
			name: "revoked_member",
			mutate: func(t *testing.T, db dal.DB, _ contract4spaceus.Reservation) {
				t.Helper()
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("userIDs", []string{})})
				}))
			},
			wantError: facade.ErrUnauthorized,
		},
		{
			name: "revoked_capability",
			mutate: func(t *testing.T, db dal.DB, _ contract4spaceus.Reservation) {
				t.Helper()
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("modules", []string{})})
				}))
			},
			wantError: facade.ErrUnauthorized,
		},
		{
			name:      "forged_binding",
			modify:    func(reservation *contract4spaceus.Reservation) { reservation.Stage = "forged" },
			wantError: ErrCapabilityReservationNotFound,
		},
		{
			name: "corrupt_evidence",
			mutate: func(t *testing.T, db dal.DB, reservation contract4spaceus.Reservation) {
				t.Helper()
				evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, reservation.CommandDigest)
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Update(ctx, evidence.Key, []update.Update{update.ByFieldName("bindingDigest", "corrupt")})
				}))
			},
			wantError: ErrCapabilityReservationNotFound,
		},
		{
			name: "observed_before_issue",
			observed: func(reservation contract4spaceus.Reservation) time.Time {
				return reservation.IssuedAt.Add(-time.Nanosecond)
			},
			wantError: ErrCapabilityReservationNotFound,
		},
		{
			name:      "expired",
			observed:  func(reservation contract4spaceus.Reservation) time.Time { return reservation.ExpiresAt },
			wantError: ErrCapabilityReservationExpired,
		},
		{
			name:      "missing_observed_time",
			observed:  func(contract4spaceus.Reservation) time.Time { return time.Time{} },
			wantError: ErrCapabilityReservationNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
			authority := NewCapabilityAuthority()
			authority.now = func() time.Time { return clock }
			reservation, err := authority.Reserve(
				facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID),
				capabilityRequest(spaceID),
			)
			require.NoError(t, err)
			if tt.mutate != nil {
				tt.mutate(t, db, reservation)
			}
			if tt.modify != nil {
				tt.modify(&reservation)
			}
			observedAt := clock
			if tt.observed != nil {
				observedAt = tt.observed(reservation)
			}
			err = db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return authority.ValidateReservationInTransaction(txCtx, tx, reservation, observedAt)
			})
			require.ErrorIs(t, err, tt.wantError)
		})
	}
}

type transactionValidationCallerRecord struct {
	State string `json:"state" firestore:"state"`
}

func TestCapabilityAuthority_ConcurrentValidationAndRevocationSeesOneSnapshot(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_3")
		actorID = "member_1"
	)
	for i := 0; i < 20; i++ {
		db := sneatcoretesting.NewMemoryDB()
		insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
		authority := NewCapabilityAuthority()
		reservation, err := authority.Reserve(ctx, capabilityRequest(spaceID))
		require.NoError(t, err)

		start := make(chan struct{})
		validated := make(chan error, 1)
		revoked := make(chan error, 1)
		go func() {
			<-start
			validated <- authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation)
		}()
		go func() {
			<-start
			revoked <- db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(txCtx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("userIDs", []string{})})
			})
		}()
		close(start)
		require.NoError(t, <-revoked)
		if err := <-validated; err != nil {
			require.ErrorIs(t, err, facade.ErrUnauthorized)
		}
	}
}

func TestCapabilityAuthority_RequiresAuthenticatedActor(t *testing.T) {
	request := capabilityRequest("group_1")
	_, err := NewCapabilityAuthority().Reserve(facade.NewContextWithUser(context.Background(), nil), request)
	require.True(t, errors.Is(err, facade.ErrUnauthenticated))
}

func TestCapabilityAuthority_RejectsInvalidSpaceIDBeforePersistence(t *testing.T) {
	request := capabilityRequest("invalid/space")
	require.NotPanics(t, func() {
		_, err := NewCapabilityAuthority().Reserve(facade.NewContextWithUserID(context.Background(), "member_1"), request)
		require.Error(t, err)
	})
}

func TestCapabilityAuthority_RoleCapabilityRechecksCurrentStandardRole(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("club_roles")
		actorID = "organiser_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	user := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}))

	clock := time.Date(2026, time.August, 6, 15, 0, 0, 0, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	request := contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: capabilityRequest(spaceID),
		RequiredRoles:            []string{const4contactus.SpaceMemberRoleContributor, const4contactus.SpaceMemberRoleOwner},
	}
	reservation, err := authority.ReserveRoleCapability(ctx, request)
	require.NoError(t, err)
	require.NoError(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation))

	// The command binding includes the role set, so retries cannot silently
	// widen the source authority from an owner-only policy to any member role.
	changed := request
	changed.RequiredRoles = []string{const4contactus.SpaceMemberRoleAdmin, const4contactus.SpaceMemberRoleOwner}
	_, err = authority.ReserveRoleCapability(ctx, changed)
	require.ErrorIs(t, err, ErrCapabilityReservationConflict)

	// Changing the user-side role revokes the reservation even though the
	// public Space member list and module marker remain unchanged.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, user.Key, []update.Update{update.ByFieldPath([]string{"spaces", string(spaceID), "roles"}, []string{const4contactus.SpaceMemberRoleMember})})
	}))
	require.ErrorIs(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation), facade.ErrUnauthorized)
}

// TestIsStandardSpaceRoleAcceptsCustomer proves "customer" (the founder's
// 2026-08-19 player-invite role, mirroring the not-yet-released
// const4contactus.SpaceMemberRoleCustomer) is treated as a standard Space
// role wherever role validation runs, alongside the existing standard roles,
// while an arbitrary unknown role is still rejected.
func TestIsStandardSpaceRoleAcceptsCustomer(t *testing.T) {
	require.True(t, isStandardSpaceRole(const4contactus.SpaceMemberRoleMember))
	require.True(t, isStandardSpaceRole(customerSpaceMemberRole))
	require.False(t, isStandardSpaceRole("not-a-standard-role"))
}

// TestNormalizedRequiredRolesAcceptsCustomer proves a capability reservation
// can require the "customer" role without being rejected as an "unknown
// standard Space role".
func TestNormalizedRequiredRolesAcceptsCustomer(t *testing.T) {
	roles, err := normalizedRequiredRoles([]string{customerSpaceMemberRole})
	require.NoError(t, err)
	require.Equal(t, []string{customerSpaceMemberRole}, roles)
}

func TestCapabilityAuthority_RoleCapabilityRejectsMissingOrUnknownRolePolicy(t *testing.T) {
	authority := NewCapabilityAuthority()
	ctx := facade.NewContextWithUserID(context.Background(), "organiser_1")
	for _, roles := range [][]string{nil, {}, {"not-a-standard-role"}} {
		_, err := authority.ReserveRoleCapability(ctx, contract4spaceus.ReserveRoleCapabilityRequest{
			ReserveCapabilityRequest: capabilityRequest("club_roles"), RequiredRoles: roles,
		})
		require.Error(t, err)
	}
}

func TestCapabilityAuthority_ReserveExistingCapabilityRequiresEnabledModuleWithoutWrites(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_existing_missing")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	before := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), before.Record))

	request := capabilityRequest(spaceID)
	authority := NewCapabilityAuthority()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	_, err := authority.ReserveExistingCapability(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	after := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), after.Record))
	require.Equal(t, before.Data, after.Data, "refusal must not mutate the Space")
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, digest(request.CommandID))
	require.Error(t, db.Get(context.Background(), evidence.Record))
	require.False(t, evidence.Record.Exists(), "refusal must not persist evidence")
}

func TestCapabilityAuthority_PlanRoleCapabilityActivationIsAtomicWithOwningWrite(t *testing.T) {
	const spaceID = coretypes.SpaceID("family_atomic_activation")
	const actorID = "owner_atomic"
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeFamily, dbmodels.StatusActive, actorID)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	user := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}))

	authority := NewCapabilityAuthority()
	ctx := facade.NewContextWithUserID(context.Background(), actorID)
	request := contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: capabilityRequest(spaceID),
		RequiredRoles:            []string{const4contactus.SpaceMemberRoleOwner},
	}
	now := time.Date(2026, time.September, 7, 6, 0, 0, 0, time.UTC)

	require.Error(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanRoleCapabilityActivationInTransaction(ctx, tx, request, now)
		require.NoError(t, err)
		require.NoError(t, plan.Apply(txCtx, tx))
		return errors.New("owning domain command rejected")
	}))
	loaded := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), loaded.Record))
	require.NotContains(t, loaded.Data.Modules, request.Capability)

	var wrongTxPlan contract4spaceus.PreparedRoleCapabilityActivation
	require.Error(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		wrongTxPlan, err = authority.PlanRoleCapabilityActivationInTransaction(ctx, tx, request, now)
		require.NoError(t, err)
		return errors.New("retain plan without committing")
	}))
	require.ErrorContains(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return wrongTxPlan.Apply(txCtx, tx)
	}), "transaction that prepared it")

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanRoleCapabilityActivationInTransaction(ctx, tx, request, now)
		if err != nil {
			return err
		}
		return plan.Apply(txCtx, tx)
	}))
	require.NoError(t, db.Get(context.Background(), loaded.Record))
	require.Contains(t, loaded.Data.Modules, request.Capability)

	require.ErrorContains(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanRoleCapabilityActivationInTransaction(ctx, tx, request, now)
		if err != nil {
			return err
		}
		if err = plan.Apply(txCtx, tx); err != nil {
			return err
		}
		return plan.Apply(txCtx, tx)
	}), "already been applied")
}

type nonComparableCapabilityTx struct {
	dal.ReadwriteTransaction
	marker []byte
}

func TestSameCapabilityActivationTransactionRejectsNestedNonComparableAdapters(t *testing.T) {
	tx := nonComparableCapabilityTx{marker: []byte{1}}
	require.NotPanics(t, func() {
		require.False(t, sameCapabilityActivationTransaction(tx, tx))
	})
}

func TestCapabilityAuthority_ReserveExistingCapabilityRejectsNonMember(t *testing.T) {
	const spaceID = coretypes.SpaceID("group_existing_nonmember")
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, "member_1")
	setSpaceModules(t, db, spaceID, "games")
	request := capabilityRequest(spaceID)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "other_user")
	_, err := NewCapabilityAuthority().ReserveExistingCapability(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, digest(request.CommandID))
	require.Error(t, db.Get(context.Background(), evidence.Record))
}

func TestCapabilityAuthority_ReserveExistingCapabilityIsIdempotentAndModeBound(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_existing_enabled")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	setSpaceModules(t, db, spaceID, "games")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	authority := NewCapabilityAuthority()
	request := capabilityRequest(spaceID)

	first, err := authority.ReserveExistingCapability(ctx, request)
	require.NoError(t, err)
	second, err := authority.ReserveExistingCapability(ctx, request)
	require.NoError(t, err)
	require.Equal(t, first, second)
	require.NoError(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), first))

	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.Equal(t, []string{"games"}, space.Data.Modules)
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.Get(context.Background(), evidence.Record))
	require.True(t, evidence.Data.RequiresExistingCapability)

	_, err = authority.Reserve(ctx, request)
	require.ErrorIs(t, err, ErrCapabilityReservationConflict, "a command cannot replay under different module-presence semantics")
}

func TestCapabilityAuthority_ReserveExistingCapabilityDoesNotReenableAfterRevocation(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_existing_revoked")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	setSpaceModules(t, db, spaceID, "games")
	clock := time.Date(2026, time.September, 5, 9, 0, 0, 0, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	request := capabilityRequest(spaceID)
	first, err := authority.ReserveExistingCapability(ctx, request)
	require.NoError(t, err)

	setSpaceModules(t, db, spaceID)
	clock = first.ExpiresAt
	_, err = authority.ReserveExistingCapability(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	require.Empty(t, space.Data.Modules)
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.Get(context.Background(), evidence.Record))
	require.Equal(t, first.ID, evidence.Data.GrantID, "failed retry must not renew evidence")
}

func TestCapabilityAuthority_ReserveExistingRoleCapabilityRequiresCurrentRole(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_existing_role")
		actorID = "member_1"
	)
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
	setSpaceModules(t, db, spaceID, "games")
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	user := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleMember)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, user.Record)
	}))
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
	authority := NewCapabilityAuthority()
	request := contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: capabilityRequest(spaceID),
		RequiredRoles:            []string{const4contactus.SpaceMemberRoleAdmin},
	}
	_, err := authority.ReserveExistingRoleCapability(ctx, request)
	require.ErrorIs(t, err, facade.ErrUnauthorized)

	request.RequiredRoles = []string{const4contactus.SpaceMemberRoleMember}
	reservation, err := authority.ReserveExistingRoleCapability(ctx, request)
	require.NoError(t, err)
	require.NoError(t, authority.ValidateReservation(facade.WithSneatDB(context.Background(), db), reservation))
}

func TestCapabilityAuthority_ConcurrentExistingReservationAndModuleRemovalNeverReenables(t *testing.T) {
	const (
		spaceID = coretypes.SpaceID("group_existing_concurrent")
		actorID = "member_1"
	)
	for i := 0; i < 20; i++ {
		db := sneatcoretesting.NewMemoryDB()
		insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeGroup, dbmodels.StatusActive, actorID)
		setSpaceModules(t, db, spaceID, "games")
		authority := NewCapabilityAuthority()
		ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
		request := capabilityRequest(spaceID)
		request.CommandID = fmt.Sprintf("bootstrap_%d", i)

		start := make(chan struct{})
		reserved := make(chan error, 1)
		removed := make(chan error, 1)
		go func() {
			<-start
			_, err := authority.ReserveExistingCapability(ctx, request)
			reserved <- err
		}()
		go func() {
			<-start
			removed <- db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Update(txCtx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("modules", []string{})})
			})
		}()
		close(start)
		require.NoError(t, <-removed)
		if err := <-reserved; err != nil {
			require.ErrorIs(t, err, facade.ErrUnauthorized)
		}
		space := dbo4spaceus.NewSpaceEntry(spaceID)
		require.NoError(t, db.Get(context.Background(), space.Record))
		require.Empty(t, space.Data.Modules, "reservation must not restore a concurrently removed module")
	}
}

func capabilityRequest(spaceID coretypes.SpaceID) contract4spaceus.ReserveCapabilityRequest {
	return contract4spaceus.ReserveCapabilityRequest{
		SpaceID: spaceID, Capability: "games", Purpose: "reference-bootstrap", Stage: "prepare", CommandID: "bootstrap_1",
	}
}

func insertCapabilitySpace(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, spaceType coretypes.SpaceType, status dbmodels.Status, members ...string) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo(members))
	space.Data.Type = spaceType
	space.Data.Status = status
	space.Data.Title = "Capability space"
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, space.Record)
	}))
}

func insertCapabilityMember(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, memberID string) {
	t.Helper()
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(context.Background(), space.Record))
	space.Data.UserIDs = append(space.Data.UserIDs, memberID)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, space.Key, []update.Update{update.ByFieldName("userIDs", space.Data.UserIDs)})
	}))
}

func setSpaceModules(t *testing.T, db dal.DB, spaceID coretypes.SpaceID, modules ...string) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(ctx, dbo4spaceus.NewSpaceKey(spaceID), []update.Update{update.ByFieldName("modules", modules)})
	}))
}
