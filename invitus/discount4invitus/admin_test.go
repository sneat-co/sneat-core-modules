package discount4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminListDiscounts(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.AdminListDiscounts(e.ctx, "other", 10)
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.AdminListDiscounts(e.ctx, qnastage, 0)
	assert.ErrorIs(t, err, ErrBadAdminLimit)
	_, err = e.svc.AdminListDiscounts(e.ctx, qnastage, MaxAdminListLimit+1)
	assert.ErrorIs(t, err, ErrBadAdminLimit)
	_, err = e.svc.AdminListDiscounts(noDBCtx(), qnastage, 10)
	assert.ErrorIs(t, err, errBoom)

	voucher := e.mintVoucher("u-ann")
	e.now = t0.Add(time.Minute)
	code1 := e.createCode("u-cara", "youtube")
	e.now = t0.Add(2 * time.Minute)
	code2 := e.createCode("u-dan", "x")

	list, err := e.svc.AdminListDiscounts(e.ctx, qnastage, 10)
	require.NoError(t, err)
	ids := make([]string, len(list))
	for i, d := range list {
		ids[i] = d.ID
	}
	assert.Equal(t, []string{code2, code1, voucher}, ids, "newest first across vouchers and codes")
	assert.Equal(t, "u-dan", list[0].Data.FromUserID)

	cut, err := e.svc.AdminListDiscounts(e.ctx, qnastage, 2)
	require.NoError(t, err)
	assert.Len(t, cut, 2, "cut to the limit after the merge")

	e.f.query = errBoom
	_, err = e.svc.AdminListDiscounts(e.ctx, qnastage, 10)
	assert.ErrorIs(t, err, errBoom)
}

func TestAdminCodeClaims(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	_, err := e.svc.AdminCodeClaims(e.ctx, "nope", 10)
	assert.ErrorIs(t, err, ErrDiscountNotFound)
	_, err = e.svc.AdminCodeClaims(e.ctx, code, 0)
	assert.ErrorIs(t, err, ErrBadAdminLimit)
	_, err = e.svc.AdminCodeClaims(noDBCtx(), code, 10)
	assert.ErrorIs(t, err, errBoom)

	_, err = e.reserve("u-bob", code, claimFor(kindCode, code, "u-cara", "u-bob", "ch-bob", t0))
	require.NoError(t, err)
	e.now = t0.Add(time.Minute)
	_, err = e.reserve("u-eve", code, claimFor(kindCode, code, "u-cara", "u-eve", "ch-eve", t0.Add(time.Minute)))
	require.NoError(t, err)

	one, err := e.svc.AdminCodeClaims(e.ctx, code, 1)
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, "u-eve", one[0].PayerUserID, "the limit keeps the newest, not the first IDs")

	claims, err := e.svc.AdminCodeClaims(e.ctx, code, 10)
	require.NoError(t, err)
	require.Len(t, claims, 2)
	assert.Equal(t, "u-eve", claims[0].PayerUserID, "newest reservation first")
	assert.Equal(t, dbo4invitus.DiscountClaimReserved, claims[1].Status)

	e.f.query = errBoom
	_, err = e.svc.AdminCodeClaims(e.ctx, code, 10)
	assert.ErrorIs(t, err, errBoom)
}

func TestRevokeRefusesAnEmptyOwner(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	_, err := e.svc.revoke(e.ctx, qnastage, code, "", false)
	assert.ErrorIs(t, err, ErrNotDiscountOwner)
}

func TestAdminRevokeDiscount(t *testing.T) {
	e := newEnv(t)
	code := e.createCode("u-cara", "youtube")
	_, err := e.svc.AdminRevokeDiscount(e.ctx, "other", code)
	assert.ErrorIs(t, err, ErrUnknownProduct)

	// A code is revoked by the admin even with a live claim.
	_, err = e.reserve("u-bob", code, claimFor(kindCode, code, "u-cara", "u-bob", "ch-bob", t0))
	require.NoError(t, err)
	entry, err := e.svc.AdminRevokeDiscount(e.ctx, qnastage, code)
	require.NoError(t, err)
	assert.Equal(t, dbo4invitus.InviteStatusRevoked, entry.Data.Status)
	assert.Equal(t, dbo4invitus.InviteStatusRevoked, e.invite(code).Status)

	// A voucher held by a live checkout is not.
	voucher := e.mintVoucher("u-ann")
	_, err = e.reserve("u-dan", voucher, claimFor(dbo4invitus.DiscountKindVoucher, voucher, "u-ann", "u-dan", "ch-dan", t0))
	require.NoError(t, err)
	_, err = e.svc.AdminRevokeDiscount(e.ctx, qnastage, voucher)
	assert.ErrorIs(t, err, ErrDiscountInUse)
}

func TestAdminUserDiscount(t *testing.T) {
	e := newEnv(t)
	_, err := e.svc.AdminUserDiscount(e.ctx, "other", "u-bob")
	assert.ErrorIs(t, err, ErrUnknownProduct)
	_, err = e.svc.AdminUserDiscount(e.ctx, qnastage, "")
	assert.ErrorIs(t, err, ErrClaimMismatch)
	_, err = e.svc.AdminUserDiscount(noDBCtx(), qnastage, "u-bob")
	assert.ErrorIs(t, err, errBoom)

	rec, err := e.svc.AdminUserDiscount(e.ctx, qnastage, "u-bob")
	require.NoError(t, err)
	assert.Nil(t, rec.DiscountClaim, "no record reads as zero")

	code := e.createCode("u-cara", "youtube")
	_, err = e.reserve("u-bob", code, claimFor(kindCode, code, "u-cara", "u-bob", "ch-bob", t0))
	require.NoError(t, err)
	rec, err = e.svc.AdminUserDiscount(e.ctx, qnastage, "u-bob")
	require.NoError(t, err)
	require.NotNil(t, rec.DiscountClaim)
	assert.Equal(t, code, rec.DiscountClaim.CodeID)
}
