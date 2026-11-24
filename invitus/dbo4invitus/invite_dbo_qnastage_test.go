package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func qnaStageGuestInvite() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "u-host"}}},
		FromUserID: "u-host",
		Status:     InviteStatusPending,
		Pin:        "abcdefghjk",
		Limit:      1,
		TargetType: TargetTypeQnAStageGuest,
		TargetIDs:  []string{"space1", "show1", "u-host"},
		CreatedAt:  time.Now(),
		Created:    dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "qnastage", RemoteAddr: "server"}},
	}
}

func TestInviteDbo_Validate_QnAStageGuest(t *testing.T) {
	if err := qnaStageGuestInvite().Validate(); err != nil {
		t.Fatalf("valid qnastage_guest invite refused: %v", err)
	}
	cases := map[string]func(*InviteDbo){
		"personal type": func(v *InviteDbo) {
			v.Type, v.ToSpaceContactID, v.Address, v.Channel = InviteTypePersonal, "space1:c1", "a@b.com", "email"
			v.To = &InviteTo{InviteContact: InviteContact{ContactID: "c1", Title: "To", Address: "a@b.com", Channel: "email"}}
		},
		"no limit":         func(v *InviteDbo) { v.Limit = 0 },
		"limit 2":          func(v *InviteDbo) { v.Limit = 2 },
		"two target IDs":   func(v *InviteDbo) { v.TargetIDs = []string{"space1", "u-host"} },
		"four target IDs":  func(v *InviteDbo) { v.TargetIDs = []string{"space1", "show1", "u-host", "x"} },
		"empty target ID":  func(v *InviteDbo) { v.TargetIDs = []string{"space1", "", "u-host"} },
		"padded target ID": func(v *InviteDbo) { v.TargetIDs = []string{" space1", "show1", "u-host"} },
		"inviter mismatch": func(v *InviteDbo) { v.TargetIDs = []string{"space1", "show1", "u-other"} },
		"no pin":           func(v *InviteDbo) { v.Pin = "" },
		"space bound": func(v *InviteDbo) {
			v.SpaceID, v.Roles = "space1", []string{"guest"}
		},
		"space brief": func(v *InviteDbo) { v.Space = &InviteSpace{Type: "family", Title: "S"} },
		"roles":       func(v *InviteDbo) { v.Roles = []string{"contributor"} },
		"member role": func(v *InviteDbo) { v.MemberRole = "member" },
	}
	for name, mutate := range cases {
		v := qnaStageGuestInvite()
		mutate(&v)
		if err := v.Validate(); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
}

func TestIsProductOwnedTargetType_QnAStageGuest(t *testing.T) {
	if !IsProductOwnedTargetType(TargetTypeQnAStageGuest) {
		t.Error("qnastage_guest must be product-owned")
	}
}
