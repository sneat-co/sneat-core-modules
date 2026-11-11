package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func TestCapabilityAuthority_StoragePrecisionRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name string
		ttl  time.Duration
	}{
		{"default", 0}, {"minimum", time.Microsecond}, {"maximum", contract4spaceus.MaxReservationTTL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const spaceID = coretypes.SpaceID("precision_roundtrip")
			const actorID = "member_1"
			db := sneatcoretesting.NewMemoryDB()
			insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), actorID)
			clock := time.Date(2026, time.October, 6, 12, 0, 0, 123456789, time.UTC)
			issuedNow := clock
			authority := NewCapabilityAuthority()
			authority.now = func() time.Time { return clock }
			request := capabilityRequest(spaceID)
			request.TTL = tc.ttl
			first, err := authority.Reserve(ctx, request)
			require.NoError(t, err)
			// Model the documented Firestore persistence precision. This is a
			// deterministic storage-boundary regression, not a cloud/emulator test.
			roundTripCapabilityTimestamps(t, db, first)
			require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return authority.ValidateReservationInTransaction(txCtx, tx, first, clock)
			}))
			require.Equal(t, issuedNow.Truncate(time.Microsecond), first.IssuedAt)
			require.Equal(t, normalizedTTL(tc.ttl), first.ExpiresAt.Sub(first.IssuedAt))
			require.False(t, first.ExpiresAt.After(issuedNow.Add(normalizedTTL(tc.ttl))), "precision must never extend a grant")
			replay, err := authority.Reserve(ctx, request)
			require.NoError(t, err)
			require.Equal(t, first, replay)
			clock = first.ExpiresAt.Add(-time.Nanosecond)
			require.NoError(t, authority.ValidateReservation(ctx, first))
			clock = first.ExpiresAt
			require.ErrorIs(t, authority.ValidateReservation(ctx, first), ErrCapabilityReservationExpired)
			// Validation retains nanosecond precision instead of rounding an
			// impossible pre-issuance time or a post-expiry time into the grant.
			require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return authority.ValidateReservationInTransaction(txCtx, tx, first, first.IssuedAt.Add(-time.Nanosecond))
			}), ErrCapabilityReservationNotFound)
			clock = first.ExpiresAt.Add(789 * time.Nanosecond)
			renewed, err := authority.Reserve(ctx, request)
			require.NoError(t, err)
			roundTripCapabilityTimestamps(t, db, renewed)
			require.NotEqual(t, first.ID, renewed.ID)
			require.Equal(t, first.EvidenceID, renewed.EvidenceID)
			require.Equal(t, clock.Truncate(time.Microsecond), renewed.IssuedAt)
			require.Equal(t, first.TTL, renewed.ExpiresAt.Sub(renewed.IssuedAt))
			require.NoError(t, authority.ValidateReservation(ctx, renewed))
			require.ErrorIs(t, authority.ValidateReservation(ctx, first), ErrCapabilityReservationNotFound)
		})
	}
}

func TestCapabilityAuthority_RejectsUnsupportedTTLPrecisionBeforeWrites(t *testing.T) {
	for _, ttl := range []time.Duration{-time.Nanosecond, time.Nanosecond, 999 * time.Nanosecond, 1001 * time.Nanosecond, contract4spaceus.MaxReservationTTL + time.Nanosecond} {
		t.Run(ttl.String(), func(t *testing.T) {
			const spaceID = coretypes.SpaceID("precision_refusal")
			db := sneatcoretesting.NewMemoryDB()
			insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, "member_1")
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "member_1")
			authority := NewCapabilityAuthority()
			authority.newID = func() (string, error) {
				t.Fatal("invalid TTL must fail before entropy or transaction writes")
				return "", nil
			}
			request := capabilityRequest(spaceID)
			request.TTL = ttl
			_, err := authority.Reserve(ctx, request)
			require.ErrorContains(t, err, "whole microseconds")
			space := dbo4spaceus.NewSpaceEntry(spaceID)
			require.NoError(t, db.Get(context.Background(), space.Record))
			require.Empty(t, space.Data.Modules)
			evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, digest(request.CommandID))
			require.Error(t, db.Get(context.Background(), evidence.Record))
		})
	}
}

func TestCapabilityAuthority_PersistedPrecisionReplayKeepsStrictLegacyProof(t *testing.T) {
	const spaceID = coretypes.SpaceID("legacy_precision")
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, "member_1")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "member_1")
	clock := time.Date(2026, time.October, 6, 12, 0, 0, 123456000, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	request := capabilityRequest(spaceID)
	first, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	// A pre-fix caller may retain nanoseconds that storage discarded. Never
	// relax equality to accept that cached grant; reacquire persisted evidence.
	cached := first
	cached.IssuedAt = cached.IssuedAt.Add(789 * time.Nanosecond)
	cached.ExpiresAt = cached.ExpiresAt.Add(789 * time.Nanosecond)
	clock = clock.Add(time.Second)
	require.ErrorIs(t, authority.ValidateReservation(ctx, cached), ErrCapabilityReservationNotFound)
	replay, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	require.NoError(t, authority.ValidateReservation(ctx, replay))
	// Legacy nonintegral TTL whose persisted dates lost duration precision
	// remains invalid evidence; no rounding/migration silently grants time.
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, evidence.Key, []update.Update{update.ByFieldName("ttlNanoseconds", int64(first.TTL+time.Nanosecond))})
	}))
	require.ErrorIs(t, authority.ValidateReservation(ctx, first), ErrCapabilityReservationNotFound)
	_, err = authority.Reserve(ctx, request)
	require.ErrorContains(t, err, "expiry does not match its TTL")
}

func roundTripCapabilityTimestamps(t *testing.T, db dal.DB, reservation contract4spaceus.Reservation) {
	t.Helper()
	evidence := dbo4spaceus.NewCapabilityReservationEntry(reservation.SpaceID, reservation.CommandDigest)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, evidence.Key, []update.Update{
			update.ByFieldName("issuedAt", reservation.IssuedAt.Truncate(time.Microsecond)),
			update.ByFieldName("expiresAt", reservation.ExpiresAt.Truncate(time.Microsecond)),
		})
	}))
}

func TestCapabilityAuthority_LegacyFractionalExpiryUsesUnroundedClock(t *testing.T) {
	const spaceID = coretypes.SpaceID("legacy_fractional_expiry")
	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, "member_1")
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "member_1")
	clock := time.Date(2026, time.October, 6, 12, 0, 0, 123456000, time.UTC)
	authority := NewCapabilityAuthority()
	authority.now = func() time.Time { return clock }
	request := capabilityRequest(spaceID)
	first, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	// Legacy storage that retained nanoseconds must still use the true clock
	// for renewal, not a floored clock which could replay an expired grant.
	legacy := first
	legacy.IssuedAt = legacy.IssuedAt.Add(500 * time.Nanosecond)
	legacy.ExpiresAt = legacy.ExpiresAt.Add(500 * time.Nanosecond)
	evidence := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(txCtx, evidence.Key, []update.Update{
			update.ByFieldName("issuedAt", legacy.IssuedAt.Format(time.RFC3339Nano)),
			update.ByFieldName("expiresAt", legacy.ExpiresAt.Format(time.RFC3339Nano)),
		})
	}))
	// Assert actual typed read-back retains the exact nano value BEFORE claiming authorization/expiry/corruption proof
	readBack := dbo4spaceus.NewCapabilityReservationEntry(spaceID, first.CommandDigest)
	require.NoError(t, db.Get(context.Background(), readBack.Record))
	require.True(t, readBack.Data.ExpiresAt.Equal(legacy.ExpiresAt))
	require.Equal(t, legacy.ExpiresAt.Nanosecond(), readBack.Data.ExpiresAt.Nanosecond())

	clock = legacy.ExpiresAt.Add(time.Nanosecond)
	require.ErrorIs(t, authority.ValidateReservation(ctx, legacy), ErrCapabilityReservationExpired)
	renewed, err := authority.Reserve(ctx, request)
	require.NoError(t, err)
	require.NotEqual(t, legacy.ID, renewed.ID)
	require.Equal(t, clock.Truncate(time.Microsecond), renewed.IssuedAt)
	require.NoError(t, authority.ValidateReservation(ctx, renewed))
	require.ErrorIs(t, authority.ValidateReservation(ctx, legacy), ErrCapabilityReservationNotFound)
}
