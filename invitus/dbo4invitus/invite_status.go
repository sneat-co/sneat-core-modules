package dbo4invitus

type InviteStatus string

const (
	InviteStatusPending  InviteStatus = "pending"
	InviteStatusSending  InviteStatus = "sending"
	InviteStatusSent     InviteStatus = "sent"
	InviteStatusAccepted InviteStatus = "accepted"
	InviteStatusDeclined InviteStatus = "declined"
	InviteStatusRevoked  InviteStatus = "revoked"
	InviteStatusExpired  InviteStatus = "expired"
)

func IsKnownInviteStatus(s InviteStatus) bool {
	return s == InviteStatusPending ||
		s == InviteStatusSending ||
		s == InviteStatusSent ||
		s == InviteStatusAccepted ||
		s == InviteStatusDeclined ||
		s == InviteStatusRevoked ||
		s == InviteStatusExpired
}

// pendingLikeInviteStatuses are the states in which an invite still presents a
// live grant: it has been created and possibly delivered, but nobody has
// accepted or declined it, and it has not been revoked or expired.
var pendingLikeInviteStatuses = []InviteStatus{
	InviteStatusPending,
	InviteStatusSending,
	InviteStatusSent,
}

// PendingLikeInviteStatuses returns a copy of the pending-like statuses
// (pending, sending, sent). Only invites in one of these states are revoked by
// a Space-wide revoke and block a Space deletion.
func PendingLikeInviteStatuses() []InviteStatus {
	return append([]InviteStatus(nil), pendingLikeInviteStatuses...)
}

// IsPendingLikeInviteStatus reports whether s is pending, sending or sent.
func IsPendingLikeInviteStatus(s InviteStatus) bool {
	for _, pending := range pendingLikeInviteStatuses {
		if s == pending {
			return true
		}
	}
	return false
}
