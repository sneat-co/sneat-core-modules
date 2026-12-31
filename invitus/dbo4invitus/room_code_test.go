package dbo4invitus

import (
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

func validRoomCode() InviteDbo {
	return InviteDbo{
		InviteBase: InviteBase{Type: InviteTypeMass, Channel: "link", From: InviteFrom{InviteContact: InviteContact{UserID: "host"}}},
		FromUserID: "host", Status: InviteStatusPending, TargetType: TargetTypeHextlersRoom, TargetIDs: []string{"game"},
		Product: HextlersProductID, Limit: 3, AcceptedCount: 1, Expires: time.Unix(1_800_000_000, 0), CreatedAt: time.Unix(1_799_990_000, 0),
		Created: dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "hextlers", RemoteAddr: "room-server"}},
	}
}

func TestRoomCode(t *testing.T) {
	if err := validRoomCode().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"K7M4PX", "222222"} {
		if !IsRoomCode(id) {
			t.Errorf("refused %s", id)
		}
	}
	for _, id := range []string{"", "K7M4P", "K7M4PXX", "k7m4px", "K7M4P0", "K7M4P1", "K7M4PA", "K7M4PL", "K7M4PX\n", "K7M/PX"} {
		if IsRoomCode(id) {
			t.Errorf("accepted %q", id)
		}
	}
	if !IsProductOwnedTargetType(TargetTypeHextlersRoom) || !IsProductClaimedTargetType(TargetTypeHextlersRoom) ||
		RoomCodeTargetProduct(TargetTypeReferral) != "" {
		t.Error("only its product may mint and claim a room code")
	}
	for name, spoil := range map[string]func(*InviteDbo){
		"type":          func(v *InviteDbo) { v.Type, v.To = InviteTypePrivate, &InviteTo{} },
		"pin":           func(v *InviteDbo) { v.Pin = "1234" },
		"two rooms":     func(v *InviteDbo) { v.TargetIDs = []string{"a", "b"} },
		"product":       func(v *InviteDbo) { v.Product = "qnastage" },
		"no limit":      func(v *InviteDbo) { v.Limit = 0 },
		"over limit":    func(v *InviteDbo) { v.AcceptedCount = 4 },
		"no expiry":     func(v *InviteDbo) { v.Expires = time.Time{} },
		"space":         func(v *InviteDbo) { v.SpaceID, v.Roles = "space", []string{"member"} },
		"role":          func(v *InviteDbo) { v.MemberRole = "member" },
		"channel":       func(v *InviteDbo) { v.Channel = "email" },
		"status":        func(v *InviteDbo) { v.Status = InviteStatusAccepted },
		"claim time":    func(v *InviteDbo) { v.Claimed = v.CreatedAt },
		"negative":      func(v *InviteDbo) { v.AcceptedCount = -1 },
		"early expiry":  func(v *InviteDbo) { v.Expires = v.CreatedAt },
		"message":       func(v *InviteDbo) { v.Message = "hi" },
		"address":       func(v *InviteDbo) { v.Address = "somewhere" },
		"host title":    func(v *InviteDbo) { v.From.Title = "Anna" },
		"other host":    func(v *InviteDbo) { v.From.UserID = "other" },
		"gate":          func(v *InviteDbo) { v.Gate = "gate" },
		"inline query":  func(v *InviteDbo) { v.InlineQueryID = "query" },
		"attempts":      func(v *InviteDbo) { v.Attempts = 1 },
		"declined":      func(v *InviteDbo) { v.DeclinedCount = 1 },
		"names someone": func(v *InviteDbo) { v.AcceptedByUserIDs = []string{"guest"} },
		"revoked only":  func(v *InviteDbo) { v.Revoked = time.Unix(1_799_990_001, 0) },
		"status only":   func(v *InviteDbo) { v.Status = InviteStatusRevoked },
	} {
		v := validRoomCode()
		spoil(&v)
		if v.Validate() == nil {
			t.Errorf("accepted a room code with a wrong %s", name)
		}
	}
	v := validRoomCode()
	v.Claimed, v.Sent = time.Time{}.UTC(), time.Time{}.Local() // As a database may return them.
	v.Status, v.Revoked = InviteStatusRevoked, time.Unix(1_799_990_001, 0)
	if err := v.Validate(); err != nil {
		t.Fatal(err)
	}
}
