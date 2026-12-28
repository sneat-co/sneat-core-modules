package contract4invitus

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

var (
	ErrHextlersClaimDenied    = errors.New("private hosting claim denied")
	ErrHextlersClaimUncertain = errors.New("private hosting claim proof is unresolved")
	ErrHextlersClaimLate      = errors.New("private hosting claim missed its deadline")
	ErrHextlersClaimRange     = errors.New("private hosting claim dates cannot be represented")
)

// HextlersClaimIdentity is supplied only by the trusted product server after
// a fresh verified Firebase observation. The claim port also verifies the
// registered user's current Personal Space in the supplied transaction.
type HextlersClaimIdentity struct {
	UID, Space, VerifiedEmail string
	ObservedAt, IdentityUntil time.Time
}

// HextlersClaimRef identifies exactly one attempt and its original account.
// Derive the opaque lowercase hex digest on the product server.
type HextlersClaimRef struct{ AttemptHash, UID, Space string }

// HextlersClaimWindow freezes the serialized account view used for the
// reservation. A zero horizon is verified absence, not missing evidence.
type HextlersClaimWindow struct{ SnapshotAt, PaidUntil, EarlierUntil time.Time }

// HextlersClaimAttemptHash binds the exact immutable proposal to the account
// fence. The inputs come from the trusted product server and transaction.
// This digest is private. It binds the proposal but does not authorize it.
func HextlersClaimAttemptHash(invite HextlersHostingInviteIssue, id HextlersClaimIdentity, window HextlersClaimWindow) (string, error) {
	email, err := NormalizeHextlersHostingInviteAddress(id.VerifiedEmail)
	if err != nil {
		return "", ErrHextlersClaimDenied
	}
	recipient, err := NormalizeHextlersHostingInviteAddress(invite.Address)
	if err != nil || recipient != email {
		return "", ErrHextlersClaimDenied
	}
	fields := []string{
		"invitus-hosting-claim-v1", HextlersHostingInviteTarget, HextlersHostingInviteEnvironment,
		invite.Code, invite.FromUserID, recipient, strconv.Itoa(invite.Days), id.UID, id.Space,
	}
	for _, at := range []time.Time{invite.CreatedAt, invite.Expires, id.ObservedAt, id.IdentityUntil, window.SnapshotAt, window.PaidUntil, window.EarlierUntil} {
		fields = append(fields, at.UTC().Format(time.RFC3339Nano))
	}
	var input []byte
	for _, field := range fields {
		input = binary.AppendUvarint(input, uint64(len(field)))
		input = append(input, field...)
	}
	digest := sha256.Sum256(input)
	return hex.EncodeToString(digest[:]), nil
}

// HextlersClaimReservation binds the original identity observation and
// serialized account view to the attempt. It grants no coverage.
type HextlersClaimReservation struct {
	HextlersClaimRef
	HextlersClaimWindow
	ObservedAt, IdentityUntil time.Time
}

// HextlersClaimState is private server evidence. CommittedAt is the original
// store mutation time of the reservation. From and Until are present only for
// an accepted receipt or a staged finalization. Expose only authorized dates
// to the claimant, never this entire value or an internal attempt reference.
type HextlersClaimState struct {
	HextlersClaimReservation
	Issuer, InviteRef, Recipient                string
	Days                                        int
	IssuedAt, Expires, CommittedAt, From, Until time.Time
}

func (HextlersClaimState) MarshalJSON() ([]byte, error) { return []byte("{}"), nil }
func (*HextlersClaimState) UnmarshalJSON([]byte) error  { return ErrHextlersClaimDenied }
func (HextlersClaimState) Format(s fmt.State, _ rune)   { _, _ = fmt.Fprint(s, "{private}") }

// HextlersClaimSnapshot reads and populates the specified point record via
// the supplied getter and returns authoritative store update and read times.
// A callback clock or naked caller timestamp cannot provide this evidence.
type HextlersClaimSnapshot func(context.Context, dal.Getter, record.Record) (updatedAt, readAt time.Time, err error)

// HextlersClaimWrite is prepared on one transaction. Run it at most once in
// that transaction after all companion reads and staging. Abort on any error
// and acknowledge only after commit. On retry prepare fresh writes. A nil
// write on Finalize denotes an already accepted receipt (no companion write).
type HextlersClaimWrite func(context.Context) error

// HextlersHostingClaims is private to the trusted product server. Reservation,
// finalization and late release writes must commit with their corresponding
// Gameboard writes. Invoke Inspect/finalization/release only in the internal
// orchestration and use Recover for freshly authenticated receipt access.
type HextlersHostingClaims interface {
	PrepareReservation(context.Context, dal.ReadwriteTransaction, string, HextlersClaimIdentity, string, HextlersClaimWindow) (HextlersClaimWrite, error)
	Recover(context.Context, dal.ReadTransaction, string, HextlersClaimIdentity) (HextlersClaimState, error)
	Inspect(context.Context, dal.ReadTransaction, string, HextlersClaimRef) (HextlersClaimState, error)
	PrepareFinalize(context.Context, dal.ReadwriteTransaction, string, HextlersClaimState) (HextlersClaimState, HextlersClaimWrite, error)
	PrepareRelease(context.Context, dal.ReadwriteTransaction, string, HextlersClaimState) (HextlersClaimWrite, error)
}
