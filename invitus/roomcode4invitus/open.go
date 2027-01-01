package roomcode4invitus

import (
	"context"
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

const (
	// MaxCodesPerInviter is how many codes a player can have for a room, one
	// after the other.
	MaxCodesPerInviter = 20
	// MaxCodesPerRoom is the same for all players of a room together.
	MaxCodesPerRoom = 100
	// codeTries is enough: with a million codes in use, one of 480 is taken.
	codeTries = 5
)

// OpenRequest asks for the code of one player for one room.
type OpenRequest struct {
	Room Room
	// InviterUserID is the account of the player who invites. The product has
	// checked that this player is signed in and in the room.
	InviterUserID string
	// Limit bounds the people who join with this code. The room still decides at
	// each join, because the codes of other players lead to the same seats.
	Limit   int
	Expires time.Time
	Client  dbmodels.RemoteClientInfo // the service, never a visitor's address
	// Replaced is the code that this player gives up, or "".
	Replaced string
}

// State is what a code can do now.
type State string

const (
	// Works says nothing about the seats that went through other codes.
	Works   State = "works"
	Full    State = "full"  // as many people joined with it as its limit
	Ended   State = "ended" // the inviter replaced it, or the room ended it
	Expired State = "expired"
)

// Invite is the invite of a code, and what the code can do now.
type Invite struct {
	facade4invitus.InviteEntry
	State State
}

// Open returns the player's code that works now, and makes one when there is
// none. A code that the player gives up ends in the same transaction. A
// repeated request, for example after a lost answer, and two requests at the
// same moment get the same code: the invites of the room tell which one works,
// so nobody has to keep a code to find it again.
//
// It never changes an invite that works, also when the limit or the expiry of
// the request is another one.
func (s *Service) Open(ctx context.Context, request OpenRequest) (Invite, error) {
	invite := dbo4invitus.InviteDbo{
		InviteBase: dbo4invitus.InviteBase{
			Type: dbo4invitus.InviteTypeMass, Channel: "link",
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{UserID: request.InviterUserID}},
		},
		FromUserID: request.InviterUserID,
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
		return Invite{}, fmt.Errorf("%w: %q has no room codes", ErrUnknown, request.Room.TargetType)
	}
	if err := invite.Validate(); err != nil { // refuses an expiry in the past
		return Invite{}, err
	}
	for try := 1; ; try++ {
		// Somebody can write the same code between our read and our commit. The
		// next try makes another one.
		if opened, err := s.open(ctx, request, invite); try == codeTries || !record.IsAlreadyExists(err) {
			return opened, err
		}
	}
}

func (s *Service) open(ctx context.Context, request OpenRequest, invite dbo4invitus.InviteDbo) (opened Invite, err error) {
	err = s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		opened = Invite{}
		codes, err := s.codesOf(ctx, tx, request.Room)
		if err != nil {
			return err
		}
		own := ofInviter(codes, request.InviterUserID)
		replaced := slices.IndexFunc(own, func(code Invite) bool { return code.ID == request.Replaced })
		if request.Replaced != "" && replaced < 0 {
			return ErrUnknown
		}
		for i, code := range own {
			if i != replaced && s.works(code.Data) {
				opened = code
			}
		}
		insert := opened.Data == nil
		if insert {
			if len(own) >= MaxCodesPerInviter || len(codes) >= MaxCodesPerRoom {
				return ErrSpent
			}
			code, err := s.freeCode(ctx, tx)
			if err != nil {
				return err
			}
			opened = Invite{facade4invitus.NewMassInviteEntryWithDbo(code, &invite), Works}
		}
		if replaced >= 0 {
			if err := s.end(ctx, tx, own[replaced]); err != nil {
				return err
			}
		}
		if insert {
			return tx.Insert(ctx, opened.Record)
		}
		return nil
	})
	if err != nil {
		return Invite{}, err
	}
	return opened, nil
}

// codesOf reads the codes of a room, also the ended ones, with one query:
// targetIDs array-contains the room, limit MaxCodesPerRoom, no order. The
// automatic index serves it. In a transaction it makes two requests for one
// room wait for each other, although neither finds the other's new code.
func (s *Service) codesOf(ctx context.Context, session dal.ReadSession, room Room) ([]Invite, error) {
	q := dal.From(facade4invitus.NewInvitesRef()).NewQuery().
		WhereInArrayField("targetIDs", room.ID).
		Limit(MaxCodesPerRoom).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithData(facade4invitus.NewInviteKeyWithoutID(), new(dbo4invitus.InviteDbo))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, q, session)
	if err != nil {
		return nil, err
	}
	var codes []Invite
	for _, r := range records {
		code := facade4invitus.NewMassInviteEntryWithDbo(r.Key().ID.(string), r.Data().(*dbo4invitus.InviteDbo))
		if dbo4invitus.RoomCodeTargetProduct(room.TargetType) != "" && room.targets(code.Data) && code.Data.Validate() == nil {
			codes = append(codes, Invite{code, s.state(code.Data)})
		}
	}
	slices.SortFunc(codes, func(a, b Invite) int { return a.Data.CreatedAt.Compare(b.Data.CreatedAt) })
	return codes, nil
}

// ofInviter keeps the codes of one player, or all codes for "".
func ofInviter(codes []Invite, inviterUserID string) []Invite {
	var own []Invite
	for _, code := range codes {
		if inviterUserID == "" || code.Data.FromUserID == inviterUserID {
			own = append(own, code)
		}
	}
	return own
}

func (s *Service) freeCode(ctx context.Context, tx dal.ReadwriteTransaction) (string, error) {
	for range codeTries {
		code, err := s.newCode()
		if err != nil {
			return "", err
		}
		if err = tx.Get(ctx, facade4invitus.NewMassInviteEntry(code).Record); record.IsNotFound(err) {
			return code, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("no free room code in %d tries", codeTries)
}

func (s *Service) ended() []update.Update {
	return []update.Update{update.ByFieldName("status", dbo4invitus.InviteStatusRevoked),
		update.ByFieldName("revoked", s.now().UTC().Truncate(time.Microsecond))}
}

func (s *Service) end(ctx context.Context, tx dal.ReadwriteTransaction, code Invite) error {
	if !s.works(code.Data) {
		return nil
	}
	return tx.Update(ctx, code.Key, s.ended())
}

func (s *Service) state(invite *dbo4invitus.InviteDbo) State {
	switch {
	case invite.Status == dbo4invitus.InviteStatusRevoked:
		return Ended
	case !s.works(invite):
		return Expired
	case invite.AcceptedCount >= invite.Limit:
		return Full
	}
	return Works
}

// End ends the working codes of a room for good: those of one player, or of
// everybody for "", for example when the game starts or the room closes.
// Nothing to end is no error.
func (s *Service) End(ctx context.Context, room Room, inviterUserID string) error {
	return s.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		codes, err := s.codesOf(ctx, tx, room)
		if err != nil {
			return err
		}
		for _, code := range ofInviter(codes, inviterUserID) {
			if err := s.end(ctx, tx, code); err != nil {
				return err
			}
		}
		return nil
	})
}

// List returns the codes of a room, the oldest first and also the ended ones,
// with their Limit and AcceptedCount: those of one player, or of everybody for
// "". The product shows a player only their own. List never makes a code.
func (s *Service) List(ctx context.Context, room Room, inviterUserID string) ([]Invite, error) {
	codes, err := s.codesOf(ctx, s.db, room)
	return ofInviter(codes, inviterUserID), err
}

// Look returns the invite of a code of targetType. It admits nobody: the answer
// can be old by the time the person joins, see Accept. A code that does not
// work still leads to its room, for a person who got a seat but never heard
// the answer.
//
// The state is for the product and the inviter. A visitor must not learn it,
// because "ended" says that the code existed.
func (s *Service) Look(ctx context.Context, targetType, code string) (Invite, error) {
	if !dbo4invitus.IsRoomCode(code) || dbo4invitus.RoomCodeTargetProduct(targetType) == "" {
		return Invite{}, ErrUnknown
	}
	entry := facade4invitus.NewMassInviteEntry(code)
	if err := s.db.Get(ctx, entry.Record); record.IsNotFound(err) {
		return Invite{}, ErrUnknown
	} else if err != nil {
		return Invite{}, err
	}
	if entry.Data.TargetType != targetType || entry.Data.Validate() != nil {
		return Invite{}, ErrUnknown
	}
	return Invite{entry, s.state(entry.Data)}, nil
}
