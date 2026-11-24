package discount4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const qnastage = dbo4invitus.QnAStageProductID

func TestNewService(t *testing.T) {
	_, err := NewService(Config{IDKey: []byte("short")})
	require.Error(t, err)
	s, err := NewService(Config{IDKey: testKey})
	require.NoError(t, err)
	assert.NotNil(t, s.now)
	assert.NotNil(t, s.random)
	assert.NotNil(t, s.store)
	assert.Nil(t, s.enqueue)
	id, err := s.newCodeID()
	require.NoError(t, err)
	assert.True(t, dbo4invitus.IsDiscountCodeID(id), id)
}

func TestVoucherIDAndExpiry(t *testing.T) {
	s, err := NewService(Config{IDKey: testKey})
	require.NoError(t, err)
	a := s.VoucherID(qnastage, "u-ann", "2026-11")
	assert.True(t, dbo4invitus.IsVoucherID(a), a)
	assert.Equal(t, a, s.VoucherID(qnastage, "u-ann", "2026-11"))
	assert.NotEqual(t, a, s.VoucherID(qnastage, "u-ann", "2026-12"))
	assert.NotEqual(t, a, s.VoucherID(qnastage, "u-bob", "2026-11"))
	assert.Equal(t, "2026-11", VoucherMonth(t0))
	assert.Equal(t, time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), VoucherExpires(t0))
	assert.Equal(t, time.Date(2027, 1, 31, 23, 59, 59, 0, time.UTC), VoucherExpires(time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)))
	assert.Equal(t, time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC), VoucherExpires(time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)))
}

func TestMintVoucher(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.MintVoucher(e.user("u-ann"), "other", remote)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.MintVoucher(e.user(""), qnastage, remote)
	assert.ErrorIs(t, err, facade.ErrUnauthenticated)
	_, err = e.svc.MintVoucher(e.user("u-ann"), qnastage, noRemote)
	assert.Error(t, err, "an invalid invite is not written")
	noDB := noDBUser("u-ann")
	_, err = e.svc.MintVoucher(noDB, qnastage, remote)
	assert.Error(t, err)

	entry, err := e.svc.MintVoucher(e.user("u-ann"), qnastage, remote)
	require.NoError(t, err)
	assert.Equal(t, e.svc.VoucherID(qnastage, "u-ann", "2026-11"), entry.ID)
	stored := e.invite(entry.ID)
	assert.Equal(t, dbo4invitus.TargetTypeQnAStageVoucher, stored.TargetType)
	assert.Equal(t, []string{"u-ann", "2026-11"}, stored.TargetIDs)
	assert.Equal(t, 1, stored.Limit)
	assert.Empty(t, stored.Pin)
	assert.Empty(t, stored.SpaceID)
	assert.Equal(t, time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), stored.Expires.UTC())
	assert.Equal(t, dbo4invitus.InviteStatusPending, stored.Status)

	e.now = t0.Add(24 * time.Hour)
	replay, err := e.svc.MintVoucher(e.user("u-ann"), qnastage, remote)
	require.NoError(t, err)
	assert.Equal(t, entry.ID, replay.ID, "same month replays")

	e.now = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	next, err := e.svc.MintVoucher(e.user("u-ann"), qnastage, remote)
	require.NoError(t, err)
	assert.NotEqual(t, entry.ID, next.ID, "a new month has a new voucher")

	// Another record under the expected ID is a conflict.
	e.now = time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	other := e.svc.VoucherID(qnastage, "u-ann", "2027-01")
	code := e.invite(e.createCode("u-ann", "x"))
	e.seed(other, *code)
	_, err = e.svc.MintVoucher(e.user("u-ann"), qnastage, remote)
	assert.ErrorIs(t, err, facade4invitus.ErrReservedInviteConflict)

	e.now = time.Date(2027, 2, 5, 0, 0, 0, 0, time.UTC)
	e.f.get = failOn("invites")
	_, err = e.svc.MintVoucher(e.user("u-ann"), qnastage, remote)
	assert.ErrorIs(t, err, errBoom)
}

func TestCreateDiscountCode(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.CreateDiscountCode(e.user("u-cara"), "other", "youtube", remote)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "You Tube", remote)
	assert.Error(t, err)
	_, err = e.svc.CreateDiscountCode(e.user(""), qnastage, "youtube", remote)
	assert.ErrorIs(t, err, facade.ErrUnauthenticated)
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "youtube", noRemote)
	assert.Error(t, err)
	noDB := noDBUser("u-cara")
	_, err = e.svc.CreateDiscountCode(noDB, qnastage, "youtube", remote)
	assert.Error(t, err)

	id := e.createCode("u-cara", "youtube")
	assert.True(t, dbo4invitus.IsDiscountCodeID(id), id)
	stored := e.invite(id)
	assert.Equal(t, dbo4invitus.TargetTypeQnAStageDiscountCode, stored.TargetType)
	assert.Equal(t, []string{"u-cara", "youtube"}, stored.TargetIDs)
	assert.Zero(t, stored.Limit)

	// A collision retries with a new ID; endless collisions give up.
	first, second := []byte{1, 2, 3, 4, 5}, []byte{6, 7, 8, 9, 10}
	e.svc.random = &seqReader{chunks: [][]byte{first, first, second}}
	a := e.createCode("u-cara", "youtube")
	b := e.createCode("u-cara", "youtube")
	assert.NotEqual(t, a, b)
	e.svc.random = &seqReader{chunks: [][]byte{first}}
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "youtube", remote)
	assert.ErrorIs(t, err, ErrCodeIDExhausted)

	e.svc.random = errReader{}
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "youtube", remote)
	assert.ErrorIs(t, err, errBoom)

	e.svc.random = &seqReader{chunks: [][]byte{{11, 12, 13, 14, 15}}}
	e.f.insert = failOn("invites")
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "youtube", remote)
	assert.ErrorIs(t, err, errBoom)
	e.f.get = failOn("invites")
	_, err = e.svc.CreateDiscountCode(e.user("u-cara"), qnastage, "youtube", remote)
	assert.ErrorIs(t, err, errBoom)
}

func TestRevokeDiscount(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	voucher := e.mintVoucher("u-ann")
	_, err := e.svc.RevokeDiscount(e.user("u-cara"), "other", code)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.RevokeDiscount(e.user(""), qnastage, code)
	assert.ErrorIs(t, err, facade.ErrUnauthenticated)
	_, err = e.svc.RevokeDiscount(e.user("u-cara"), qnastage, "mi_nope")
	assert.ErrorIs(t, err, ErrDiscountNotFound)
	noDB := noDBUser("u-cara")
	_, err = e.svc.RevokeDiscount(noDB, qnastage, code)
	assert.Error(t, err)
	_, err = e.svc.RevokeDiscount(e.user("u-cara"), qnastage, "ZZZZZZZZ")
	assert.ErrorIs(t, err, ErrDiscountNotFound)
	guest := *e.invite(code)
	guest.TargetType = dbo4invitus.TargetTypeReferral
	guest.TargetIDs = []string{qnastage, "u-cara"}
	e.seed("QQQQQQQQ", guest)
	_, err = e.svc.RevokeDiscount(e.user("u-cara"), qnastage, "QQQQQQQQ")
	assert.ErrorIs(t, err, ErrWrongTargetType)
	_, err = e.svc.RevokeDiscount(e.user("u-eve"), qnastage, code)
	assert.ErrorIs(t, err, ErrNotDiscountOwner)

	entry, err := e.svc.RevokeDiscount(e.user("u-cara"), qnastage, code)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusRevoked, entry.Data.Status)
	assert.Equal(t, dbo4invitus.InviteStatusRevoked, e.invite(code).Status)
	_, err = e.svc.RevokeDiscount(e.user("u-cara"), qnastage, code)
	assert.NoError(t, err, "revoking again is a no-op")

	// A voucher held by a live checkout, or used, can not be revoked.
	_, err = e.reserve("u-bob", voucher, claimFor(dbo4invitus.DiscountKindVoucher, voucher, "u-ann", "u-bob", "ch1", t0))
	require.NoError(t, err)
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), qnastage, voucher)
	assert.ErrorIs(t, err, ErrDiscountInUse)
	e.now = t0.Add(time.Hour) // the reservation expired
	e.f.set = failOn("invites")
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), qnastage, voucher)
	assert.ErrorIs(t, err, errBoom)
	e.f.set = nil
	used := *e.invite(voucher)
	consumed := *used.DiscountClaim
	consumed.Status, consumed.ConsumedAt = dbo4invitus.DiscountClaimConsumed, &e.now
	used.Status, used.DiscountClaim = dbo4invitus.InviteStatusAccepted, &consumed
	e.seed(voucher, used)
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), qnastage, voucher)
	assert.ErrorIs(t, err, ErrDiscountInUse)

	e.f.get = failOn("invites")
	_, err = e.svc.RevokeDiscount(e.user("u-ann"), qnastage, voucher)
	assert.ErrorIs(t, err, errBoom)
}
