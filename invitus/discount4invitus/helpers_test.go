package discount4invitus

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

var (
	testKey = []byte(strings.Repeat("k", 32))
	t0      = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	errBoom = errors.New("boom")
)

func remote() dbmodels.RemoteClientInfo {
	return dbmodels.RemoteClientInfo{HostOrApp: "amastage", RemoteAddr: "server"}
}

func noRemote() dbmodels.RemoteClientInfo { return dbmodels.RemoteClientInfo{} }

type testUser struct{ id string }

func (u testUser) GetUserID() string { return u.id }

// faults injects errors into a database by operation and key.
type faults struct {
	get, set, insert func(*record.Key) error
	query            error
}

func (f *faults) check(fn func(*record.Key) error, key *record.Key) error {
	if f == nil || fn == nil {
		return nil
	}
	return fn(key)
}

type faultDB struct {
	dal.DB
	f *faults
}

func (d faultDB) Get(ctx context.Context, r record.Record) error {
	if err := d.f.check(d.f.get, r.Key()); err != nil {
		return err
	}
	return d.DB.Get(ctx, r)
}

func (d faultDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if d.f.query != nil {
		return nil, d.f.query
	}
	return d.DB.ExecuteQueryToRecordsReader(ctx, q)
}

func (d faultDB) RunReadwriteTransaction(ctx context.Context, fn dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return fn(ctx, faultTx{ReadwriteTransaction: tx, f: d.f})
	}, opts...)
}

type faultTx struct {
	dal.ReadwriteTransaction
	f *faults
}

func (t faultTx) Get(ctx context.Context, r record.Record) error {
	if err := t.f.check(t.f.get, r.Key()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Get(ctx, r)
}

func (t faultTx) Set(ctx context.Context, r record.Record) error {
	if err := t.f.check(t.f.set, r.Key()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Set(ctx, r)
}

func (t faultTx) Insert(ctx context.Context, r record.Record, opts ...dal.InsertOption) error {
	if err := t.f.check(t.f.insert, r.Key()); err != nil {
		return err
	}
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t faultTx) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if t.f.query != nil {
		return nil, t.f.query
	}
	return t.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, q)
}

// failOn fails every operation whose key path contains part.
func failOn(part string) func(*record.Key) error {
	return func(k *record.Key) error {
		if strings.Contains(k.String(), part) {
			return errBoom
		}
		return nil
	}
}

// env is one test's database, clock and service.
type env struct {
	t        *testing.T
	ctx      context.Context
	db       dal.DB
	f        *faults
	now      time.Time
	svc      *Service
	enqueued []string
	enqErr   error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx, raw := sneatcoretesting.ContextWithMemoryDB(context.Background())
	protected, err := firestorepolicy.ProtectRootCollections(raw)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, f: &faults{}, now: t0}
	e.db = faultDB{DB: protected, f: e.f}
	e.ctx = facade.WithSneatDB(ctx, e.db)
	e.svc, err = NewService(Config{
		IDKey: testKey,
		Now:   func() time.Time { return e.now },
		EnqueueCount: func(_ context.Context, codeID, key string, delay time.Duration) error {
			e.enqueued = append(e.enqueued, key+"|"+delay.String())
			return e.enqErr
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) user(uid string) facade.ContextWithUser {
	return facade.NewContextWithUser(e.ctx, testUser{id: uid})
}

func (e *env) tx(fn func(ctx context.Context, tx dal.ReadwriteTransaction) error) error {
	return e.db.RunReadwriteTransaction(e.ctx, fn)
}

func (e *env) invite(id string) *dbo4invitus.InviteDbo {
	e.t.Helper()
	entry := facade4invitus.NewMassInviteEntry(id)
	if err := e.db.Get(e.ctx, entry.Record); err != nil {
		e.t.Fatalf("read invite %s: %v", id, err)
	}
	return entry.Data
}

func (e *env) codeClaim(codeID, uid string) *dbo4invitus.CodeClaim {
	e.t.Helper()
	c := new(dbo4invitus.CodeClaim)
	if err := e.db.Get(e.ctx, record.NewRecordWithData(CodeClaimKey(codeID, uid), c)); err != nil {
		e.t.Fatalf("read code claim: %v", err)
	}
	return c
}

func (e *env) seed(id string, invite dbo4invitus.InviteDbo) {
	e.t.Helper()
	if err := e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, facade4invitus.NewMassInviteEntryWithDbo(id, &invite).Record)
	}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) mintVoucher(uid string) string {
	e.t.Helper()
	entry, err := e.svc.MintVoucher(e.user(uid), dbo4invitus.AMAStageProductID, remote)
	if err != nil {
		e.t.Fatal(err)
	}
	return entry.ID
}

func (e *env) createCode(uid, source string) string {
	e.t.Helper()
	entry, err := e.svc.CreateDiscountCode(e.user(uid), dbo4invitus.AMAStageProductID, source, remote)
	if err != nil {
		e.t.Fatal(err)
	}
	return entry.ID
}

// read runs ReadFirstDiscountTx in its own transaction.
func (e *env) read(payer, codeID string) *FirstDiscountState {
	e.t.Helper()
	var st *FirstDiscountState
	if err := e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		st, err = e.svc.ReadFirstDiscountTx(ctx, tx, dbo4invitus.AMAStageProductID, payer, codeID)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
	return st
}

// step reads and applies one write in one transaction, as a checkout does.
func (e *env) step(payer, codeID string, apply func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error) (*FirstDiscountState, error) {
	var st *FirstDiscountState
	err := e.tx(func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		if st, err = e.svc.ReadFirstDiscountTx(ctx, tx, dbo4invitus.AMAStageProductID, payer, codeID); err != nil {
			return err
		}
		return apply(ctx, tx, st)
	})
	return st, err
}

func (e *env) reserve(payer, codeID string, claim dbo4invitus.DiscountClaim) (*FirstDiscountState, error) {
	return e.step(payer, codeID, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		return e.svc.ReserveFirstDiscount(ctx, tx, st, claim)
	})
}

func (e *env) consume(payer, codeID string, claim dbo4invitus.DiscountClaim, at time.Time) (*FirstDiscountState, error) {
	return e.step(payer, codeID, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		return e.svc.ConsumeFirstDiscount(ctx, tx, st, claim, at)
	})
}

func (e *env) release(payer, codeID string, claim dbo4invitus.DiscountClaim, at time.Time) (*FirstDiscountState, error) {
	return e.step(payer, codeID, func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState) error {
		return e.svc.ReleaseFirstDiscount(ctx, tx, st, claim, at)
	})
}

func claimFor(kind, codeID, referrer, payer, chargeRef string, at time.Time) dbo4invitus.DiscountClaim {
	off := int64(1500)
	if kind == dbo4invitus.DiscountKindCode {
		off = 1000
	}
	return dbo4invitus.DiscountClaim{
		Kind: kind, CodeID: codeID, ReferrerUserID: referrer, PayerUserID: payer,
		Channel: dbo4invitus.DiscountChannel{Platform: "youtube", ChannelID: "UC" + payer}, SpaceID: "sp-" + payer,
		AmountOffMinor: off, ListMinor: 2900, PaidMinor: 2900 - off, Units: 1,
		Rail: dbo4invitus.DiscountRailDirect, ChargeRef: chargeRef, Status: dbo4invitus.DiscountClaimReserved,
		ReservedAt: at, ExpiresAt: at.Add(30 * time.Minute),
	}
}

// seqReader returns its chunks in turn, repeating the last.
type seqReader struct {
	chunks [][]byte
	i      int
}

func (r *seqReader) Read(p []byte) (int, error) {
	chunk := r.chunks[min(r.i, len(r.chunks)-1)]
	r.i++
	return bytes.NewReader(chunk).Read(p)
}

// noDBUser is a user context whose database provider fails.
func noDBUser(uid string) facade.ContextWithUser {
	return facade.NewContextWithUser(noDBCtx(), testUser{id: uid})
}

func noDBCtx() context.Context {
	return facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) { return nil, errBoom })
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errBoom }
