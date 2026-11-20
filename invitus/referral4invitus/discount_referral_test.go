package referral4invitus

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/stretchr/testify/require"
)

const (
	testVoucherID = "V7K2QX9MPA"
	testCodeID    = "ASK7QX2P"
)

func discountInvite(targetType, owner, second string) dbo4invitus.InviteDbo {
	return dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{Type: dbo4invitus.InviteTypeMass, Channel: "link"},
		Status:     dbo4invitus.InviteStatusPending,
		FromUserID: owner,
		TargetType: targetType,
		TargetIDs:  []string{owner, second},
	}
}

func TestReferralCode_AcceptsDiscountIDs(t *testing.T) {
	for _, code := range []string{testVoucherID, testCodeID} {
		require.NoError(t, ReferralCode{Code: code, At: t0}.Validate())
	}
	require.Error(t, ReferralCode{Code: "ask7qx2p", At: t0}.Validate())
}

func TestFixPoint_DiscountInvitesResolveToTheirOwners(t *testing.T) {
	voucher := discountInvite(dbo4invitus.TargetTypeAskStageVoucher, "u-ann", "2026-11")
	voucher.Expires = t0.Add(time.Hour)
	code := discountInvite(dbo4invitus.TargetTypeAskStageDiscountCode, "u-cara", "youtube")
	reader := &fakeReader{invites: map[string]dbo4invitus.InviteDbo{testVoucherID: voucher, testCodeID: code}}
	store := &fakeStore{}
	ctx := context.Background()
	codes := ReferralCodes{{Code: testVoucherID, At: t0.Add(-time.Minute)}, {Code: testCodeID, Source: "youtube", At: t0}}
	write, err := mustFix(store)(ctx, reader, "askstage", "u-bob", codes, t0)
	require.NoError(t, err)
	require.NotNil(t, write)
	require.NoError(t, write(ctx, nil))
	require.Len(t, store.rec.Candidates, 2)
	require.Equal(t, "u-ann", store.rec.Candidates[0].ReferrerID)
	require.Equal(t, "u-cara", store.rec.Fixed.ReferrerID)
}

func TestValidDiscountReferral_Refusals(t *testing.T) {
	base := func() dbo4invitus.InviteDbo {
		v := discountInvite(dbo4invitus.TargetTypeAskStageVoucher, "u-ann", "2026-11")
		v.Expires = t0.Add(time.Hour)
		return v
	}
	id, ok := validReferral(base(), testKey, testVoucherID, "askstage", "u-bob", t0)
	require.True(t, ok)
	require.Equal(t, "u-ann", id)
	cases := map[string]struct {
		mutate  func(*dbo4invitus.InviteDbo)
		code    string
		product string
		user    string
		now     time.Time
	}{
		"personal":      {mutate: func(v *dbo4invitus.InviteDbo) { v.Type = dbo4invitus.InviteTypePersonal }},
		"other product": {product: "committedme"},
		"one target":    {mutate: func(v *dbo4invitus.InviteDbo) { v.TargetIDs = v.TargetIDs[:1] }},
		"bad code":      {code: InviteID(testKey, "askstage", "u-ann")},
		"empty owner":   {mutate: func(v *dbo4invitus.InviteDbo) { v.TargetIDs[0], v.FromUserID = "", "" }},
		"owner mismatch": {mutate: func(v *dbo4invitus.InviteDbo) {
			v.FromUserID = "u-eve"
		}},
		"own":     {user: "u-ann"},
		"revoked": {mutate: func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked }},
		"expired status": {mutate: func(v *dbo4invitus.InviteDbo) {
			v.Status = dbo4invitus.InviteStatusExpired
		}},
		"past expires":           {now: t0.Add(time.Hour + time.Second)},
		"declined":               {mutate: func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusDeclined }},
		"code-shaped voucher ID": {code: testCodeID},
	}
	for name, c := range cases {
		v := base()
		if c.mutate != nil {
			c.mutate(&v)
		}
		code, product, user, now := testVoucherID, "askstage", "u-bob", t0
		if c.code != "" {
			code = c.code
		}
		if c.product != "" {
			product = c.product
		}
		if c.user != "" {
			user = c.user
		}
		if !c.now.IsZero() {
			now = c.now
		}
		if _, ok := validReferral(v, testKey, code, product, user, now); ok {
			t.Errorf("%s: expected no candidate", name)
		}
	}
	// A used (accepted) voucher still names its inviter as the referrer.
	used := base()
	used.Status, used.AcceptedByUserIDs = dbo4invitus.InviteStatusAccepted, []string{"u-bob"}
	_, ok = validReferral(used, testKey, testVoucherID, "askstage", "u-bob", t0)
	require.True(t, ok)
	_, ok = validReferral(used, testKey, testVoucherID, "askstage", "u-bob", t0.Add(48*time.Hour))
	require.True(t, ok, "a used voucher keeps naming its inviter to its payer after its expiry")
	_, ok = validReferral(used, testKey, testVoucherID, "askstage", "u-dan", t0)
	require.False(t, ok, "a spent gift is not a referral link for anyone else")
	noExpiry := base()
	noExpiry.Expires = time.Time{}
	_, ok = validReferral(noExpiry, testKey, testVoucherID, "askstage", "u-bob", t0)
	require.False(t, ok, "a voucher without an expiry is invalid")
}

func TestFixPoint_KeepsDiscountFields(t *testing.T) {
	at := t0.Add(-time.Hour)
	claim := testDiscountClaim()
	store := &fakeStore{rec: Record{DiscountClaim: &claim, FirstPurchaseAt: &at}}
	ctx := context.Background()
	write, err := mustFix(store)(ctx, readerWith("rA"), "askstage", "creator", ReferralCodes{codeOf("rA", t0)}, t0)
	require.NoError(t, err)
	require.NoError(t, write(ctx, nil))
	require.NotNil(t, store.rec.Fixed)
	require.NotNil(t, store.rec.DiscountClaim, "the fix point must not wipe D3's claim")
	require.True(t, store.rec.FirstPurchaseAt.Equal(at))
}

func TestOwnsCode_DiscountIDsOnlyForDiscountProducts(t *testing.T) {
	cfg := Config{IDKey: testKey, Products: []string{"askstage", "committedme"}}
	c := &Candidate{Code: testCodeID, ReferrerID: "u-cara"}
	require.True(t, cfg.ownsCode("askstage", c))
	require.False(t, cfg.ownsCode("committedme", c))
}

func TestFixedCodeRecording_DiscountCodeCandidate(t *testing.T) {
	ctx := t.Context()
	st := &fakeStore{}
	cfg := config(st)
	eligible := func(context.Context, dal.ReadSession, string, string) (bool, error) { return true, nil }
	capture, err := NewAccountCodes(cfg, eligible)
	require.NoError(t, err)
	fix, err := NewAccountFixPoint(cfg, eligible)
	require.NoError(t, err)
	reader := &fakeReader{invites: map[string]dbo4invitus.InviteDbo{
		testCodeID: discountInvite(dbo4invitus.TargetTypeAskStageDiscountCode, "u-cara", "youtube"),
	}}
	codes := ReferralCodes{{Code: testCodeID, Source: "youtube", At: t0}}
	w, err := capture(ctx, reader, "askstage", "u-bob", codes, t0)
	require.NoError(t, err)
	require.NoError(t, w(ctx, nil))
	w, err = fix(ctx, reader, "askstage", "u-bob", codes, t0.Add(time.Hour))
	require.NoError(t, err)
	require.NoError(t, w(ctx, nil))
	got, _, err := cfg.FixedCodeRecording(ctx, reader, "askstage", "u-bob")
	require.NoError(t, err)
	require.Equal(t, "u-cara", got.ReferrerID)
}

func testDiscountClaim() dbo4invitus.DiscountClaim {
	return dbo4invitus.DiscountClaim{
		Kind: dbo4invitus.DiscountKindCode, CodeID: testCodeID, ReferrerUserID: "u-cara", PayerUserID: "u-bob",
		Channel: dbo4invitus.DiscountChannel{Platform: "youtube", ChannelID: "UCbob"}, SpaceID: "sp1",
		AmountOffMinor: 1000, ListMinor: 2900, PaidMinor: 1900, Units: 1,
		Rail: dbo4invitus.DiscountRailDirect, ChargeRef: "ch1", Status: dbo4invitus.DiscountClaimReserved,
		ReservedAt: t0, ExpiresAt: t0.Add(time.Hour),
	}
}

func TestRecord_Validate_DiscountFields(t *testing.T) {
	at := t0
	claim := testDiscountClaim()
	require.NoError(t, Record{DiscountClaim: &claim, FirstPurchaseAt: &at}.Validate())
	bad := claim
	bad.Units = 0
	require.ErrorContains(t, Record{DiscountClaim: &bad}.Validate(), "discountClaim")
	require.ErrorContains(t, Record{FirstPurchaseAt: &time.Time{}}.Validate(), "firstPurchaseAt")
}

func TestValidDiscountReferral_CodeRefusals(t *testing.T) {
	base := discountInvite(dbo4invitus.TargetTypeAskStageDiscountCode, "u-cara", "youtube")
	_, ok := validReferral(base, testKey, testCodeID, "askstage", "u-bob", t0)
	require.True(t, ok)
	for name, c := range map[string]struct {
		mutate func(*dbo4invitus.InviteDbo)
		code   string
		user   string
	}{
		"revoked":    {mutate: func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusRevoked }},
		"accepted":   {mutate: func(v *dbo4invitus.InviteDbo) { v.Status = dbo4invitus.InviteStatusAccepted }},
		"own":        {user: "u-cara"},
		"voucher ID": {code: testVoucherID},
	} {
		v := base
		v.TargetIDs = slices.Clone(base.TargetIDs)
		if c.mutate != nil {
			c.mutate(&v)
		}
		code, user := testCodeID, "u-bob"
		if c.code != "" {
			code = c.code
		}
		if c.user != "" {
			user = c.user
		}
		if _, ok := validReferral(v, testKey, code, "askstage", user, t0); ok {
			t.Errorf("%s: expected no candidate", name)
		}
	}
}

func TestRecord_FixFromDiscount(t *testing.T) {
	at := t0.Add(time.Hour)
	var empty Record
	require.True(t, empty.FixFromDiscount("u-cara", testCodeID, "youtube", at))
	require.Equal(t, "u-cara", empty.Fixed.ReferrerID)
	require.True(t, empty.FixedAt.Equal(at))
	require.Len(t, empty.Candidates, 1)
	require.NoError(t, empty.Validate())

	fixedNone := Record{FixedAt: t0, Candidates: []Candidate{joinCandidate("rJ", t0.Add(-time.Hour))}}
	require.True(t, fixedNone.FixFromDiscount("u-ann", testVoucherID, DiscountSource, at), "a fix of none is replaced")
	require.Equal(t, "u-ann", fixedNone.Fixed.ReferrerID)
	require.True(t, fixedNone.FixedAt.Equal(at))
	require.Len(t, fixedNone.Candidates, 2)

	withReferrer := Record{FixedAt: t0, Fixed: &Candidate{Kind: CandidateJoin, ReferrerID: "rJ", Source: JoinSource, At: t0}}
	require.False(t, withReferrer.FixFromDiscount("u-ann", testVoucherID, DiscountSource, at), "a real referrer is kept")
	require.Equal(t, "rJ", withReferrer.Fixed.ReferrerID)
	require.Empty(t, withReferrer.Candidates)

	// The fixed discount referral is recognised with its server date.
	st := &fakeStore{rec: empty}
	got, fixedAt, err := config(st).FixedCodeRecording(t.Context(), readerWith(), "askstage", "u-bob")
	require.NoError(t, err)
	require.Equal(t, "u-cara", got.ReferrerID)
	require.True(t, fixedAt.Equal(at))
}
