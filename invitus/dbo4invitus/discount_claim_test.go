package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var claimT0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func validClaim(kind string) DiscountClaim {
	codeID := "V7K2QX9MPA"
	if kind == DiscountKindCode {
		codeID = "ASK7QX2P"
	}
	return DiscountClaim{
		Kind: kind, CodeID: codeID, ReferrerUserID: "u-ann", PayerUserID: "u-bob",
		Channel: DiscountChannel{Platform: "youtube", ChannelID: "UCbob"}, SpaceID: "sp1",
		AmountOffMinor: 1500, ListMinor: 2900, PaidMinor: 1400, Units: 1,
		Rail: DiscountRailDirect, ChargeRef: "ch1", Status: DiscountClaimReserved,
		ReservedAt: claimT0, ExpiresAt: claimT0.Add(time.Hour),
	}
}

func TestDiscountClaim_Validate(t *testing.T) {
	for _, kind := range []string{DiscountKindVoucher, DiscountKindCode} {
		if err := validClaim(kind).Validate(); err != nil {
			t.Fatalf("valid %s claim refused: %v", kind, err)
		}
	}
	at := claimT0.Add(time.Minute)
	consumed := validClaim(DiscountKindVoucher)
	consumed.Status, consumed.ConsumedAt = DiscountClaimConsumed, &at
	released := validClaim(DiscountKindCode)
	released.Status, released.ReleasedAt, released.Rail = DiscountClaimReleased, &at, DiscountRailHosted
	for name, c := range map[string]DiscountClaim{"consumed": consumed, "released": released} {
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	cases := map[string]func(*DiscountClaim){
		"kind":               func(c *DiscountClaim) { c.Kind = "gift" },
		"no codeID":          func(c *DiscountClaim) { c.CodeID = "" },
		"code ID on voucher": func(c *DiscountClaim) { c.CodeID = "ASK7QX2P" },
		"no referrer":        func(c *DiscountClaim) { c.ReferrerUserID = "" },
		"zero consumedAt": func(c *DiscountClaim) {
			c.Status, c.ConsumedAt = DiscountClaimConsumed, &time.Time{}
		},
		"zero releasedAt": func(c *DiscountClaim) {
			c.Status, c.ReleasedAt = DiscountClaimReleased, &time.Time{}
		},
		"padded chargeRef":  func(c *DiscountClaim) { c.ChargeRef = " ch1" },
		"no channel ID":     func(c *DiscountClaim) { c.Channel.ChannelID = "" },
		"self":              func(c *DiscountClaim) { c.PayerUserID = "u-ann" },
		"zero off":          func(c *DiscountClaim) { c.AmountOffMinor = 0 },
		"zero list":         func(c *DiscountClaim) { c.ListMinor = 0 },
		"off over list":     func(c *DiscountClaim) { c.AmountOffMinor, c.PaidMinor = 2900, 0 },
		"paid mismatch":     func(c *DiscountClaim) { c.PaidMinor = 1500 },
		"no units":          func(c *DiscountClaim) { c.Units = 0 },
		"rail":              func(c *DiscountClaim) { c.Rail = "cash" },
		"no reservedAt":     func(c *DiscountClaim) { c.ReservedAt = time.Time{} },
		"expires early":     func(c *DiscountClaim) { c.ExpiresAt = c.ReservedAt },
		"status":            func(c *DiscountClaim) { c.Status = "used" },
		"reserved consumed": func(c *DiscountClaim) { c.ConsumedAt = &at },
		"consumed no time":  func(c *DiscountClaim) { c.Status = DiscountClaimConsumed },
		"consumed released": func(c *DiscountClaim) {
			c.Status, c.ConsumedAt, c.ReleasedAt = DiscountClaimConsumed, &at, &at
		},
		"released no time": func(c *DiscountClaim) { c.Status = DiscountClaimReleased },
		"released consumed": func(c *DiscountClaim) {
			c.Status, c.ConsumedAt, c.ReleasedAt = DiscountClaimReleased, &at, &at
		},
	}
	for name, mutate := range cases {
		c := validClaim(DiscountKindVoucher)
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
}

func TestInviteDbo_DiscountExpired(t *testing.T) {
	voucher := InviteDbo{TargetType: TargetTypeAskStageVoucher}
	code := InviteDbo{TargetType: TargetTypeAskStageDiscountCode}
	if !voucher.DiscountExpired(claimT0) || code.DiscountExpired(claimT0) {
		t.Error("a zero expiry: voucher expired, code not")
	}
	voucher.Expires = claimT0
	if voucher.DiscountExpired(claimT0) || voucher.DiscountExpired(claimT0.Add(time.Second-time.Nanosecond)) ||
		!voucher.DiscountExpired(claimT0.Add(time.Second)) {
		t.Error("Expires is the last whole usable second; the end is Expires + 1s")
	}
	if !voucher.DiscountEnd().Equal(claimT0.Add(time.Second)) {
		t.Error("DiscountEnd is Expires + 1s")
	}
}

func TestIsDiscountProduct(t *testing.T) {
	if !IsDiscountProduct(AskStageProductID) || IsDiscountProduct("committedme") {
		t.Error("only askstage has discounts")
	}
}

func TestDiscountClaim_IsLive(t *testing.T) {
	var nilClaim *DiscountClaim
	if nilClaim.IsLive(claimT0) {
		t.Error("nil claim is free")
	}
	c := validClaim(DiscountKindCode)
	if !c.IsLive(claimT0) || c.IsLive(c.ExpiresAt) {
		t.Error("reserved claim is live only before expiresAt")
	}
	c.Status = DiscountClaimConsumed
	if !c.IsLive(c.ExpiresAt.Add(time.Hour)) {
		t.Error("consumed claim is always live")
	}
	c.Status = DiscountClaimReleased
	if c.IsLive(claimT0) {
		t.Error("released claim is free")
	}
}

func TestDiscountIDShapes(t *testing.T) {
	if !IsVoucherID("V7K2QX9MPA") || IsVoucherID("V7K2QX9MP1") || IsVoucherID("ABCDEFGH") {
		t.Error("voucher ID shape")
	}
	if !IsDiscountCodeID("ASK7QX2P") || IsDiscountCodeID("ask7qx2p") || IsDiscountCodeID("V7K2QX9MPA") {
		t.Error("code ID shape")
	}
	if !IsDiscountInviteID("ASK7QX2P") || !IsDiscountInviteID("V7K2QX9MPA") || IsDiscountInviteID("mi_x") {
		t.Error("discount ID shape")
	}
	if DiscountTargetProduct(TargetTypeAskStageVoucher) != AskStageProductID ||
		DiscountTargetProduct(TargetTypeAskStageDiscountCode) != AskStageProductID ||
		DiscountTargetProduct(TargetTypeReferral) != "" {
		t.Error("discount target product")
	}
	for _, tt := range []string{TargetTypeAskStageVoucher, TargetTypeAskStageDiscountCode} {
		if !IsProductOwnedTargetType(tt) {
			t.Errorf("%s must be product-owned", tt)
		}
	}
}

func discountInvite(targetType, second string) InviteDbo {
	v := InviteDbo{
		InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "u-ann"}}},
		FromUserID: "u-ann",
		Status:     InviteStatusPending,
		TargetType: targetType,
		TargetIDs:  []string{"u-ann", second},
		CreatedAt:  claimT0,
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "askstage", RemoteAddr: "server"}},
	}
	if targetType == TargetTypeAskStageVoucher {
		v.Limit = 1
		v.Expires = time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	}
	return v
}

func TestInviteDbo_Validate_AskStageVoucher(t *testing.T) {
	valid := discountInvite(TargetTypeAskStageVoucher, "2026-11")
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid voucher refused: %v", err)
	}
	claimed := valid
	c := validClaim(DiscountKindVoucher)
	claimed.DiscountClaim = &c
	if err := claimed.Validate(); err != nil {
		t.Fatalf("claimed voucher refused: %v", err)
	}
	accepted := claimed
	consumedClaim := c
	at := claimT0
	consumedClaim.Status, consumedClaim.ConsumedAt = DiscountClaimConsumed, &at
	accepted.Status, accepted.DiscountClaim = InviteStatusAccepted, &consumedClaim
	if err := accepted.Validate(); err != nil {
		t.Fatalf("accepted voucher refused: %v", err)
	}
	accepted.Status = InviteStatusPending
	if err := accepted.Validate(); err == nil {
		t.Error("a consumed claim on a pending voucher must be refused")
	}
	cases := map[string]func(*InviteDbo){
		"personal": func(v *InviteDbo) {
			v.Type, v.ToSpaceContactID, v.Address, v.Channel = InviteTypePersonal, "space1:c1", "a@b.com", "email"
			v.To = &InviteTo{InviteContact: InviteContact{ContactID: "c1", Title: "To", Address: "a@b.com", Channel: "email"}}
		},
		"pin":                func(v *InviteDbo) { v.Pin = "1234" },
		"accepted unclaimed": func(v *InviteDbo) { v.Status = InviteStatusAccepted },
		"one target":         func(v *InviteDbo) { v.TargetIDs = []string{"u-ann"} },
		"creator mismatch":   func(v *InviteDbo) { v.TargetIDs = []string{"u-eve", "2026-11"} },
		"space":              func(v *InviteDbo) { v.SpaceID, v.Roles = "sp1", []string{"guest"} },
		"role":               func(v *InviteDbo) { v.MemberRole = "member" },
		"bad month":          func(v *InviteDbo) { v.TargetIDs = []string{"u-ann", "2026-13"} },
		"limit 0":            func(v *InviteDbo) { v.Limit = 0 },
		"no expires":         func(v *InviteDbo) { v.Expires = time.Time{} },
		"reserved count":     func(v *InviteDbo) { v.ReservedCount = 1 },
		"negative count":     func(v *InviteDbo) { v.AcceptedCount = -1 },
		"negative reserved":  func(v *InviteDbo) { v.ReservedCount = -1 },
		"claim referrer": func(v *InviteDbo) {
			c := validClaim(DiscountKindVoucher)
			c.ReferrerUserID, c.PayerUserID = "u-eve", "u-bob"
			v.DiscountClaim = &c
		},
		"code claim": func(v *InviteDbo) {
			c := validClaim(DiscountKindCode)
			v.DiscountClaim = &c
		},
		"bad claim": func(v *InviteDbo) {
			c := validClaim(DiscountKindVoucher)
			c.Units = 0
			v.DiscountClaim = &c
		},
	}
	for name, mutate := range cases {
		v := discountInvite(TargetTypeAskStageVoucher, "2026-11")
		mutate(&v)
		if err := v.Validate(); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
}

func TestInviteDbo_Validate_AskStageDiscountCode(t *testing.T) {
	valid := discountInvite(TargetTypeAskStageDiscountCode, "youtube")
	valid.ReservedCount, valid.AcceptedCount = 2, 3
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid code refused: %v", err)
	}
	cases := map[string]func(*InviteDbo){
		"bad source":  func(v *InviteDbo) { v.TargetIDs = []string{"u-ann", "YouTube"} },
		"limit":       func(v *InviteDbo) { v.Limit = 1 },
		"accepted":    func(v *InviteDbo) { v.Status = InviteStatusAccepted },
		"accepted by": func(v *InviteDbo) { v.AcceptedByUserIDs = []string{"u-bob"} },
		"claim": func(v *InviteDbo) {
			c := validClaim(DiscountKindCode)
			v.DiscountClaim = &c
		},
	}
	for name, mutate := range cases {
		v := discountInvite(TargetTypeAskStageDiscountCode, "youtube")
		mutate(&v)
		if err := v.Validate(); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
}

func TestInviteDbo_Validate_DiscountFieldsOnlyOnDiscountInvites(t *testing.T) {
	v := askStageGuestInvite()
	v.ReservedCount = 1
	if err := v.Validate(); err == nil {
		t.Error("reservedCount on a guest invite must be refused")
	}
	v = askStageGuestInvite()
	c := validClaim(DiscountKindVoucher)
	v.DiscountClaim = &c
	if err := v.Validate(); err == nil {
		t.Error("discountClaim on a guest invite must be refused")
	}
}
