package roomcode4invitus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
)

func ask(inviter, replaced string) OpenRequest {
	return OpenRequest{Room: room, InviterUserID: inviter, Limit: 3, Expires: t0.Add(time.Hour), Replaced: replaced}
}

// numbered makes the codes predictable: 222222, 222223, …
func numbered(s *Service) {
	n := 0
	s.newCode = func() (string, error) {
		code := "2222" + string([]byte{dbo4invitus.RoomCodeLetters[n/28], dbo4invitus.RoomCodeLetters[n%28]})
		n++
		return code, nil
	}
}

func opened(t *testing.T, s *Service, request OpenRequest) Invite {
	t.Helper()
	request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
	invite, err := s.Open(context.Background(), request)
	want(t, err, nil)
	return invite
}

func open(s *Service, request OpenRequest) error {
	request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
	_, err := s.Open(context.Background(), request)
	return err
}

// stateOf names the codes of a room with their states.
func stateOf(t *testing.T, s *Service, inviter string) string {
	t.Helper()
	list, err := s.List(context.Background(), room, inviter)
	want(t, err, nil)
	var out []string
	for _, code := range list {
		out = append(out, fmt.Sprintf("%s %s %s %d/%d", code.ID[5:], code.Data.FromUserID, code.State, code.Data.AcceptedCount, code.Data.Limit))
	}
	return strings.Join(out, ", ")
}

func TestCodesOfSeveralInviters(t *testing.T) {
	ctx := context.Background()
	_, s, now, _ := fixture(t)
	numbered(s)
	step := func() { *now = now.Add(time.Second) }
	host := opened(t, s, ask("host", ""))
	if host.ID != "222222" || host.State != Works || host.Data.TargetIDs[0] != room.ID || host.Data.FromUserID != "host" {
		t.Fatalf("%+v", host)
	}
	step()
	// The same player gets the same code, also with another limit or expiry.
	again := ask("host", "")
	again.Limit, again.Expires = 1, t0.Add(2*time.Hour)
	if got := opened(t, s, again); got.ID != host.ID || got.Data.Limit != 3 || !got.Data.Expires.Equal(host.Data.Expires) {
		t.Fatalf("a repeated request: %+v", got)
	}
	// Another player has a code of their own, and the people who join count for it.
	step()
	ann := opened(t, s, ask("ann", ""))
	want(t, s.Joined(ctx, room, ann.ID, 1), nil)
	want(t, s.Joined(ctx, room, ann.ID, 1), nil) // the same news again
	want(t, s.Joined(ctx, room, host.ID, 2), nil)
	want(t, s.Joined(ctx, room, host.ID, 1), nil) // old news
	if got := stateOf(t, s, ""); got != "2 host works 2/3, 3 ann works 1/3" {
		t.Fatal(got)
	}
	// Nobody ends the code of somebody else.
	want(t, open(s, ask("ann", host.ID)), ErrUnknown)
	want(t, open(s, ask("bob", "222227")), ErrUnknown)
	// "New code" ends only that player's own, and a repeat changes nothing.
	step()
	fresh := opened(t, s, ask("host", host.ID))
	if got := opened(t, s, ask("host", host.ID)); got.ID != fresh.ID || fresh.ID == host.ID {
		t.Fatalf("%s after %s", got.ID, fresh.ID)
	}
	// Somebody had the seat just before the code ended: the news still counts.
	want(t, s.Joined(ctx, room, host.ID, 3), nil)
	if got := stateOf(t, s, ""); got != "2 host ended 3/3, 3 ann works 1/3, 4 host works 0/3" {
		t.Fatal(got)
	}
	want(t, s.Joined(ctx, room, ann.ID, 4), nil) // the record never passes its limit
	if got := stateOf(t, s, "ann"); got != "3 ann full 3/3" {
		t.Fatal(got)
	}
	want(t, s.End(ctx, room, "ann"), nil)
	want(t, s.End(ctx, room, "ann"), nil)
	if got := stateOf(t, s, ""); got != "2 host ended 3/3, 3 ann ended 3/3, 4 host works 0/3" {
		t.Fatal(got)
	}
	want(t, s.End(ctx, room, ""), nil)
	if got := stateOf(t, s, "host"); got != "2 host ended 3/3, 4 host ended 0/3" {
		t.Fatal(got)
	}
	want(t, s.End(ctx, Room{room.TargetType, "other"}, ""), nil)
}

// Two working codes of one player can only come from the version before, which
// did not make the code itself. Replacing one keeps the other.
func TestReplaceWithAnotherWorkingCode(t *testing.T) {
	_, s, _, request := fixture(t)
	for _, code := range []string{"333333", "444444"} {
		request.Code = code
		_, err := s.Create(context.Background(), request)
		want(t, err, nil)
	}
	if got := opened(t, s, ask("host", "333333")); got.ID != "444444" {
		t.Fatal(got.ID)
	}
	if got := stateOf(t, s, ""); got != "3 host ended 0/3, 4 host works 0/3" {
		t.Fatal(got)
	}
}

func TestLook(t *testing.T) {
	ctx := context.Background()
	db, s, now, _ := fixture(t)
	invite := opened(t, s, ask("host", ""))
	look := func(state State) {
		t.Helper()
		got, err := s.Look(ctx, room.TargetType, invite.ID)
		want(t, err, nil)
		if got.State != state || got.Data.TargetIDs[0] != room.ID {
			t.Fatalf("%s leads to %v, want %s", got.State, got.Data.TargetIDs, state)
		}
	}
	look(Works)
	want(t, s.Joined(ctx, room, invite.ID, 2), nil)
	look(Works)
	*now = t0.Add(time.Hour)
	want(t, s.Joined(ctx, room, invite.ID, 3), nil) // late news of an expired code
	look(Expired)
	*now = t0
	look(Full)
	*now = t0.Add(time.Hour)
	want(t, s.End(ctx, room, ""), nil) // nothing works any more
	look(Expired)
	*now = t0
	want(t, s.End(ctx, room, ""), nil)
	look(Ended)
	for _, c := range [][2]string{{room.TargetType, "short"}, {room.TargetType, "222222"}, {dbo4invitus.TargetTypeReferral, invite.ID}} {
		_, err := s.Look(ctx, c[0], c[1])
		want(t, err, ErrUnknown)
	}
	// An invite of another kind with such an ID.
	other := *invite.Data
	other.TargetType, other.Pin = "tracker", "1234"
	bad := facade4invitus.NewMassInviteEntryWithDbo("333333", &other)
	want(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Insert(ctx, bad.Record) }), nil)
	_, err := s.Look(ctx, room.TargetType, "333333")
	want(t, err, ErrUnknown)
	_, err = NewService(brokenDB{db}, nil).Look(ctx, room.TargetType, invite.ID)
	want(t, err, errBoom)
}

func TestOpenRefuses(t *testing.T) {
	_, s, now, _ := fixture(t)
	other := ask("host", "")
	other.Room.TargetType = dbo4invitus.TargetTypeReferral
	want(t, open(s, other), ErrUnknown)
	past := ask("host", "")
	past.Expires = t0
	if open(s, past) == nil {
		t.Error("made a dead code")
	}
	if list, err := s.List(context.Background(), other.Room, ""); err != nil || len(list) != 0 {
		t.Error(list, err)
	}

	numbered(s)
	last := ""
	for range MaxCodesPerInviter {
		*now = now.Add(time.Second)
		last = opened(t, s, ask("host", last)).ID
	}
	want(t, open(s, ask("host", last)), ErrSpent)
	if got, _ := s.Look(context.Background(), room.TargetType, last); got.State != Works {
		t.Error("the last code ended without a new one")
	}
	for i := 1; i < MaxCodesPerRoom/MaxCodesPerInviter; i++ {
		last = ""
		for range MaxCodesPerInviter {
			last = opened(t, s, ask(fmt.Sprint("player", i), last)).ID
		}
	}
	want(t, open(s, ask("ann", "")), ErrSpent) // the room has had its 100
}

// The player replaced a code, never heard the answer, ended sharing, and then
// the first request comes again.
func TestReplaceAgainAfterTheEnd(t *testing.T) {
	ctx := context.Background()
	_, s, _, _ := fixture(t)
	numbered(s)
	first := opened(t, s, ask("host", ""))
	opened(t, s, ask("host", first.ID))
	want(t, s.End(ctx, room, "host"), nil)
	want(t, open(s, ask("host", first.ID)), ErrEnded)
	if got := stateOf(t, s, ""); got != "2 host ended 0/3, 3 host ended 0/3" {
		t.Fatal(got)
	}
	if got := opened(t, s, ask("host", "")); got.ID != "222224" { // sharing again is a new wish
		t.Fatal(got.ID)
	}
}

// The version before made the code itself and sent the guests of the whole
// room. Such a room has one code, so its number goes on.
func TestCodeOfTheVersionBefore(t *testing.T) {
	ctx := context.Background()
	_, s, _, request := fixture(t)
	_, err := s.Create(ctx, request)
	want(t, err, nil)
	want(t, s.Accept(ctx, room, code, 2), nil)
	if got := opened(t, s, ask("host", "")); got.ID != code || got.Data.AcceptedCount != 2 {
		t.Fatalf("%+v", got)
	}
	want(t, s.Joined(ctx, room, code, 3), nil)
	if got := stateOf(t, s, ""); got != "X host full 3/3" {
		t.Fatal(got)
	}
	next := opened(t, s, ask("host", code))
	again, err := s.Create(ctx, request) // the older version never revives it
	want(t, err, nil)
	if again.Data.Status != dbo4invitus.InviteStatusRevoked || next.ID == code {
		t.Fatal(again.Data.Status, next.ID)
	}
}

// End and List find every code, however many the version before has made.
func TestMoreCodesThanTheCap(t *testing.T) {
	ctx := context.Background()
	_, s, _, request := fixture(t)
	for i := range MaxCodesPerRoom + 30 {
		request.Code = "2222" + string([]byte{dbo4invitus.RoomCodeLetters[i/28], dbo4invitus.RoomCodeLetters[i%28]})
		_, err := s.Create(ctx, request)
		want(t, err, nil)
	}
	want(t, s.End(ctx, room, ""), nil)
	list, err := s.List(ctx, room, "")
	want(t, err, nil)
	for _, code := range list {
		if code.State != Ended {
			t.Fatalf("%s %s", code.ID, code.State)
		}
	}
	if len(list) != MaxCodesPerRoom+30 {
		t.Fatalf("%d codes", len(list))
	}
}

func TestJoinedRefuses(t *testing.T) {
	ctx := context.Background()
	db, s, _, _ := fixture(t)
	id := opened(t, s, ask("host", "")).ID
	for _, c := range []struct {
		room Room
		code string
	}{{room, "short"}, {room, "222222"}, {Room{room.TargetType, "other"}, id}, {Room{dbo4invitus.TargetTypeReferral, room.ID}, id}} {
		want(t, s.Joined(ctx, c.room, c.code, 1), ErrUnknown)
	}
	want(t, NewService(brokenDB{db}, nil).Joined(ctx, room, id, 1), errBoom)
	want(t, s.Joined(ctx, room, id, -1), nil)
	if got := stateOf(t, s, ""); !strings.HasSuffix(got, "works 0/3") {
		t.Fatal(got)
	}
}

func TestNewCodeIsTaken(t *testing.T) {
	_, s, _, _ := fixture(t)
	s.newCode = func() (string, error) { return "222222", nil }
	opened(t, s, ask("host", ""))
	if err := open(s, ask("ann", "")); err == nil || errors.Is(err, ErrSpent) {
		t.Errorf("five times the same code: %v", err)
	}
	s.newCode = func() (string, error) { return "", errBoom }
	want(t, open(s, ask("ann", "")), errBoom)

	// Somebody else writes the code between our read and our commit.
	db, s, _, _ := fixture(t)
	race := &raceDB{db, func() {}, codeTries - 1}
	opened(t, NewService(race, s.now), ask("host", ""))
	race.lost = codeTries
	if err := open(NewService(race, s.now), ask("ann", "")); !record.IsAlreadyExists(err) {
		t.Error(err)
	}
}

// failing breaks one kind of call.
type failing struct {
	dal.DB
	query, get, update bool
}

type failingTx struct {
	dal.ReadwriteTransaction
	f failing
}

func (f failing) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	return nil, errBoom
}

func (f failing) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, failingTx{tx, f})
	}, opts...)
}

func (f failingTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if f.f.query {
		return nil, errBoom
	}
	return f.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

func (f failingTx) Get(ctx context.Context, r record.Record) error {
	if f.f.get {
		return errBoom
	}
	return f.ReadwriteTransaction.Get(ctx, r)
}

func (f failingTx) Update(ctx context.Context, key *record.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if f.f.update {
		return errBoom
	}
	return f.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

func TestDatabaseFailures(t *testing.T) {
	ctx := context.Background()
	db, s, _, _ := fixture(t)
	code := opened(t, s, ask("host", "")).ID
	for _, f := range []failing{{DB: db, query: true}, {DB: db, get: true}, {DB: db, update: true}} {
		broken := NewService(f, s.now)
		want(t, open(broken, ask("host", code)), errBoom)
		if f.get {
			continue
		}
		want(t, broken.End(ctx, room, ""), errBoom)
		_, err := broken.List(ctx, room, "")
		want(t, err, errBoom)
	}
	if got := stateOf(t, s, ""); !strings.HasSuffix(got, "host works 0/3") || strings.Contains(got, ",") {
		t.Error(got)
	}
}

// Two tabs of one player, and two players, at the same moment.
func TestOpenAtTheSameMoment(t *testing.T) {
	for range 30 {
		_, s, _, _ := fixture(t)
		var ids [3]string
		var wg sync.WaitGroup
		for i, inviter := range []string{"host", "host", "ann"} {
			wg.Go(func() { ids[i] = opened(t, s, ask(inviter, "")).ID })
		}
		wg.Wait()
		if ids[0] != ids[1] || ids[0] == ids[2] {
			t.Fatalf("codes %v", ids)
		}
	}
}

// Owner, 2027-01-01: "relatively short, under 10 for sure".
func TestCodesAreShort(t *testing.T) {
	if dbo4invitus.RoomCodeLength > dbo4invitus.MaxVisibleCodeLength || dbo4invitus.MaxVisibleCodeLength >= 10 {
		t.Error("people must type too much")
	}
	_, s, _, _ := fixture(t)
	if id := opened(t, s, ask("host", "")).ID; len(id) > dbo4invitus.MaxVisibleCodeLength {
		t.Errorf("%s is too long", id)
	}
}
