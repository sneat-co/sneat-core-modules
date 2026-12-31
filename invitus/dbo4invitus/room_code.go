package dbo4invitus

import (
	"regexp"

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

// Without vowels, L, 0 and 1, so a code is easy to read and spells no word.
var roomCodePattern = regexp.MustCompile(`^[2-9BCDFGHJKMNPQRSTVWXYZ]{6}$`)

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
	if v.Type != InviteTypeMass {
		return validation.NewErrBadRecordFieldValue("type", "a room code must be a mass invite")
	}
	if v.Pin != "" {
		return validation.NewErrBadRecordFieldValue("pin", "a room code has no PIN")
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
	if v.AcceptedCount > v.Limit {
		return validation.NewErrBadRecordFieldValue("acceptedCount", "can not exceed the limit")
	}
	if v.Expires.IsZero() {
		return validation.NewErrRecordIsMissingRequiredField("expires")
	}
	if v.SpaceID != "" || len(v.Roles) > 0 || v.MemberRole != "" {
		return validation.NewErrBadRecordFieldValue("spaceID", "a room code is spaceless and grants no Space role")
	}
	if len(v.AcceptedByUserIDs) > 0 || len(v.DeclinedByUserIDs) > 0 || v.ToUserID != "" {
		return validation.NewErrBadRecordFieldValue("acceptedByUserIDs", "a room code names nobody who used it")
	}
	if v.Revoked.IsZero() == (v.Status == InviteStatusRevoked) {
		return validation.NewErrBadRecordFieldValue("revoked", "is set exactly when the status is revoked")
	}
	return nil
}
