// specscore: replayable-mass-invites#ac:one-envelope
package facade4invitus

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/validation"
)

var ErrReservedInviteConflict = errors.New("reserved invite binding conflicts")

// ErrInviteCodeTaken means that a short code already belongs to an invite of
// somebody or something else, which stays as it is. It is not
// ErrReservedInviteConflict, where the same invite was asked for with other terms.
var ErrInviteCodeTaken = errors.New("invite code is taken")

// NewMassInviteID returns an unpredictable 192-bit bearer ID. It is too long
// for a new invite type whose code people see, see dbo4invitus.MaxVisibleCodeLength. The caller must
// durably reserve it for one delivery before invoking CreateMassInviteWithID.
// Its 35 URL-safe characters also fit the existing bot callback limit.
func NewMassInviteID() (string, error) { return massInviteID(rand.Reader) }

func massInviteID(entropy io.Reader) (string, error) {
	var random [24]byte
	if _, err := io.ReadFull(entropy, random[:]); err != nil {
		return "", err
	}
	return "mi_" + base64.RawURLEncoding.EncodeToString(random[:]), nil
}

func validReservedMassInviteID(id string) bool {
	if len(id) != 35 || !strings.HasPrefix(id, "mi_") {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(id[3:])
	return err == nil && len(decoded) == 24
}

// CreateMassInviteWithID is an in-process API; the public HTTP request remains
// unchanged. Pass an ID from NewMassInviteID, persisted before the first attempt,
// or a random code of a length that dbo4invitus.CodeRules has for the kind of the
// invite (see NewReservedCode). Never derive a bearer ID from public owner, goal or referee fields
// alone: an ID must be unpredictable to anyone without a server secret (a
// keyed MAC over such fields, as the CommittedMe host adapter uses, is fine).
// An equal replay returns the original envelope even if it is now terminal;
// callers must inspect status and expiry, not treat this as renewed authority.
func CreateMassInviteWithID(ctx facade.ContextWithUser, id string, request CreateMassInviteRequest, remote func() dbmodels.RemoteClientInfo) (CreateInviteResponse, error) {
	service, err := serviceFromContext(ctx)
	if err != nil {
		return CreateInviteResponse{}, err
	}
	return service.CreateMassInviteWithID(ctx, id, request, remote)
}

func (s *Service) CreateMassInviteWithID(ctx facade.ContextWithUser, id string, request CreateMassInviteRequest, remote func() dbmodels.RemoteClientInfo) (CreateInviteResponse, error) {
	if !validReservedMassInviteID(id) && !dbo4invitus.IsShortCodeOf(request.Invite.TargetType, id) {
		return CreateInviteResponse{}, validation.NewErrBadRequestFieldValue("inviteID", "requires a reserved opaque mass invite ID")
	}
	if err := validReservation(request); err != nil {
		return CreateInviteResponse{}, err
	}
	if err := followsThePINRule(request); err != nil {
		return CreateInviteResponse{}, err
	}
	response, err := s.createMassInvite(ctx, request, remote, func(ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest) (CreateInviteResponse, error) {
		return createReservedMassInviteTx(ctx, tx, request, id)
	})
	if err != nil {
		return CreateInviteResponse{}, err
	}
	return response, nil
}

func validReservation(request CreateMassInviteRequest) error {
	if request.Invite.Status != dbo4invitus.InviteStatusPending {
		return validation.NewErrBadRequestFieldValue("invite.status", "new reservations require pending input")
	}
	// Firestore timestamps preserve microseconds. Reject an unrepresentable
	// binding rather than silently changing the agreed expiry on a retry.
	if request.Invite.Expires.Nanosecond()%1000 != 0 {
		return validation.NewErrBadRequestFieldValue("invite.expires", "must be representable at microsecond precision")
	}
	return nil
}

// NewReservedCode returns a random code of this length, or NewMassInviteID for
// dbo4invitus.LongInviteIDLength. The caller stores it before it makes the invite.
func NewReservedCode(length int) (string, error) {
	if length == dbo4invitus.LongInviteIDLength {
		return NewMassInviteID()
	}
	return dbo4invitus.RandomCode(rand.Reader, length)
}

func createReservedMassInviteTx(ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest, id string) (CreateInviteResponse, error) {
	invite := NewMassInviteEntry(id)
	if err := tx.Get(ctx, invite.Record); err == nil {
		if !dbo4invitus.IsLongInviteID(id) && !sameInvitation(*invite.Data, request.Invite) {
			return CreateInviteResponse{}, ErrInviteCodeTaken
		}
		if !sameBinding(*invite.Data, request.Invite) {
			return CreateInviteResponse{}, ErrReservedInviteConflict
		}
		return CreateInviteResponse{Invite: invite}, nil
	} else if !record.IsNotFound(err) {
		return CreateInviteResponse{}, HideCode(err, id)
	}
	invite = NewMassInviteEntryWithDbo(id, &request.Invite)
	if err := tx.Insert(ctx, invite.Record); err != nil {
		return CreateInviteResponse{}, HideCode(err, id)
	}
	return CreateInviteResponse{Invite: invite}, nil
}

func sameBinding(a, b dbo4invitus.InviteDbo) bool {
	return reflect.DeepEqual(massInviteBinding(a), massInviteBinding(b))
}

// Every authority/recipient/target/message field stays in the binding. Only
// generation metadata and lifecycle/delivery counters are excluded. Replays
// never write any of these fields, so status, original PIN and expiry survive.
func massInviteBinding(invite dbo4invitus.InviteDbo) dbo4invitus.InviteDbo {
	invite.Status = ""
	invite.Pin = ""
	invite.CreatedAt = time.Time{}
	invite.Created = dbmodels.CreatedInfo{}
	invite.Claimed, invite.Revoked, invite.Sending, invite.Sent = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	invite.MessageID = ""
	invite.InlineMessageID = ""
	invite.AcceptedByUserIDs, invite.DeclinedByUserIDs = nil, nil
	invite.Attempts, invite.AcceptedCount, invite.DeclinedCount = 0, 0, 0
	invite.Expires = invite.Expires.UTC()
	if len(invite.Roles) == 0 {
		invite.Roles = nil
	}
	if len(invite.TargetIDs) == 0 {
		invite.TargetIDs = nil
	}
	return invite
}
