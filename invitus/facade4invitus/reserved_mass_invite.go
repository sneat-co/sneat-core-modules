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
// unchanged. Only pass an ID from NewMassInviteID, persisted before the first
// attempt. Never derive a bearer ID from public owner, goal or referee fields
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
	if !validReservedMassInviteID(id) {
		return CreateInviteResponse{}, validation.NewErrBadRequestFieldValue("inviteID", "requires a reserved opaque mass invite ID")
	}
	if request.Invite.Status != dbo4invitus.InviteStatusPending {
		return CreateInviteResponse{}, validation.NewErrBadRequestFieldValue("invite.status", "new reservations require pending input")
	}
	// Firestore timestamps preserve microseconds. Reject an unrepresentable
	// binding rather than silently changing the agreed expiry on a retry.
	if request.Invite.Expires.Nanosecond()%1000 != 0 {
		return CreateInviteResponse{}, validation.NewErrBadRequestFieldValue("invite.expires", "must be representable at microsecond precision")
	}
	response, err := s.createMassInvite(ctx, request, remote, id)
	if err != nil {
		return CreateInviteResponse{}, err
	}
	return response, nil
}

func createReservedMassInviteTx(ctx context.Context, tx dal.ReadwriteTransaction, request CreateMassInviteRequest, id string) (CreateInviteResponse, error) {
	if id == "" {
		return createMassInviteTx(ctx, tx, request)
	}
	invite := NewMassInviteEntry(id)
	if err := tx.Get(ctx, invite.Record); err == nil {
		if !reflect.DeepEqual(massInviteBinding(*invite.Data), massInviteBinding(request.Invite)) {
			return CreateInviteResponse{}, ErrReservedInviteConflict
		}
		return CreateInviteResponse{Invite: invite}, nil
	} else if !record.IsNotFound(err) {
		return CreateInviteResponse{}, err
	}
	invite = NewMassInviteEntryWithDbo(id, &request.Invite)
	if err := tx.Insert(ctx, invite.Record); err != nil {
		return CreateInviteResponse{}, err
	}
	return CreateInviteResponse{Invite: invite}, nil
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
