package dbo4invitus

import (
	"fmt"
	"reflect"
	"regexp"
	"time"

	"github.com/strongo/validation"
)

// A room code is the short random ID of an invite to one online room, typed by
// hand or carried by a link (owner, 2026-12-31). It is a product-owned,
// spaceless mass invite without a PIN: the ID itself is the secret. Only
// roomcode4invitus reads and writes it, for the product that owns it. That
// product limits wrong guesses, so every generic read answers as if the invite
// did not exist; anything else would let people guess past the limit.
const (
	// TargetTypeHextlersRoom is an invite to a hosted Hextlers room.
	// TargetIDs = [gameID].
	TargetTypeHextlersRoom = "hextlers_room"
	// RoomCodeTargetIDsCount is the exact number of TargetIDs of a room code.
	RoomCodeTargetIDsCount = 1
	// HextlersProductID is the product that owns TargetTypeHextlersRoom.
	HextlersProductID = "hextlers"
)

// RoomCodeLetters has no vowels, L, 0 or 1, so a code is easy to read and
// spells no word.
const (
	RoomCodeLetters = "23456789BCDFGHJKMNPQRSTVWXYZ"
	RoomCodeLength  = 6
)

// MaxVisibleCodeLength is the limit for every new invite type whose code people
// see or type (owner, 2027-01-01: "relatively short, under 10 for sure"). Such
// a type uses roomcode4invitus.NewCode, never facade4invitus.NewMassInviteID:
// its 35 characters are only for the products that had them before.
const MaxVisibleCodeLength = 9

var roomCodePattern = regexp.MustCompile(fmt.Sprintf(`^[%s]{%d}$`, RoomCodeLetters, RoomCodeLength))

// IsRoomCode reports whether id has the shape of a room code.
func IsRoomCode(id string) bool { return roomCodePattern.MatchString(id) }

// RoomCodeTargetProduct names the product owning a room code target type, or
// "" when targetType is not one.
func RoomCodeTargetProduct(targetType string) string {
	if targetType == TargetTypeHextlersRoom {
		return HextlersProductID
	}
	return ""
}

// validateRoomCode checks what only a room code must satisfy.
func (v InviteDbo) validateRoomCode() error {
	if v.Type != InviteTypeMass || v.Channel != "link" {
		return validation.NewErrBadRecordFieldValue("type", "a room code must be a mass invite with the channel link")
	}
	switch v.Status {
	case InviteStatusPending, InviteStatusRevoked, InviteStatusExpired:
	default:
		return validation.NewErrBadRecordFieldValue("status", "a room code is pending, revoked or expired")
	}
	if len(v.TargetIDs) != RoomCodeTargetIDsCount {
		return validation.NewErrBadRecordFieldValue("targetIDs", "a room code names exactly one room")
	}
	if v.Product != RoomCodeTargetProduct(v.TargetType) {
		return validation.NewErrBadRecordFieldValue("product", "must be the product that owns the room")
	}
	if v.Limit < 1 {
		return validation.NewErrBadRecordFieldValue("limit", "a room code admits a fixed number of players")
	}
	if v.AcceptedCount < 0 || v.AcceptedCount > v.Limit {
		return validation.NewErrBadRecordFieldValue("acceptedCount", "must be between 0 and the limit")
	}
	if !v.Expires.After(v.CreatedAt) {
		return validation.NewErrBadRecordFieldValue("expires", "must be after the creation")
	}
	if v.Revoked.IsZero() == (v.Status == InviteStatusRevoked) {
		return validation.NewErrBadRecordFieldValue("revoked", "is set exactly when the status is revoked")
	}
	if !v.Claimed.IsZero() || !v.Sending.IsZero() || !v.Sent.IsZero() {
		return validation.NewErrBadRecordFieldValue("claimed", "a room code is never sent or claimed")
	}
	v.Claimed, v.Sending, v.Sent = time.Time{}, time.Time{}, time.Time{} // Equal zero times can differ in their zone.
	// The owner approved exactly these fields. Everything else, also a field
	// that somebody adds to InviteDbo later, is refused. So is every name,
	// address and message, and any account but the host's.
	approved := InviteDbo{
		InviteBase: InviteBase{Type: v.Type, Channel: v.Channel,
			From: InviteFrom{InviteContact: InviteContact{UserID: v.FromUserID}}},
		FromUserID: v.FromUserID, Status: v.Status, TargetType: v.TargetType, TargetIDs: v.TargetIDs, Product: v.Product,
		Limit: v.Limit, AcceptedCount: v.AcceptedCount, CreatedAt: v.CreatedAt, Created: v.Created,
		Expires: v.Expires, Revoked: v.Revoked,
	}
	if !reflect.DeepEqual(v, approved) {
		return validation.NewErrBadRecordFieldValue("targetType", "a room code has a field that room codes do not have")
	}
	return nil
}
