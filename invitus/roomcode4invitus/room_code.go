// Package roomcode4invitus keeps the invites of online rooms: short codes that
// people type, scan or open as a link (dbo4invitus.TargetTypeHextlersRoom,
// owner, 2026-12-31). The code is the ID of the invite. This package makes it
// at random and decides whether it works, is full, was ended or has expired.
//
// Each code belongs to the player who invites, the host or another player with
// an account (owner, 2027-01-01), so it tells who brought whom. The product
// checks that this player is signed in and has a seat.
//
// The package runs in process, inside the product that owns the room. It has
// no HTTP route. The code is the only secret, so the product must limit wrong
// guesses, and must give a visitor one answer for every code that does not
// work, whatever its state.
//
// The room decides who has which seat, for all its codes together. It asks Look
// first, so an ended or expired code admits nobody, and reports the seats that
// it gave with Joined. Counting never decides a join. The invite names the room
// and nothing else about it, and never the people who joined.
package roomcode4invitus

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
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
	// ErrUnknown covers a code that never existed or belongs to something else.
	// Accept and Find also say it for one that has ended or expired.
	ErrUnknown = errors.New("unknown room code")
	// ErrTaken means that another invite already has this code. The caller
	// tries the next one.
	ErrTaken = errors.New("room code is taken")
	// ErrFull means that more people would join with the code than its limit.
	ErrFull = errors.New("room code is used up")
	// ErrEnded means that the player had codes and none works any more. Nothing was
	// made, because only OpenRequest.Restarted shares a room again.
	ErrEnded = errors.New("the room code has ended")
	// ErrSpent means that the inviter or the room has had too many codes.
	ErrSpent = errors.New("no more codes for this room")
)

// NewCode returns an unpredictable code. Each character is equally likely.
func NewCode() (string, error) { return newCode(rand.Reader) }

func newCode(entropy io.Reader) (string, error) {
	code := make([]byte, dbo4invitus.RoomCodeLength)
	for i := range code {
		n, err := rand.Int(entropy, big.NewInt(int64(len(dbo4invitus.RoomCodeLetters))))
		if err != nil {
			return "", err
		}
		code[i] = dbo4invitus.RoomCodeLetters[n.Int64()]
	}
	return string(code), nil
}

// Room names the target of a code.
type Room struct {
	TargetType string // for example dbo4invitus.TargetTypeHextlersRoom
	ID         string
}

// check refuses what is no room, before anybody asks the database.
func (r Room) check() error {
	if dbo4invitus.RoomCodeTargetProduct(r.TargetType) == "" || r.ID == "" {
		return fmt.Errorf("%w: %q %q has no room codes", ErrUnknown, r.TargetType, r.ID)
	}
	return nil
}

func (r Room) targets(invite *dbo4invitus.InviteDbo) bool {
	return invite.TargetType == r.TargetType && slices.Equal(invite.TargetIDs, []string{r.ID})
}

// CreateRequest describes the invite of one room.
//
// Deprecated: see Service.Open.
type CreateRequest struct {
	Room       Room
	Code       string // see NewCode
	HostUserID string
	Limit      int // the seats that are free for guests
	Expires    time.Time
	Client     dbmodels.RemoteClientInfo // the service, never a visitor's address
}

// Service reads and writes room codes.
type Service struct {
	db      dal.DB
	now     func() time.Time
	newCode func() (string, error)
}

// NewService uses time.Now when now is nil.
func NewService(db dal.DB, now func() time.Time) *Service {
	if db == nil {
		panic("roomcode4invitus.NewService: nil DB")
	}
	if now == nil {
		now = time.Now
	}
	return &Service{db: db, now: now, newCode: NewCode}
}

// Create writes the invite once. A repeated request returns the stored invite,
// whatever its status, so the caller must look at the status and the expiry.
//
// Deprecated: use Open, which makes the code. The next version drops it.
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
	entry, err := s.create(ctx, request, invite)
	if record.IsAlreadyExists(err) {
		// Somebody wrote this code between our read and our commit. The second
		// attempt sees whether it was the same request.
		if entry, err = s.create(ctx, request, invite); record.IsAlreadyExists(err) {
			err = fmt.Errorf("%w: %w", ErrTaken, err)
		}
	}
	return entry, err
}

func (s *Service) create(ctx context.Context, request CreateRequest, invite dbo4invitus.InviteDbo) (facade4invitus.InviteEntry, error) {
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
// targetType. It admits nobody: the answer can be old by the time the person
// joins, see Accept.
//
// Deprecated: use Look. The next version drops it.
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
		!s.works(entry.Data) || entry.Data.Validate() != nil {
		return facade4invitus.InviteEntry{}, ErrUnknown
	}
	return entry, nil
}

// Accept admits a person. The room calls it before it gives the seat, with the
// number of its guests including this one. In one transaction it checks that
// the code still works and raises AcceptedCount to that number. So a revoked
// code fails from the moment Revoke returns, and a person whom Accept let in
// just before keeps the seat.
//
// The number comes from the room, which makes a repeated call harmless and
// corrects a count whose join failed later. Two people who join at the same
// moment can name the same number, so the room must also check its seats.
//
// Deprecated: it counts before the room has given the seat, and for the whole
// room. Use Look, and Joined after the seat is given. The next version drops it.
func (s *Service) Accept(ctx context.Context, room Room, code string, guests int) error {
	return s.change(ctx, room, code, func(invite *dbo4invitus.InviteDbo) ([]update.Update, error) {
		if !s.works(invite) {
			return nil, ErrUnknown
		}
		if guests > invite.Limit {
			return nil, ErrFull
		}
		if guests <= invite.AcceptedCount {
			return nil, nil
		}
		return []update.Update{update.ByFieldName("acceptedCount", guests)}, nil
	})
}

// Revoke ends a code for good. Revoking it again changes nothing.
//
// Deprecated: use Open with Replaced, or End. The next version drops it.
func (s *Service) Revoke(ctx context.Context, room Room, code string) error {
	return s.change(ctx, room, code, func(invite *dbo4invitus.InviteDbo) ([]update.Update, error) {
		if invite.Status == dbo4invitus.InviteStatusRevoked {
			return nil, nil
		}
		return s.ended(), nil
	})
}

func (s *Service) works(invite *dbo4invitus.InviteDbo) bool {
	return invite.Status == dbo4invitus.InviteStatusPending && s.now().Before(invite.Expires)
}

func (s *Service) change(ctx context.Context, room Room, code string, edit func(*dbo4invitus.InviteDbo) ([]update.Update, error)) error {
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
		changes, err := edit(entry.Data)
		if err != nil || len(changes) == 0 {
			return err
		}
		return tx.Update(ctx, entry.Key, changes)
	})
}
