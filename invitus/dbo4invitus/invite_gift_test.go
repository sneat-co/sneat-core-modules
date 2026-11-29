package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func giftBaseMassInvite() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{
			Type:    InviteTypeMass,
			Channel: "link",
			From:    InviteFrom{InviteContact: InviteContact{UserID: "u-from"}},
		},
		FromUserID: "u-from",
		Status:     InviteStatusPending,
		Pin:        "1234",
		Limit:      1,
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "server"}},
	}
}

func TestIsProductClaimedTargetType(t *testing.T) {
	for _, tt := range []string{
		TargetTypeReferral,
		TargetTypeQnAStageVoucher,
		TargetTypeQnAStageDiscountCode,
		TargetTypeQnAStageFreeShows,
	} {
		if !IsProductClaimedTargetType(tt) {
			t.Errorf("expected %q to be product-claimed", tt)
		}
	}
	for _, tt := range []string{
		"",
		"tracker",
		"user",
		"commitment",
		TargetTypeCMReferral,
		TargetTypeCMGroup,
		TargetTypeCMVoucher,
		TargetTypeQnAStageGuest,
	} {
		if IsProductClaimedTargetType(tt) {
			t.Errorf("expected %q not to be product-claimed", tt)
		}
	}
}

// AC1: Validate accepts a valid gift on each generic-claimable product-owned mass type.
func TestInviteDbo_Validate_GiftAcceptedOnGenericClaimableProductOwnedMassTypes(t *testing.T) {
	validGifts := []InviteGift{
		{Currency: InviteGiftCurrencyEUR, AmountMinor: 1, ExpiresDays: 0},
		{Currency: InviteGiftCurrencyEUR, AmountMinor: 1500, ExpiresDays: 90},
		{Currency: InviteGiftCurrencyEUR, AmountMinor: MaxInviteGiftAmountMinor, ExpiresDays: MaxInviteGiftExpiresDays},
	}
	types := []struct {
		name   string
		mutate func(*InviteDbo)
	}{
		{
			name: TargetTypeCMReferral,
			mutate: func(v *InviteDbo) {
				v.TargetType = TargetTypeCMReferral
				v.TargetIDs = []string{"u-from"}
			},
		},
		{
			name: TargetTypeCMGroup,
			mutate: func(v *InviteDbo) {
				v.TargetType = TargetTypeCMGroup
				v.TargetIDs = []string{"g1", "u-from"}
			},
		},
		{
			name: TargetTypeCMVoucher,
			mutate: func(v *InviteDbo) {
				v.TargetType = TargetTypeCMVoucher
				v.TargetIDs = []string{"v1", "1"}
				v.Channel = "email"
				v.Address = "ann@example.com"
				v.Limit = 1
			},
		},
		{
			name: TargetTypeQnAStageGuest,
			mutate: func(v *InviteDbo) {
				v.TargetType = TargetTypeQnAStageGuest
				v.TargetIDs = []string{"space1", "show1", "u-from"}
				v.Limit = 1
			},
		},
	}

	for _, tc := range types {
		for _, gift := range validGifts {
			inv := giftBaseMassInvite()
			tc.mutate(&inv)
			g := gift
			inv.Gift = &g
			if err := inv.Validate(); err != nil {
				t.Errorf("%s with gift %+v: unexpected validation error: %v", tc.name, gift, err)
			}
		}
	}
}

// AC1: Validate refuses gifts on disallowed invite/target types and invalid gift fields.
func TestInviteDbo_Validate_GiftRefused(t *testing.T) {
	validGift := func() *InviteGift {
		return &InviteGift{Currency: InviteGiftCurrencyEUR, AmountMinor: 1500, ExpiresDays: 90}
	}

	t.Run("disallowed invite types", func(t *testing.T) {
		for _, inviteType := range []InviteType{InviteTypePersonal, InviteTypePrivate} {
			inv := InviteDbo{
				InviteBase: InviteBase{
					Type:    inviteType,
					Channel: "email",
					From:    InviteFrom{InviteContact: InviteContact{UserID: "u-from"}},
					To:      &InviteTo{InviteContact: InviteContact{ContactID: "c1", Title: "Ann", Address: "a@b.com", Channel: "email"}},
				},
				FromUserID:       "u-from",
				Status:           InviteStatusPending,
				Pin:              "1234",
				SpaceID:          "s1",
				Roles:            []string{"contributor"},
				ToSpaceContactID: "s1:c1",
				Address:          "a@b.com",
				TargetType:       TargetTypeCMVoucher,
				TargetIDs:        []string{"v1", "1"},
				CreatedAt:        time.Now(),
				Created:          dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "server"}},
				Gift:             validGift(),
			}
			if err := inv.Validate(); err == nil {
				t.Errorf("invite type %q with gift: expected refusal", inviteType)
			}
		}
	})

	t.Run("non-product-owned target types", func(t *testing.T) {
		cases := []struct {
			targetType string
			targetIDs  []string
		}{
			{"", nil},
			{"tracker", []string{"t1"}},
			{"user", []string{"u1"}},
			{"commitment", []string{"c1"}},
		}
		for _, tc := range cases {
			inv := giftBaseMassInvite()
			inv.TargetType = tc.targetType
			inv.TargetIDs = tc.targetIDs
			inv.Gift = validGift()
			if err := inv.Validate(); err == nil {
				t.Errorf("non-product-owned targetType %q with gift: expected refusal", tc.targetType)
			}
		}
	})

	t.Run("product-claimed target types", func(t *testing.T) {
		// Referral
		ref := giftBaseMassInvite()
		ref.Pin = ""
		ref.TargetType = TargetTypeReferral
		ref.TargetIDs = []string{"qnastage", "u-from"}
		ref.Gift = validGift()
		if err := ref.Validate(); err == nil {
			t.Error("referral invite with gift: expected refusal")
		}

		// QnAStage voucher (discount)
		voucher := giftBaseMassInvite()
		voucher.Pin = ""
		voucher.Limit = 1
		voucher.Expires = time.Now().Add(24 * time.Hour)
		voucher.TargetType = TargetTypeQnAStageVoucher
		voucher.TargetIDs = []string{"u-from", "2026-11"}
		voucher.Gift = validGift()
		if err := voucher.Validate(); err == nil {
			t.Error("qnastage_voucher invite with gift: expected refusal")
		}

		// QnAStage discount code
		code := giftBaseMassInvite()
		code.Pin = ""
		code.TargetType = TargetTypeQnAStageDiscountCode
		code.TargetIDs = []string{"u-from", "youtube"}
		code.Gift = validGift()
		if err := code.Validate(); err == nil {
			t.Error("qnastage_discount_code invite with gift: expected refusal")
		}

		// QnAStage free shows
		freeShows := giftBaseMassInvite()
		freeShows.Pin = ""
		freeShows.Limit = 1
		freeShows.Expires = time.Now().Add(24 * time.Hour)
		freeShows.GrantUnits = 2
		freeShows.GrantBand = "1"
		freeShows.TargetType = TargetTypeQnAStageFreeShows
		freeShows.TargetIDs = []string{"u-from", "email:ann@example.com"}
		freeShows.Gift = validGift()
		if err := freeShows.Validate(); err == nil {
			t.Error("qnastage_free_shows invite with gift: expected refusal")
		}
	})

	t.Run("invalid gift fields", func(t *testing.T) {
		badGifts := map[string]InviteGift{
			"empty currency":       {Currency: "", AmountMinor: 1500, ExpiresDays: 90},
			"USD currency":         {Currency: "USD", AmountMinor: 1500, ExpiresDays: 90},
			"GBP currency":         {Currency: "GBP", AmountMinor: 1500, ExpiresDays: 90},
			"lowercase eur":        {Currency: "eur", AmountMinor: 1500, ExpiresDays: 90},
			"amount 0":             {Currency: "EUR", AmountMinor: 0, ExpiresDays: 90},
			"amount negative":      {Currency: "EUR", AmountMinor: -1, ExpiresDays: 90},
			"amount above cap":     {Currency: "EUR", AmountMinor: 10001, ExpiresDays: 90},
			"expiresDays negative": {Currency: "EUR", AmountMinor: 1500, ExpiresDays: -1},
			"expiresDays 366":      {Currency: "EUR", AmountMinor: 1500, ExpiresDays: 366},
		}
		for name, gift := range badGifts {
			inv := giftBaseMassInvite()
			inv.TargetType = TargetTypeCMVoucher
			inv.TargetIDs = []string{"v1", "1"}
			inv.Limit = 1
			g := gift
			inv.Gift = &g
			if err := inv.Validate(); err == nil {
				t.Errorf("%s (%+v): expected refusal", name, gift)
			}
		}
	})

	t.Run("unlimited invite", func(t *testing.T) {
		for _, limit := range []int{0, -1} {
			inv := giftBaseMassInvite()
			inv.TargetType = TargetTypeCMGroup
			inv.TargetIDs = []string{"g1", "u-from"}
			inv.Limit = limit
			inv.Gift = validGift()
			if err := inv.Validate(); err == nil {
				t.Errorf("gifted invite with limit %d: expected refusal", limit)
			}
		}
	})
}

func TestGiftTargetProduct(t *testing.T) {
	for targetType, want := range map[string]string{
		TargetTypeCMReferral:           "committedme",
		TargetTypeCMGroup:              "committedme",
		TargetTypeCMVoucher:            "committedme",
		TargetTypeQnAStageGuest:        "qnastage",
		TargetTypeReferral:             "",
		TargetTypeQnAStageVoucher:      "",
		TargetTypeQnAStageDiscountCode: "",
		TargetTypeQnAStageFreeShows:    "",
		"mystery":                      "",
	} {
		if got := GiftTargetProduct(targetType); got != want {
			t.Errorf("GiftTargetProduct(%q) = %q, want %q", targetType, got, want)
		}
	}
}
