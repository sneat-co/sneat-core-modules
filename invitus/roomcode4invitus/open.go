package roomcode4invitus

import (
	"cmp"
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
	// Replaced is the code that this player gives up for a new one, or "".
	Replaced string
	// Restarted is the ended code after which this player shares the room again,
	// or "". A request has one of the two at most.
	Restarted string
	// RestartedState is what the player saw of Restarted: Ended or Expired. With
	// Expired, Open makes no code if the player ended Restarted since then. It
	// cannot tell that for "".
	RestartedState State
}

// State is what a code can do now.
type State string

const (
	// Works says nothing about the seats that went through other codes.
	Works State = "works"
	// Full means that as many people joined with it as its limit. The seats of the
	// room decide whether one more can.
	Full    State = "full"
	Ended   State = "ended" // the inviter replaced it, or the room ended it
	Expired State = "expired"
)

// Invite is the invite of a code, and what the code can do now.
type Invite struct {
	facade4invitus.InviteEntry
	State State
}

// Open returns the player's code. A code is good until it ends or expires, so
// a full one comes back too, with the state Full. Open makes a code only
//   - for a player who never had one in this room,
//   - instead of Replaced, if that is good. It ends in the same transaction.
//   - after Restarted, if that is still the player's newest code, and no other
//     is good. It ends in the same transaction, because it can have expired for
//     the server that the player asked before, and not yet for this one.
//
// Otherwise the answer is the good code. If there is none, it is ErrEnded
// together with the player's newest code, which the product can restart when
// the player asks for that. It is also ErrEnded with the code when the code
// expired while Open worked.
//
// So a repeated request, for example after a lost answer, and two requests at
// the same moment get the same code, and a late repeat never shares the room
// again after the player ended that. The invites of the room tell all this, so
// nobody has to keep a code to find it again.
//
// It never changes the limit or the expiry of a code.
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
	if err := request.Room.check(); err != nil {
		return Invite{}, err
	}
	if request.Replaced != "" && request.Restarted != "" {
		return Invite{}, errors.New("a request cannot replace one code and restart another")
	}
	// The expiry matters only for a new code, see open. A repeated request can
	// come after it and still gets the answer about the code that it made.
	timeless := invite
	timeless.Expires = invite.CreatedAt.Add(time.Hour)
	if err := timeless.Validate(); err != nil {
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
		named := request.Replaced + request.Restarted // one of them at most
		at := slices.IndexFunc(own, func(code Invite) bool { return code.ID == named })
		if named != "" && at < 0 {
			return ErrUnknown
		}
		last := len(own) - 1
		givesUp := request.Replaced != "" && s.works(own[at].Data) || request.Restarted != "" && at == last &&
			(request.RestartedState != Expired || own[at].State != Ended)
		for i, code := range own {
			if s.works(code.Data) && (i != at || !givesUp) {
				opened = code
			}
		}
		insert := opened.Data == nil
		if insert {
			if last >= 0 {
				if !givesUp {
					opened = own[last]
					return ErrEnded
				}
				// The newest code stays the newest, whatever the clocks of two servers say.
				invite.CreatedAt = own[last].Data.CreatedAt.Add(time.Microsecond)
			}
			if len(own) >= MaxCodesPerInviter || len(codes) >= MaxCodesPerRoom {
				return ErrSpent
			}
			code, err := s.freeCode(ctx, tx)
			if err != nil {
				return err
			}
			if now := s.now().UTC().Truncate(time.Microsecond); now.After(invite.CreatedAt) {
				invite.CreatedAt = now
			}
			if err := invite.Validate(); err != nil { // refuses an expiry in the past
				return err
			}
			opened = Invite{InviteEntry: facade4invitus.NewMassInviteEntryWithDbo(code, &invite)}
		}
		if givesUp {
			if err := s.end(ctx, tx, own[at]); err != nil {
				return err
			}
		}
		if insert {
			return tx.Insert(ctx, opened.Record)
		}
		return nil
	})
	if err != nil && !errors.Is(err, ErrEnded) {
		return Invite{}, err
	}
	if opened.State = s.state(opened.Data); opened.State == Expired {
		err = ErrEnded
	}
	return opened, err
}

// codesOf reads the codes of a room, also the ended ones, with one query:
// targetIDs array-contains the room, with no order and no limit, because End must
// not miss one. The automatic index serves it. In a transaction it makes two requests for one
// room wait for each other, although neither finds the other's new code.
func (s *Service) codesOf(ctx context.Context, session dal.ReadSession, room Room) ([]Invite, error) {
	if err := room.check(); err != nil {
		return nil, err
	}
	q := dal.From(facade4invitus.NewInvitesRef()).NewQuery().
		WhereInArrayField("targetIDs", room.ID).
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
		if room.targets(code.Data) && code.Data.Validate() == nil {
			codes = append(codes, Invite{code, s.state(code.Data)})
		}
	}
	slices.SortFunc(codes, func(a, b Invite) int {
		return cmp.Or(a.Data.CreatedAt.Compare(b.Data.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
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

// end also ends an expired code, because the clock of another server can be
// behind.
func (s *Service) end(ctx context.Context, tx dal.ReadwriteTransaction, code Invite) error {
	if code.State == Ended {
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

// End ends the codes of a room for good, also the expired ones: those of one player, or of
// everybody for "", for example when the game starts or the room closes.
// Nothing to end is no error.
func (s *Service) End(ctx context.Context, room Room, inviterUserID string) error {
	if err := room.check(); err != nil { // before a transaction begins
		return err
	}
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

// Look returns the invite of a code of targetType. The room asks it before it
// gives a seat, and lets End, Open and a join of one room wait for each other,
// because the answer can be old a moment later. A code that does not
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

// Joined tells how many people have a seat in the room through this code. The
// room calls it after it has stored the seat, with the number that it stored.
// AcceptedCount becomes that number if it is higher, and the limit at most.
//
// Counting decides nothing: when it fails, the person keeps the seat and the
// room sends the number again. So a repeat and older news change nothing, and
// news of a code that has ended, expired or is full still counts.
func (s *Service) Joined(ctx context.Context, room Room, code string, n int) error {
	return s.change(ctx, room, code, func(invite *dbo4invitus.InviteDbo) ([]update.Update, error) {
		if n = min(n, invite.Limit); n <= invite.AcceptedCount {
			return nil, nil
		}
		return []update.Update{update.ByFieldName("acceptedCount", n)}, nil
	})
}
