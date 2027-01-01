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

// restart is the wish to share again after the player ended the code.
func restart(inviter, ended string) OpenRequest {
	request := ask(inviter, "")
	request.Restarted = ended
	return request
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
	look(Expired)
	want(t, s.End(ctx, room, ""), nil)
	*now = t0 // on a server whose clock is behind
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
	both := restart("host", "222222")
	both.Replaced = "222222"
	if err := open(s, both); err == nil || errors.Is(err, ErrUnknown) {
		t.Error("two wishes at once:", err)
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
	if got := opened(t, s, restart("host", "222223")); got.ID != "222224" { // sharing again is a new wish
		t.Fatal(got.ID)
	}
}

// After the player ended sharing, no request from before makes a code, whatever
// it was and however often it comes. Each answers with the code that works, or
// with ErrEnded and the newest code.
func TestLateRepeatsNeverShareAgain(t *testing.T) {
	ctx := context.Background()
	_, s, _, _ := fixture(t) // the clock stands still, so only Open orders the codes
	numbered(s)
	var before []OpenRequest
	repeat := func(newest string, works bool) {
		t.Helper()
		for range 2 {
			for _, request := range before {
				request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
				got, err := s.Open(ctx, request)
				if got.ID != newest || works && (err != nil || got.State != Works) || !works && (!errors.Is(err, ErrEnded) || got.State != Ended) {
					t.Fatalf("replaced %q, restarted %q: %s %s %v, want %s", request.Replaced, request.Restarted, got.ID, got.State, err, newest)
				}
			}
		}
	}
	send := func(request OpenRequest, id string) {
		t.Helper()
		if got := opened(t, s, request); got.ID != id || got.State != Works {
			t.Fatalf("%s %s, want %s", got.ID, got.State, id)
		}
		before = append(before, request)
		repeat(id, true)
	}
	send(ask("host", ""), "222222")
	for i := range 3 {
		first, second, third := codeAt(2*i), codeAt(2*i+1), codeAt(2*i+2)
		send(ask("host", first), second)
		want(t, s.End(ctx, room, "host"), nil)
		repeat(second, false)
		send(restart("host", second), third)
	}
	// While a code works, a wish to restart an older one changes nothing.
	if got := opened(t, s, restart("host", codeAt(0))); got.ID != codeAt(6) {
		t.Fatal(got.ID)
	}
	want(t, open(s, restart("ann", codeAt(0))), ErrUnknown)
	want(t, open(s, restart("host", "333333")), ErrUnknown)
}

func codeAt(n int) string { return "22222" + dbo4invitus.RoomCodeLetters[n:n+1] }

// A player whose code has expired can share again too.
func TestRestartAfterTheExpiry(t *testing.T) {
	_, s, now, _ := fixture(t)
	numbered(s)
	code := opened(t, s, ask("host", "")).ID
	*now = t0.Add(time.Hour)
	later := func(request OpenRequest) OpenRequest {
		request.Expires = t0.Add(2 * time.Hour)
		request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
		return request
	}
	for _, request := range []OpenRequest{ask("host", ""), ask("host", code)} {
		if got, err := s.Open(context.Background(), later(request)); !errors.Is(err, ErrEnded) || got.ID != code || got.State != Expired {
			t.Fatalf("%s %s %v", got.ID, got.State, err)
		}
	}
	if got := opened(t, s, later(restart("host", code))); got.ID != "222223" || got.State != Works {
		t.Fatal(got.ID, got.State)
	}
}

// The first answer was lost, and the same request comes after its expiry.
func TestRepeatAfterTheExpiry(t *testing.T) {
	_, s, now, _ := fixture(t)
	code := opened(t, s, ask("host", "")).ID
	*now = t0.Add(time.Hour)
	request := ask("host", "")
	request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
	if got, err := s.Open(context.Background(), request); !errors.Is(err, ErrEnded) || got.ID != code || got.State != Expired {
		t.Fatalf("%s %s %v", got.ID, got.State, err)
	}
	request.InviterUserID = "" // not everybody's codes
	if got, err := s.Open(context.Background(), request); err == nil || errors.Is(err, ErrEnded) || got.ID != "" {
		t.Fatalf("%s %v", got.ID, err)
	}
}

// The code has expired for one server and not yet for the other, where the
// player shares again. It ends there, so the next End is the last word.
func TestRestartWithAnotherClock(t *testing.T) {
	ctx := context.Background()
	_, s, _, _ := fixture(t)
	numbered(s)
	first := opened(t, s, ask("host", "")).ID
	again := restart("host", first)
	again.RestartedState = Expired
	for range 2 {
		if got := opened(t, s, again); got.ID != codeAt(1) {
			t.Fatal(got.ID)
		}
	}
	if got := stateOf(t, s, ""); got != "2 host ended 0/3, 3 host works 0/3" {
		t.Fatal(got)
	}
	want(t, s.End(ctx, room, "host"), nil)
	want(t, open(s, again), ErrEnded)

	// The player saw the second code expired, and ended it before the request came.
	again.Restarted = codeAt(1)
	want(t, open(s, again), ErrEnded)
	again.RestartedState = Ended // now they have seen that, and share again
	if got := opened(t, s, again); got.ID != codeAt(2) {
		t.Fatal(got.ID)
	}
}

// Another server's clock is behind. The next code is still the newest.
func TestNewestCodeWithAnotherClock(t *testing.T) {
	_, s, now, _ := fixture(t)
	numbered(s)
	first := opened(t, s, ask("host", "")).ID
	*now = t0.Add(-time.Minute)
	second := opened(t, s, ask("host", first))
	want(t, s.End(context.Background(), room, ""), nil)
	*now = t0.Add(time.Minute)
	want(t, open(s, restart("host", first)), ErrEnded)
	if got := opened(t, s, restart("host", second.ID)); got.ID != codeAt(2) {
		t.Fatal(got.ID)
	}
}

// A full code is the player's code until they replace or end it.
func TestFullCodeStays(t *testing.T) {
	ctx := context.Background()
	_, s, _, _ := fixture(t)
	numbered(s)
	full := opened(t, s, ask("host", "")).ID
	want(t, s.Joined(ctx, room, full, 3), nil)
	if got := opened(t, s, ask("host", "")); got.ID != full || got.State != Full {
		t.Fatal(got.ID, got.State)
	}
	if got := opened(t, s, ask("host", full)); got.ID == full || got.State != Works {
		t.Fatal(got.ID, got.State)
	}
	if got := stateOf(t, s, ""); got != "2 host ended 3/3, 3 host works 0/3" {
		t.Fatal(got)
	}
}

// slow lets time pass after a transaction.
type slow struct {
	dal.DB
	after func()
}

func (d slow) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	defer d.after()
	return d.DB.RunReadwriteTransaction(ctx, fn, opts...)
}

// The time of the request runs out while the database works.
func TestCodeExpiresWhileOpening(t *testing.T) {
	db, s, now, _ := fixture(t)
	first := opened(t, s, ask("host", "")).ID
	s.newCode = func() (string, error) {
		*now = t0.Add(time.Minute)
		return "222222", nil
	}
	soon := ask("host", first)
	soon.Expires = t0.Add(time.Minute)
	if err := open(s, soon); err == nil {
		t.Error("stored a dead code")
	}
	if got := stateOf(t, s, ""); !strings.HasSuffix(got, "host works 0/3") || strings.Contains(got, ",") {
		t.Error(got)
	}
	*now = t0
	late := NewService(slow{db, func() { *now = t0.Add(time.Hour) }}, s.now)
	for _, inviter := range []string{"ann", "host"} { // a new code, and one from before
		*now = t0
		request := ask(inviter, "")
		request.Client.HostOrApp, request.Client.RemoteAddr = "hextlers", "room-server"
		if got, err := late.Open(context.Background(), request); !errors.Is(err, ErrEnded) || got.State != Expired || got.ID == "" {
			t.Errorf("%s: %s %s %v", inviter, got.ID, got.State, err)
		}
	}
}

// What is no room has no codes, and nobody asks the database about it.
func TestNoRoom(t *testing.T) {
	ctx := context.Background()
	s := NewService(unasked{}, nil)
	for _, other := range []Room{{}, {room.TargetType, ""}, {"", room.ID}, {dbo4invitus.TargetTypeReferral, room.ID}} {
		_, err := s.List(ctx, other, "")
		want(t, err, ErrUnknown)
		want(t, s.End(ctx, other, ""), ErrUnknown)
		request := ask("host", "")
		request.Room = other
		want(t, open(s, request), ErrUnknown)
	}
}

// unasked panics at every call.
type unasked struct{ dal.DB }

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
