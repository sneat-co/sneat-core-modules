package contract4invitus

import "time"

// InviteGiftGrant is the money gift carried by an Invitus invite, passed to
// the installed wallet granter when a user accepts the invite for the first
// time.
type InviteGiftGrant struct {
	UserID      string
	InviteID    string
	Currency    string
	AmountMinor int
	ExpiresAt   *time.Time
}

// IdempotencyKey returns the wallet idempotency key for this invite gift,
// ensuring each person receives a given invite's gift at most once.
func (g InviteGiftGrant) IdempotencyKey() string {
	return "invitus:gift:" + g.InviteID
}
