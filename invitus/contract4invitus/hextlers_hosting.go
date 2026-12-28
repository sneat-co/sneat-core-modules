package contract4invitus

import (
	"context"
	"encoding/base64"
	"errors"
	"net/mail"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"golang.org/x/net/idna"
)

const (
	HextlersHostingInviteTarget      = "hextlers_host_days"
	HextlersHostingInviteEnvironment = "test"
	HextlersHostingInviteCodePrefix  = "hi_"
)

var (
	ErrBadHextlersHostingInvite      = errors.New("invalid Hextlers hosting invitation")
	ErrHextlersHostingInviteConflict = errors.New("private hosting invitation already has a different binding")
	ErrHextlersHostingInviteAddress  = errors.New("recipient must be a single bare email address with a DNS domain")
)

// HextlersHostingInviteCode encodes 192 bits of server-generated secret
// entropy. The product can derive it from a server secret and submission key
// to retry the same invitation. Never derive it from public inputs alone.
func HextlersHostingInviteCode(secret [24]byte) string {
	return HextlersHostingInviteCodePrefix + base64.RawURLEncoding.EncodeToString(secret[:])
}

// HextlersHostingInviteIssue is supplied only by the authorized product
// server. It verifies the owner and selects immutable issuance and expiry
// times before calling Issue. Code comes from HextlersHostingInviteCode.
type HextlersHostingInviteIssue struct {
	Code, FromUserID, Address string
	Days                      int
	CreatedAt, Expires        time.Time
}

// HextlersHostingInvite is private to the product server. It is an invitation
// receipt, not authority to dispatch, claim or grant hosting. In particular a
// valid receipt can be expired, revoked or already claimed.
type HextlersHostingInvite struct {
	HextlersHostingInviteIssue
	Sent, Claimed, Revoked time.Time
	ToUserID               string
}

// HextlersHostingInvites is the in-process Invitus contract for the product's
// own DALgo transactions. No HTTP handler should expose Read directly. The
// product is responsible for owner authorization, verified recipient matching,
// deadline and dispatch proof, and any entitlement transition.
type HextlersHostingInvites interface {
	// Issue reads before inserting. A retry of the original immutable binding
	// returns the existing receipt without resetting any lifecycle fields.
	Issue(ctx context.Context, tx dal.ReadwriteTransaction, req HextlersHostingInviteIssue) (HextlersHostingInvite, error)
	// Read reads a private TEST invitation from the caller's session. Missing
	// invitations, wrong purposes and invalid storage fail closed.
	Read(ctx context.Context, getter dal.ReadSession, code string) (HextlersHostingInvite, error)
}

var hostingInviteMailboxDomain = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.BidiRule(),
	idna.VerifyDNSLength(true),
)

// NormalizeHextlersHostingInviteAddress preserves the local part and converts
// only the DNS domain to its case-insensitive IDNA lookup form. The trimmed
// bare input remains the delivery address.
func NormalizeHextlersHostingInviteAddress(input string) (string, error) {
	if len(input) > 254 || strings.ContainsAny(input, "\r\n") {
		return "", ErrHextlersHostingInviteAddress
	}
	input = strings.TrimSpace(input)
	parsed, err := mail.ParseAddress(input)
	if err != nil || parsed.Address != input {
		return "", ErrHextlersHostingInviteAddress
	}
	domainStart := strings.LastIndexByte(input, '@') + 1
	domain, err := hostingInviteMailboxDomain.ToASCII(input[domainStart:])
	if err != nil || strings.HasSuffix(domain, ".") || domainStart+len(domain) > 254 {
		return "", ErrHextlersHostingInviteAddress
	}
	return input[:domainStart] + domain, nil
}
