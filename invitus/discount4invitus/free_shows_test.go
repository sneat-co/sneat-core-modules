package discount4invitus

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var annTarget = dbo4invitus.FreeShowsTarget{Kind: dbo4invitus.FreeShowsTargetEmail, Email: "ann@example.com"}

func (e *env) createFreeShows() string {
	e.t.Helper()
	entry, err := e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", annTarget, 3, "2", remote)
	require.NoError(e.t, err)
	return entry.ID
}

func TestCreateFreeShows(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.CreateFreeShows(e.ctx, "other", "u-admin", annTarget, 1, "0", remote)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.CreateFreeShows(e.ctx, qnastage, "", annTarget, 1, "0", remote)
	assert.ErrorIs(t, err, ErrClaimMismatch)
	for _, bad := range []struct {
		target dbo4invitus.FreeShowsTarget
		units  int
		band   string
	}{
		{dbo4invitus.FreeShowsTarget{Kind: "kick", ChannelID: "x"}, 1, "0"},
		{annTarget, 0, "0"},
		{annTarget, 6, "0"},
		{annTarget, 1, "9"},
	} {
		_, err = e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", bad.target, bad.units, bad.band, remote)
		assert.ErrorIs(t, err, ErrBadFreeShows)
	}
	_, err = e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", annTarget, 1, "0", noRemote)
	assert.Error(t, err, "an invalid invite (no client info) is refused before writing")
	_, err = e.svc.CreateFreeShows(noDBCtx(), qnastage, "u-admin", annTarget, 1, "0", remote)
	assert.ErrorIs(t, err, errBoom)

	id := e.createFreeShows()
	assert.True(t, dbo4invitus.IsFreeShowsID(id))
	inv := e.invite(id)
	assert.Equal(t, []string{"u-admin", "email:ann@example.com"}, inv.TargetIDs)
	assert.Equal(t, 3, inv.GrantUnits)
	assert.Equal(t, "2", inv.GrantBand)
	assert.Equal(t, t0.Add(FreeShowsLife), inv.Expires)
}

func TestCreateFreeShows_IDCollisionsAndFailures(t *testing.T) {
	e := newEnv(t)
	same := bytes.Repeat([]byte{1}, 7*(maxCodeIDAttempts+1))
	e.svc.random = bytes.NewReader(same)
	first := e.createFreeShows()
	_, err := e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", annTarget, 1, "0", remote)
	assert.ErrorIs(t, err, ErrCodeIDExhausted, "every attempt draws the taken ID")
	assert.NotEmpty(t, first)

	e.svc.random = errReader{}
	_, err = e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", annTarget, 1, "0", remote)
	assert.Error(t, err)

	e.svc.random = bytes.NewReader(bytes.Repeat([]byte{2}, 7))
	e.f.get = failOn("invites")
	_, err = e.svc.CreateFreeShows(e.ctx, qnastage, "u-admin", annTarget, 1, "0", remote)
	assert.ErrorIs(t, err, errBoom)
}

func TestAdminListFreeShows(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.AdminListFreeShows(e.ctx, "other", 10)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.AdminListFreeShows(e.ctx, qnastage, 0)
	assert.ErrorIs(t, err, ErrBadAdminLimit)
	_, err = e.svc.AdminListFreeShows(noDBCtx(), qnastage, 10)
	assert.ErrorIs(t, err, errBoom)

	a := e.createFreeShows()
	e.now = t0.Add(time.Minute)
	b := e.createFreeShows()
	e.createCode("u-cara", "youtube") // not a free-show code
	list, err := e.svc.AdminListFreeShows(e.ctx, qnastage, 10)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, []string{b, a}, []string{list[0].ID, list[1].ID})

	e.f.query = errBoom
	_, err = e.svc.AdminListFreeShows(e.ctx, qnastage, 10)
	assert.ErrorIs(t, err, errBoom)
}

func (e *env) readFreeShows(id string) (facade4invitus.InviteEntry, error) {
	var entry facade4invitus.InviteEntry
	err := e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		entry, err = e.svc.ReadFreeShowsTx(ctx, tx, id)
		return err
	})
	return entry, err
}

func TestClaimFreeShows(t *testing.T) {
	e := newEnv(t)
	id := e.createFreeShows()
	_, err := e.readFreeShows("nope")
	assert.ErrorIs(t, err, ErrFreeShowsNotFound)
	_, err = e.readFreeShows("ZZZZZZZZZZ")
	assert.ErrorIs(t, err, ErrFreeShowsNotFound)
	e.f.get = failOn("invites")
	_, err = e.readFreeShows(id)
	assert.ErrorIs(t, err, errBoom)
	e.f.get = nil
	voucher := e.mintVoucher("u-ann") // a 10-character ID of another type
	_, err = e.readFreeShows(voucher)
	assert.ErrorIs(t, err, ErrFreeShowsNotFound)

	// Accept in the same transaction as the read.
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry, err := e.svc.ReadFreeShowsTx(ctx, tx, id)
		if err != nil {
			return err
		}
		return e.svc.AcceptFreeShowsTx(ctx, tx, entry, "u-ann", t0)
	}))
	inv := e.invite(id)
	assert.Equal(t, dbo4invitus.InviteStatusAccepted, inv.Status)
	assert.Equal(t, []string{"u-ann"}, inv.AcceptedByUserIDs)
	_, err = e.readFreeShows(id)
	assert.ErrorIs(t, err, ErrFreeShowsClaimed)

	err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return e.svc.AcceptFreeShowsTx(ctx, tx, facade4invitus.InviteEntry{}, "u-ann", t0)
	})
	assert.ErrorIs(t, err, ErrClaimMismatch)
	err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := facade4invitus.NewMassInviteEntryWithDbo(id, e.invite(id))
		return e.svc.AcceptFreeShowsTx(ctx, tx, entry, "", t0)
	})
	assert.ErrorIs(t, err, ErrClaimMismatch)
	err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		inv := e.invite(e.createFreeShows())
		inv.Limit = 0 // invalid: refused before writing
		return e.svc.AcceptFreeShowsTx(ctx, tx, facade4invitus.NewMassInviteEntryWithDbo(id, inv), "u-bob", t0)
	})
	assert.Error(t, err)

	// A claim of a code that is no longer pending is refused, unchanged.
	for status, want := range map[dbo4invitus.InviteStatus]error{
		dbo4invitus.InviteStatusAccepted: ErrFreeShowsClaimed, dbo4invitus.InviteStatusRevoked: ErrFreeShowsClosed,
	} {
		err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			inv := e.invite(id)
			inv.Status = status
			return e.svc.AcceptFreeShowsTx(ctx, tx, facade4invitus.NewMassInviteEntryWithDbo(id, inv), "u-bob", t0)
		})
		assert.ErrorIs(t, err, want, status)
	}
	err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		inv := e.invite(e.createFreeShows())
		return e.svc.AcceptFreeShowsTx(ctx, tx, facade4invitus.NewMassInviteEntryWithDbo(id, inv), "u-bob", inv.Expires)
	})
	assert.ErrorIs(t, err, ErrFreeShowsClosed, "a claim at or after the expiry")
	err = e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return e.svc.AcceptFreeShowsTx(ctx, tx, facade4invitus.InviteEntry{Data: e.invite(id)}, "u-bob", t0)
	})
	assert.ErrorIs(t, err, ErrClaimMismatch, "no record")

	// A stored code that breaks its rules is never claimable nor revocable.
	broken := e.createFreeShows()
	e.seedRaw(broken, func(m map[string]any) { m["targetIDs"] = []any{"u-admin"} })
	_, err = e.readFreeShows(broken)
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrBadFreeShows, "a stored fault is the server's, not a bad request")
	assert.Contains(t, err.Error(), "is invalid")
	assert.Error(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, broken))

	// Expired and revoked codes are closed.
	late := e.createFreeShows()
	e.now = t0.Add(FreeShowsLife)
	_, err = e.readFreeShows(late)
	assert.ErrorIs(t, err, ErrFreeShowsClosed)
}

func TestAdminRevokeFreeShows(t *testing.T) {
	e := newEnv(t)
	id := e.createFreeShows()
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, "other", id), ErrUnknownProduct)
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, "x"), ErrFreeShowsNotFound)
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, "ZZZZZZZZZZ"), ErrFreeShowsNotFound)
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(noDBCtx(), qnastage, id), errBoom)
	e.f.get = failOn("invites")
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, id), errBoom)
	e.f.get = nil
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, e.mintVoucher("u-ann")), ErrFreeShowsNotFound)

	require.NoError(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, id))
	assert.Equal(t, dbo4invitus.InviteStatusRevoked, e.invite(id).Status)
	require.NoError(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, id), "again: a no-op")
	_, err := e.readFreeShows(id)
	assert.ErrorIs(t, err, ErrFreeShowsClosed)

	claimed := e.createFreeShows()
	require.NoError(t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry, err := e.svc.ReadFreeShowsTx(ctx, tx, claimed)
		if err != nil {
			return err
		}
		return e.svc.AcceptFreeShowsTx(ctx, tx, entry, "u-ann", t0)
	}))
	assert.ErrorIs(t, e.svc.AdminRevokeFreeShows(e.ctx, qnastage, claimed), ErrFreeShowsClaimed)
}

// seedRaw rewrites a stored invite with edit applied to its fields, skipping
// the write-time Validate (an invalid stored record).
func (e *env) seedRaw(id string, edit func(map[string]any)) {
	e.t.Helper()
	raw, err := json.Marshal(e.invite(id))
	require.NoError(e.t, err)
	m := map[string]any{}
	require.NoError(e.t, json.Unmarshal(raw, &m))
	edit(m)
	require.NoError(e.t, e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, record.NewRecordWithData(facade4invitus.NewMassInviteEntry(id).Key, m))
	}))
}
