package facade4wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type providerPrepare func(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error)

func (f providerPrepare) Prepare(c context.Context, r dal.ReadSession, v ProviderWalletFacts) (ProviderWalletPlan, error) {
	return f(c, r, v)
}

type providerOrderDB struct {
	dal.DB
	userUpdates   int
	reads, writes int
}
type providerOrderTx struct {
	dal.ReadwriteTransaction
	db          *providerOrderDB
	written     bool
	userUpdates int
}

var errProviderOrder = errors.New("test detected native read after write")

func (db *providerOrderDB) RunReadwriteTransaction(c context.Context, w dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(c, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return w(c, &providerOrderTx{ReadwriteTransaction: tx, db: db})
	}, opts...)
}
func (t *providerOrderTx) Get(c context.Context, r record.Record) error {
	if t.written {
		return errProviderOrder
	}
	t.db.reads++
	return t.ReadwriteTransaction.Get(c, r)
}
func (t *providerOrderTx) Exists(c context.Context, k *record.Key) (bool, error) {
	if t.written {
		return false, errProviderOrder
	}
	t.db.reads++
	return t.ReadwriteTransaction.Exists(c, k)
}
func (t *providerOrderTx) Insert(c context.Context, r record.Record, o ...dal.InsertOption) error {
	t.written = true
	t.db.writes++
	return t.ReadwriteTransaction.Insert(c, r, o...)
}
func (t *providerOrderTx) Set(c context.Context, r record.Record) error {
	t.written = true
	t.db.writes++
	return t.ReadwriteTransaction.Set(c, r)
}
func (t *providerOrderTx) Update(c context.Context, k *record.Key, u []update.Update, p ...dal.Precondition) error {
	t.written = true
	t.db.writes++
	if k.Collection() == dbo4userus.NewUserEntry("probe").Key.Collection() {
		t.db.userUpdates++
		t.userUpdates++
		if t.userUpdates > 1 {
			return fmt.Errorf("multiple final user updates in one attempt")
		}
	}
	return t.ReadwriteTransaction.Update(c, k, u, p...)
}

type providerProjectionFixture struct {
	Evidence []byte `firestore:"evidence"`
	Returned int    `firestore:"returned"`
	Deferred bool   `firestore:"deferred"`
}

func providerProjectionKey(user, event string) *record.Key {
	return record.NewKeyWithParentAndID(dal4wallet.NewProviderWalletStateKey(user, "fixture"), "testProviderProjection", event)
}

// The fixture supplies explicit admitted native amounts, not a replacement
// Paymentus planner. Its extra projection document proves same-transaction
// participant reads/writes and exact stored event evidence on replay.
func providerExplicitPlan(t *testing.T, amount, clawback int) providerPrepare {
	t.Helper()
	return func(c context.Context, reads dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		if _, ok := reads.(dal.WriteSession); ok {
			t.Fatal("read participant received writes")
		}
		key := f.Request.EventKey
		if f.DeferredEvent != nil && f.Request.Action == dbo4wallet.ProviderWalletOutflow {
			key = f.DeferredEvent.Key
		}
		projection := record.NewRecordWithData(providerProjectionKey(f.Request.Source.CustomerID, key), new(providerProjectionFixture))
		if err := reads.Get(c, projection); err != nil && !record.IsNotFound(err) {
			return ProviderWalletPlan{}, err
		}
		a, k := amount, clawback
		proof, err := json.Marshal(struct {
			Key                      string
			Before, Amount, Clawback int
		}{key, f.State.Returned, a, k})
		if err != nil {
			return ProviderWalletPlan{}, err
		}
		if f.StoredEvent != nil && f.StoredEvent.Status == dbo4wallet.ProviderWalletApplied {
			a = f.StoredEvent.Amount
			k = f.StoredEvent.Clawback
			proof = append([]byte(nil), f.StoredEvent.Evidence...)
		}
		if f.StoredEvent != nil && f.StoredEvent.Status == dbo4wallet.ProviderWalletDeferred && f.Outflow == nil {
			proof = append([]byte(nil), f.StoredEvent.Evidence...)
		}
		return ProviderWalletPlan{ReturnAmount: a, ClawbackAmount: k, Evidence: proof, Commit: func(c context.Context, writes dal.WriteSession, out ProviderWalletOutcome) error {
			if _, ok := writes.(dal.ReadSession); ok {
				t.Fatal("write participant received reads")
			}
			v := &providerProjectionFixture{Evidence: append([]byte(nil), out.Event.Evidence...), Returned: out.State.Returned, Deferred: out.Deferred}
			return writes.Set(c, record.NewRecordWithData(projection.Key(), v))
		}}, nil
	}
}

func providerRequest(user string) ProviderWalletRequest {
	s := dbo4wallet.ProviderWalletSource{CustomerID: user, Currency: "committedme:EUR", OutflowKey: "dispute:fixture:out", OutflowRef: "wallet_chargeback:fixture", OutflowOperation: "dispute_withdrawal", Amount: 100, FullReturnKey: "dispute:fixture:in", CorrectionKey: "absorption-reversed:fixture"}
	return ProviderWalletRequest{Source: s, Action: dbo4wallet.ProviderWalletOutflow, EventKey: s.OutflowKey}
}
func providerRun(t *testing.T, db dal.DB, req ProviderWalletRequest, amount, clawback int) ProviderWalletOutcome {
	t.Helper()
	out, err := ExecuteProviderWallet(invoiceContext(db, req.Source.CustomerID), req, providerExplicitPlan(t, amount, clawback))
	if err != nil {
		t.Fatalf("native %s/%s: %v", req.Action, req.EventKey, err)
	}
	return out
}
func providerPersistedState(t *testing.T, db dal.DB, req ProviderWalletRequest) dbo4wallet.ProviderWalletState {
	t.Helper()
	v := new(dbo4wallet.ProviderWalletState)
	if err := db.Get(t.Context(), record.NewRecordWithData(dal4wallet.NewProviderWalletStateKey(req.Source.CustomerID, req.Source.OutflowKey), v)); err != nil {
		t.Fatal(err)
	}
	return *v
}
func providerFull(req ProviderWalletRequest) ProviderWalletRequest {
	req.Action = dbo4wallet.ProviderWalletFullReturn
	req.EventKey = req.Source.FullReturnKey
	req.TargetReturned = req.Source.Amount
	return req
}
func providerBank(req ProviderWalletRequest, total int) ProviderWalletRequest {
	req.Action = dbo4wallet.ProviderWalletBankTranche
	req.TargetReturned = total
	req.EventKey = fmt.Sprintf("%s:returned:%d", req.Source.FullReturnKey, total)
	return req
}
func providerAbsorb(req ProviderWalletRequest, seq int) ProviderWalletRequest {
	req.Action = dbo4wallet.ProviderWalletAbsorption
	req.EventKey = "cm:wallet_withdrawal_absorbed:" + req.Source.OutflowRef
	req.ExpectedSeq = &seq
	return req
}

func TestProviderWalletFullReturnAndDeferredOrders(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprint(early), func(t *testing.T) {
			providerFullOrders(t, sneatcoretesting.NewMemoryDB(), fmt.Sprint("provider-order-", early), early)
		})
	}
}
func providerFullOrders(t *testing.T, db dal.DB, user string, early bool) {
	t.Helper()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	seedInvoiceUser(t, db, user)
	req := providerRequest(user)
	initPersistedWallet(t, db, user, req.Source.Currency, 20, 10, 123, 7, 1000, 0)
	ordered := &providerOrderDB{DB: db}
	full := providerFull(req)
	if early {
		out := providerRun(t, ordered, full, 0, 0)
		if !out.Deferred || out.Replayed || len(out.Moves) != 0 {
			t.Fatalf("early return moved money %+v", out)
		}
		before := readPersistedUserWallet(t, db, user, req.Source.Currency)
		if before.Balance != 20 || before.CashIn != 123 || before.CashOut != 7 || before.Seq != 0 || ordered.userUpdates != 0 {
			t.Fatalf("deferred changed wallet %+v", before)
		}
		replay := providerRun(t, ordered, full, 0, 0)
		if !replay.Replayed || !replay.Deferred {
			t.Fatal("deferred replay lost exact disposition")
		}
		out = providerRun(t, ordered, req, 100, 0)
		if len(out.Moves) != 2 || out.Event.ReturnRowID == "" {
			t.Fatalf("outflow did not consume deferred in same execution %+v", out)
		}
	} else {
		providerRun(t, ordered, req, 0, 0)
		providerRun(t, ordered, full, 100, 0)
	}
	item := readPersistedUserWallet(t, db, user, req.Source.Currency)
	want := dbo4wallet.WalletItem{Balance: 20, Held: 10, CashIn: 223, CashOut: 107, OverdraftLimit: 1000, Seq: 2}
	if item != want {
		t.Fatalf("gross money identity %+v, want %+v", item, want)
	}
	if ordered.userUpdates != map[bool]int{true: 1, false: 2}[early] {
		t.Fatalf("final user updates %d", ordered.userUpdates)
	}
	event := new(dbo4wallet.ProviderWalletEvent)
	if err := db.Get(t.Context(), record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(user, full.EventKey), event)); err != nil {
		t.Fatal(err)
	}
	if event.Status != dbo4wallet.ProviderWalletApplied || event.Amount != 100 || event.AfterReturned != 100 || len(event.Evidence) == 0 || (early && len(event.DeferredEvidence) == 0) {
		t.Fatalf("durable event %+v", event)
	}
	historical, err := GetUserWalletMove(invoiceContext(db, user), full.EventKey)
	if err != nil {
		t.Fatal(err)
	}
	wantResult := dbo4wallet.WalletMoveResult{Balance: 20, Held: 10, Available: 10, CashIn: 223, CashOut: 107, Seq: 2, Recovered: 80}
	if historical.Data.Result == nil || *historical.Data.Result != wantResult {
		t.Fatalf("complete historical result %+v", historical.Data.Result)
	}
	provider := WalletMoveRequest{Currency: req.Source.Currency, Amount: 5, IdempotencyKey: "later-provider", Operation: "dispute_withdrawal"}
	if _, err = RecordProviderOutflow(invoiceContext(db, user), provider); err != nil {
		t.Fatal(err)
	}
	replay := providerRun(t, ordered, full, 0, 0)
	if !replay.Replayed || replay.Event.Amount != 100 || len(replay.Moves) != 1 || *replay.Moves[0].Data.Result != wantResult {
		t.Fatalf("replay reconstructed current state %+v", replay)
	}
	if got := readPersistedUserWallet(t, db, user, req.Source.Currency); got.Seq != 3 || got.Balance != 15 || got.CashIn != 223 || got.CashOut != 112 {
		t.Fatalf("replay changed later wallet %+v", got)
	}
}

func TestProviderWalletAbsorptionPartialHeldAndFullAlias(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	user := "provider-absorb"
	seedInvoiceUser(t, db, user)
	req := providerRequest(user)
	initPersistedWallet(t, db, user, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
	providerRun(t, db, req, 0, 0)
	absorb := providerAbsorb(req, 1)
	a := providerRun(t, db, absorb, 0, 0)
	if len(a.Moves) != 1 || a.Moves[0].Data.Result.Balance != 100 {
		t.Fatalf("native absorption %+v", a)
	}
	seq := 2
	if _, _, _, err := HoldInUserWallet(invoiceContext(db, user), HoldInUserWalletRequest{Currency: req.Source.Currency, Amount: 140, HoldKey: "earmark", IdempotencyKey: "earmark", AllowOverdraft: true, ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	first := providerBank(req, 40)
	out := providerRun(t, db, first, 40, 0)
	if out.State.Returned != 40 || out.State.ClawedBack != 0 || len(out.Moves) != 1 {
		t.Fatalf("first held return %+v", out)
	}
	second := providerBank(req, 100)
	out = providerRun(t, db, second, 60, 60)
	if out.State.Returned != 100 || out.State.ClawedBack != 60 || len(out.Moves) != 2 {
		t.Fatalf("second capped pair %+v", out)
	}
	w := readPersistedUserWallet(t, db, user, req.Source.Currency)
	if w.Balance != 140 || w.Held != 140 || w.CashIn != 200 || w.CashOut != 100 || w.Seq != 6 {
		t.Fatalf("held money/loss revisited %+v", w)
	}
	gross := out.Moves[0].Data.Result
	correction := out.Moves[1].Data.Result
	if gross.Balance != 200 || gross.Available != 60 || gross.Seq != 5 || correction.Balance != 140 || correction.Available != 0 || correction.Seq != 6 || gross.CashIn != 200 || correction.CashIn != 200 {
		t.Fatalf("pair historical snapshots %+v %+v", gross, correction)
	}
	snapshot := w
	again := providerRun(t, db, first, 0, 0)
	if !again.Replayed || again.Moves[0].Data.Result.Seq != 4 {
		t.Fatalf("older tranche replay %+v", again)
	}
	alias := providerRun(t, db, providerFull(req), 0, 0)
	if !alias.Replayed || alias.Event.AliasOf != second.EventKey {
		t.Fatalf("late full echo did not bind canonical alias %+v", alias)
	}
	if now := readPersistedUserWallet(t, db, user, req.Source.Currency); now != snapshot {
		t.Fatalf("replay changed current wallet %+v", now)
	}
	late := providerAbsorb(req, 6)
	late.EventKey += "#a2"
	if _, err := ExecuteProviderWallet(invoiceContext(db, user), late, providerExplicitPlan(t, 0, 0)); !errors.Is(err, ErrProviderWalletConflict) {
		t.Fatalf("new absorption after returned principal: %v", err)
	}
	if replay := providerRun(t, db, absorb, 0, 0); !replay.Replayed || replay.Moves[0].Data.Result.Seq != 2 {
		t.Fatalf("committed absorption no longer replayed %+v", replay)
	}
}

func TestProviderWalletPairAbortAndProjectionAtomicity(t *testing.T) {
	for _, failure := range []string{"second-row", "index", "projection", "commit"} {
		t.Run(failure, func(t *testing.T) {
			memory := sneatcoretesting.NewMemoryDB()
			registerCommittedMeScope(t)
			t.Cleanup(dbo4wallet.ResetScopeRegistry)
			user := "provider-abort"
			seedInvoiceUser(t, memory, user)
			req := providerRequest(user)
			initPersistedWallet(t, memory, user, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
			providerRun(t, memory, req, 0, 0)
			providerRun(t, memory, providerAbsorb(req, 1), 0, 0)
			db := &stagedFaultDB{DB: memory}
			switch failure {
			case "second-row":
				db.failOnInsertCall = 3
			case "index":
				db.failOnInsertCall = 4
			case "commit":
				db.failOnCommit = true
			}
			full := providerFull(req)
			plan := providerExplicitPlan(t, 100, 100)
			if failure == "projection" {
				base := plan
				plan = func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
					p, e := base(c, r, f)
					p.Commit = func(context.Context, dal.WriteSession, ProviderWalletOutcome) error { return errStagedFault }
					return p, e
				}
			}
			before := readPersistedUserWallet(t, memory, user, req.Source.Currency)
			state := providerPersistedState(t, memory, req)
			out, err := ExecuteProviderWallet(invoiceContext(db, user), full, plan)
			if !errors.Is(err, errStagedFault) || !reflect.DeepEqual(out, ProviderWalletOutcome{}) {
				t.Fatalf("failed pair exposed result %+v %v", out, err)
			}
			assertNoRecordsPersisted(t, memory, db.insertedRecords)
			if got := readPersistedUserWallet(t, memory, user, req.Source.Currency); got != before {
				t.Fatalf("partial user change %+v", got)
			}
			if got := providerPersistedState(t, memory, req); got != state {
				t.Fatalf("partial native source state %+v", got)
			}
			assertRecordNotExists(t, memory, providerProjectionKey(user, full.EventKey))
			assertRecordNotExists(t, memory, dal4wallet.NewProviderWalletEventKey(user, full.EventKey))
		})
	}
}
