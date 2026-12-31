package roomcode4invitus

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatmemdb"
)

const code = "K7M4PX"

var (
	t0      = time.Date(2027, 1, 1, 18, 0, 0, 1234, time.UTC)
	room    = Room{dbo4invitus.TargetTypeHextlersRoom, "game"}
	errBoom = errors.New("boom")
)

// brokenDB fails every read.
type brokenDB struct{ dal.DB }

func (brokenDB) Get(context.Context, record.Record) error { return errBoom }

func (d brokenDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, brokenTx{tx})
	}, opts...)
}

type brokenTx struct{ dal.ReadwriteTransaction }

func (brokenTx) Get(context.Context, record.Record) error { return errBoom }

func fixture(t *testing.T) (dal.DB, *Service, *time.Time, CreateRequest) {
	t.Helper()
	db, err := firestorepolicy.ProtectRootCollections(sneatmemdb.New())
	if err != nil {
		t.Fatal(err)
	}
	now := t0
	return db, NewService(db, func() time.Time { return now }), &now, CreateRequest{
		Room: room, Code: code, HostUserID: "host", Limit: 3, Expires: t0.Add(time.Hour),
		Client: dbmodels.RemoteClientInfo{HostOrApp: "hextlers", RemoteAddr: "room-server"},
	}
}

func stored(t *testing.T, db dal.DB) dbo4invitus.InviteDbo {
	t.Helper()
	entry := facade4invitus.NewMassInviteEntry(code)
	if err := db.Get(context.Background(), entry.Record); err != nil {
		t.Fatal(err)
	}
	return *entry.Data
}

func want(t *testing.T, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("got %v, want %v", err, target)
	}
}

func TestLifeOfARoomCode(t *testing.T) {
	ctx := context.Background()
	db, s, now, request := fixture(t)
	first, err := s.Create(ctx, request)
	want(t, err, nil)
	if first.ID != code || first.Key.String() != "ext/invitus/invites/K7M4PX" {
		t.Fatalf("stored at %s", first.Key)
	}
	raw, _ := json.Marshal(stored(t, db))
	t.Logf("%s", raw)

	*now = t0.Add(time.Minute)
	again, err := s.Create(ctx, request)
	want(t, err, nil)
	if !again.Data.CreatedAt.Equal(first.Data.CreatedAt) {
		t.Fatal("a repeated request wrote the invite again")
	}
	for name, change := range map[string]func(*CreateRequest){
		"room":   func(r *CreateRequest) { r.Room.ID = "other" },
		"host":   func(r *CreateRequest) { r.HostUserID = "other" },
		"limit":  func(r *CreateRequest) { r.Limit = 2 },
		"expiry": func(r *CreateRequest) { r.Expires = r.Expires.Add(time.Second) },
	} {
		other := request
		change(&other)
		if _, err := s.Create(ctx, other); !errors.Is(err, ErrTaken) {
			t.Fatalf("another %s took the code over: %v", name, err)
		}
	}

	found, err := s.Find(ctx, room.TargetType, code)
	want(t, err, nil)
	if found.Data.TargetIDs[0] != room.ID {
		t.Fatal("the code led to another room")
	}
	for accepted, stays := range map[int]int{2: 2} {
		want(t, s.CountAccepted(ctx, room, code, accepted), nil)
		want(t, s.CountAccepted(ctx, room, code, 1), nil)
		if got := stored(t, db).AcceptedCount; got != stays {
			t.Fatalf("accepted %d", got)
		}
	}
	want(t, s.CountAccepted(ctx, room, code, 9), nil)
	if got := stored(t, db); got.AcceptedCount != 3 || got.AcceptedByUserIDs != nil || got.Status != dbo4invitus.InviteStatusPending {
		t.Fatal("the count passed the limit or named someone")
	}

	other := Room{room.TargetType, "other"}
	want(t, s.Revoke(ctx, other, code), ErrUnknown)
	want(t, s.CountAccepted(ctx, other, code, 1), ErrUnknown)
	want(t, s.Revoke(ctx, room, code), nil)
	revoked := stored(t, db).Revoked
	*now = t0.Add(2 * time.Minute)
	want(t, s.Revoke(ctx, room, code), nil)
	if got := stored(t, db); !got.Revoked.Equal(revoked) || got.Status != dbo4invitus.InviteStatusRevoked {
		t.Fatal("a second revocation changed the first")
	}
	_, err = s.Find(ctx, room.TargetType, code)
	want(t, err, ErrUnknown)
	if again, err = s.Create(ctx, request); err != nil || again.Data.Status != dbo4invitus.InviteStatusRevoked {
		t.Fatal("a repeated request revived a revoked code")
	}
}

func TestRefusals(t *testing.T) {
	ctx := context.Background()
	db, s, now, request := fixture(t)
	bad := request
	bad.Code = "short"
	_, err := s.Create(ctx, bad)
	want(t, err, ErrUnknown)
	bad = request
	bad.Room.TargetType = dbo4invitus.TargetTypeReferral
	_, err = s.Create(ctx, bad)
	want(t, err, ErrUnknown)
	bad = request
	bad.Limit = 0
	if _, err = s.Create(ctx, bad); err == nil {
		t.Fatal("created an unlimited code")
	}
	for _, unknown := range []string{"short", "222222"} {
		_, err = s.Find(ctx, room.TargetType, unknown)
		want(t, err, ErrUnknown)
		want(t, s.Revoke(ctx, room, unknown), ErrUnknown)
	}
	_, err = s.Create(ctx, request)
	want(t, err, nil)
	_, err = s.Find(ctx, dbo4invitus.TargetTypeReferral, code)
	want(t, err, ErrUnknown)
	*now = request.Expires
	_, err = s.Find(ctx, room.TargetType, code)
	want(t, err, ErrUnknown)

	broken := NewService(brokenDB{db}, nil)
	_, err = broken.Find(ctx, room.TargetType, code)
	want(t, err, errBoom)
	_, err = broken.Create(ctx, request)
	want(t, err, errBoom)
	want(t, broken.Revoke(ctx, room, code), errBoom)

	defer func() {
		if recover() == nil {
			t.Fatal("no panic without a database")
		}
	}()
	NewService(nil, nil)
}
