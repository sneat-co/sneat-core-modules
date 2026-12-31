// Package roomcode4invitus keeps the invite of one online room: a short code
// that people type, scan or open as a link (dbo4invitus.TargetTypeHextlersRoom,
// owner, 2026-12-31). The code is the ID of the invite.
//
// The package runs in process, inside the product that owns the room. It has
// no HTTP route. The code is the only secret, so the product must limit wrong
// guesses and must give one answer for every error that wraps ErrUnknown.
//
// The room, not the invite, decides who has which seat. AcceptedCount only
// follows it, and the invite never names the people who joined.
package roomcode4invitus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
)

var (
	// ErrUnknown covers a code that never existed, belongs to something else,
	// has ended or was replaced.
	ErrUnknown = errors.New("unknown room code")
	// ErrTaken means that another invite already has this code. The caller
	// tries the next one.
	ErrTaken = errors.New("room code is taken")
)

// Room names the target of a code.
type Room struct {
	TargetType string // for example dbo4invitus.TargetTypeHextlersRoom
	ID         string
}

func (r Room) targets(invite *dbo4invitus.InviteDbo) bool {
	return invite.TargetType == r.TargetType && slices.Equal(invite.TargetIDs, []string{r.ID})
}

// CreateRequest describes the invite of one room.
type CreateRequest struct {
	Room       Room
	Code       string // random, see dbo4invitus.IsRoomCode
	HostUserID string
	Limit      int // the seats that are free for guests
	Expires    time.Time
	Client     dbmodels.RemoteClientInfo // the service, never a visitor's address
}

// Service reads and writes room codes.
type Service struct {
	db  dal.DB
	now func() time.Time
}

// NewService uses time.Now when now is nil.
func NewService(db dal.DB, now func() time.Time) *Service {
	if db == nil {
		panic("roomcode4invitus.NewService: nil DB")
	}
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, now: now}
}

// Create writes the invite once. A repeated request returns the stored invite,
// whatever its status, so the caller must look at the status and the expiry.
func (s *Service) Create(ctx context.Context, request CreateRequest) (facade4invitus.InviteEntry, error) {
	if !dbo4invitus.IsRoomCode(request.Code) {
		return facade4invitus.InviteEntry{}, fmt.Errorf("%w: not a room code", ErrUnknown)
	}
	invite := dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type: dbo4invitus.InviteTypeMass, Channel: "link",
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: request.HostUserID}},
		},
		FromUserID: request.HostUserID,
		Status:     dbo4invitus.InviteStatusPending,
		TargetType: request.Room.TargetType,
		TargetIDs:  []string{request.Room.ID},
		Product:    dbo4invitus.RoomCodeTargetProduct(request.Room.TargetType),
		Limit:      request.Limit,
		CreatedAt:  s.now().UTC().Truncate(time.Microsecond),
		Created:    dbmodels.CreatedInfo{Client: request.Client},
		Expires:    request.Expires.UTC().Truncate(time.Microsecond),
	}
	if invite.Product == "" {
		return facade4invitus.InviteEntry{}, fmt.Errorf("%w: %q has no room codes", ErrUnknown, request.Room.TargetType)
	}
	if err := invite.Validate(); err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	var entry facade4invitus.InviteEntry
	err := s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry = facade4invitus.NewMassInviteEntry(request.Code)
		if err := tx.Get(ctx, entry.Record); err == nil {
			if !request.Room.targets(entry.Data) || entry.Data.FromUserID != request.HostUserID ||
				entry.Data.Limit != request.Limit || !entry.Data.Expires.Equal(invite.Expires) {
				return ErrTaken
			}
			return nil
		} else if !record.IsNotFound(err) {
			return err
		}
		entry = facade4invitus.NewMassInviteEntryWithDbo(request.Code, &invite)
		return tx.Insert(ctx, entry.Record)
	})
	if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	return entry, nil
}

// Find returns the invite of a code that still admits people to a room of
// targetType. The room itself decides whether a seat is free.
func (s *Service) Find(ctx context.Context, targetType, code string) (facade4invitus.InviteEntry, error) {
	entry := facade4invitus.NewMassInviteEntry(code)
	if !dbo4invitus.IsRoomCode(code) {
		return facade4invitus.InviteEntry{}, ErrUnknown
	}
	if err := s.db.Get(ctx, entry.Record); record.IsNotFound(err) {
		return facade4invitus.InviteEntry{}, ErrUnknown
	} else if err != nil {
		return facade4invitus.InviteEntry{}, err
	}
	if entry.Data.TargetType != targetType || dbo4invitus.RoomCodeTargetProduct(targetType) == "" ||
		entry.Data.Status != dbo4invitus.InviteStatusPending || !s.now().Before(entry.Data.Expires) ||
		entry.Data.Validate() != nil {
		return facade4invitus.InviteEntry{}, ErrUnknown
	}
	return entry, nil
}

// CountAccepted records how many people have joined the room through the code.
// The number comes from the room, so a repeated call changes nothing, and a
// late one never lowers the count.
func (s *Service) CountAccepted(ctx context.Context, room Room, code string, accepted int) error {
	return s.change(ctx, room, code, func(invite *dbo4invitus.InviteDbo) []update.Update {
		if accepted = min(accepted, invite.Limit); accepted <= invite.AcceptedCount {
			return nil
		}
		invite.AcceptedCount = accepted
		return []update.Update{update.ByFieldName("acceptedCount", accepted)}
	})
}

// Revoke ends a code for good. Revoking it again changes nothing.
func (s *Service) Revoke(ctx context.Context, room Room, code string) error {
	return s.change(ctx, room, code, func(invite *dbo4invitus.InviteDbo) []update.Update {
		if invite.Status == dbo4invitus.InviteStatusRevoked {
			return nil
		}
		invite.Status, invite.Revoked = dbo4invitus.InviteStatusRevoked, s.now().UTC().Truncate(time.Microsecond)
		return []update.Update{update.ByFieldName("status", invite.Status), update.ByFieldName("revoked", invite.Revoked)}
	})
}

func (s *Service) change(ctx context.Context, room Room, code string, edit func(*dbo4invitus.InviteDbo) []update.Update) error {
	if !dbo4invitus.IsRoomCode(code) {
		return ErrUnknown
	}
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		entry := facade4invitus.NewMassInviteEntry(code)
		if err := tx.Get(ctx, entry.Record); record.IsNotFound(err) {
			return ErrUnknown
		} else if err != nil {
			return err
		}
		if dbo4invitus.RoomCodeTargetProduct(room.TargetType) == "" || !room.targets(entry.Data) || entry.Data.Validate() != nil {
			return ErrUnknown
		}
		changes := edit(entry.Data)
		if len(changes) == 0 {
			return nil
		}
		return tx.Update(ctx, entry.Key, changes)
	})
}
