package dbo4invitus

import (
	"strings"
	"time"

	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

// TargetTypeHextlersHostDays identifies a private TEST invitation for a
// single recipient and a fixed Hextlers hosting duration.
const TargetTypeHextlersHostDays = contract4invitus.HextlersHostingInviteTarget

func validateHextlersTimestamp(t time.Time) bool {
	year := t.UTC().Year()
	return !t.IsZero() && year >= 1 && year <= 9999 && t.Nanosecond()%1000 == 0
}

func (v InviteDbo) validateHextlersHosting() error {
	if v.Environment != contract4invitus.HextlersHostingInviteEnvironment {
		return validation.NewErrBadRecordFieldValue("environment", "Hextlers hosting invitations require TEST")
	}
	if v.Type != InviteTypeMass || v.Channel != "email" || v.ComposeOnly || v.To != nil || v.ToAvatar != nil || v.ToSpaceContactID != "" || v.Pin != "" || len(v.TargetIDs) != 0 {
		return validation.NewErrBadRecordFieldValue("type", "requires a private email-bound code")
	}
	if v.FromUserID == "" || strings.TrimSpace(v.FromUserID) != v.FromUserID || v.From != (InviteFrom{InviteContact: InviteContact{UserID: v.FromUserID}}) {
		return validation.NewErrBadRecordFieldValue("fromUserID", "requires the issuing user's ID")
	}
	if v.SpaceID != "" || v.Space != nil || len(v.Roles) != 0 || v.MemberRole != "" || v.Gate != "" {
		return validation.NewErrBadRecordFieldValue("space", "carries no space or roles")
	}
	if v.Gift != nil || v.Product != "" || v.GrantBand != "" || v.DiscountClaim != nil || v.ReservedCount != 0 {
		return validation.NewErrBadRecordFieldValue("gift", "carries no wallet gift or discount")
	}
	if v.Address != strings.TrimSpace(v.Address) {
		return validation.NewErrBadRecordFieldValue("address", "requires a trimmed address")
	}
	if _, err := contract4invitus.NormalizeHextlersHostingInviteAddress(v.Address); err != nil {
		return validation.NewErrBadRecordFieldValue("address", err.Error())
	}
	if v.Limit != 1 || v.AcceptedCount != 0 || v.DeclinedCount != 0 || len(v.AcceptedByUserIDs) != 0 || len(v.DeclinedByUserIDs) != 0 {
		return validation.NewErrBadRecordFieldValue("limit", "requires exactly one claim and no generic claim history")
	}
	if !validateHextlersTimestamp(v.CreatedAt) || !validateHextlersTimestamp(v.Expires) || !v.CreatedAt.Before(v.Expires) {
		return validation.NewErrBadRecordFieldValue("expires", "requires representable issuance and a later expiry")
	}
	const secondsPerDay = 86400
	last := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).Unix()
	if v.GrantUnits < 1 || int64(v.GrantUnits) > (last-v.CreatedAt.Unix())/secondsPerDay {
		return validation.NewErrBadRecordFieldValue("grantUnits", "requires a representable positive whole number of days")
	}
	if v.Created != (dbmodels.CreatedInfo{}) || v.Message != "" || v.MessageID != "" || v.InlineQueryID != "" || v.InlineMessageID != "" || v.Attempts != 0 || !v.Sending.IsZero() {
		return validation.NewErrBadRecordFieldValue("message", "carries no generic delivery metadata")
	}
	if !v.Sent.IsZero() && (!validateHextlersTimestamp(v.Sent) || v.Sent.Before(v.CreatedAt)) {
		return validation.NewErrBadRecordFieldValue("sent", "must be a representable timestamp at or after issuance")
	}
	if err := v.validateHextlersHostingStatus(); err != nil {
		return err
	}
	return v.validateHextlersClaim()
}

func (v InviteDbo) validateHextlersHostingStatus() error {
	if v.Status == InviteStatusAccepted {
		if v.ToUserID == "" || strings.TrimSpace(v.ToUserID) != v.ToUserID || !validateHextlersTimestamp(v.Claimed) || v.Claimed.Before(v.CreatedAt) || !v.Claimed.Before(v.Expires) || !v.Revoked.IsZero() {
			return validation.NewErrBadRecordFieldValue("claimed", "requires one claimant and a timely claim with no revocation")
		}
		return nil
	}
	if v.ToUserID != "" || !v.Claimed.IsZero() {
		return validation.NewErrBadRecordFieldValue("claimed", "unclaimed invitations have no claim metadata")
	}
	if v.Status == InviteStatusRevoked {
		if !validateHextlersTimestamp(v.Revoked) || v.Revoked.Before(v.CreatedAt) {
			return validation.NewErrBadRecordFieldValue("revoked", "requires a representable revocation timestamp at or after issuance")
		}
		return nil
	}
	if !v.Revoked.IsZero() || v.Status == InviteStatusSent && v.Sent.IsZero() || v.Status == InviteStatusPending && !v.Sent.IsZero() {
		return validation.NewErrBadRecordFieldValue("status", "does not match delivery or revocation timestamps")
	}
	switch v.Status {
	case InviteStatusPending, InviteStatusSent:
		return nil
	default:
		return validation.NewErrBadRecordFieldValue("status", "unknown Hextlers hosting invitation status")
	}
}
