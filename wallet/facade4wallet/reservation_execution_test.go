package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type reservationPrepare func(context.Context, dal.ReadTransaction, WalletReservationsRequest, time.Time) (WalletReservationsIntent, error)

func (f reservationPrepare) PrepareWalletReservations(c context.Context, tx dal.ReadTransaction, r WalletReservationsRequest, at time.Time) (WalletReservationsIntent, error) {
	return f(c, tx, r, at)
}

func reservationNativeFixture(t *testing.T) (dal.DB, WalletReservationsRequest) {
	t.Helper()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	db := sneatcoretesting.NewMemoryDB()
	r := WalletReservationsRequest{Mode: "test", CustomerID: "reservation-user", Currency: "committedme:EUR", Scope: "committedme", RequestID: "reserve"}
	seedInvoiceUser(t, db, r.CustomerID)
	recreateReservationAccount(t, db, r.CustomerID)
	initPersistedWallet(t, db, r.CustomerID, r.Currency, 2000, 0, 2000, 0, 1000, 4)
	return db, r
}

// Delete the real native user but leave its wallet extension subcollections,
// then recreate through the actual account-incarnation producer. This models
// Firestore's surviving subdocuments, not a fabricated new continuity string.
func recreateReservationAccount(t *testing.T, db dal.DB, uid string) string {
	t.Helper()
	old := dbo4userus.NewUserEntry(uid)
	if err := db.Get(t.Context(), old.Record); err != nil {
		t.Fatal(err)
	}
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, old.Key) }); err != nil {
		t.Fatal(err)
	}
	var incarnation string
	err := dal4userus.RunUserWorker(invoiceContext(db, uid), false, func(_ facade.ContextWithUser, _ dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		incarnation = params.User.Data.AccountContinuityID
		fresh := *old.Data
		fresh.AccountContinuityID, fresh.Wallet = incarnation, nil
		*params.User.Data = fresh
		params.User.Record.MarkAsChanged()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return incarnation
}

func reservationProjection(r WalletReservationsRequest) *record.Key {
	return record.NewKeyWithParentAndID(reservationReceiptKey(r), "testProduct", "receipt")
}

// Explicit native commands test the owning store. Paymentus planner translation
// is independently tested at composition; this fixture is not a wallet double.
func reservationExplicit(t *testing.T, commands ...WalletReservationCommand) reservationPrepare {
	t.Helper()
	return func(c context.Context, reads dal.ReadTransaction, r WalletReservationsRequest, _ time.Time) (WalletReservationsIntent, error) {
		if _, ok := reads.(dal.WriteSession); ok {
			t.Fatal("prepare received writes")
		}
		if _, err := reads.Exists(c, reservationProjection(r)); err != nil {
			return WalletReservationsIntent{}, err
		}
		return WalletReservationsIntent{Commands: commands, Plan: func(f WalletReservationsFacts) (WalletReservationsPlan, error) {
			return nativeReservationsPlan(r, f, commands)
		}, Commit: func(c context.Context, writes dal.WriteSession, out WalletReservationsOutcome) error {
			if _, ok := writes.(dal.ReadSession); ok {
				t.Fatal("commit received reads")
			}
			return writes.Set(c, record.NewRecordWithData(reservationProjection(r), &struct{ Seq int }{out.Plan.Wallet.Seq}))
		}}, nil
	}
}

func reserveNative(t *testing.T, db dal.DB, r WalletReservationsRequest, commands ...WalletReservationCommand) WalletReservationsOutcome {
	t.Helper()
	out, err := ExecuteWalletReservations(invoiceContext(db, r.CustomerID), r, reservationExplicit(t, commands...))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWalletReservationsOwnRowsPartialSettlementAndImmutableReplay(t *testing.T) {
	db, req := reservationNativeFixture(t)
	ordered := &providerOrderDB{DB: db}
	commands := []WalletReservationCommand{{HoldKey: "one", Action: "reserve", TargetAmount: 500}, {HoldKey: "two", Action: "reserve", TargetAmount: 500}}
	out := reserveNative(t, ordered, req, commands...)
	if out.Plan.Wallet.Balance != 2000 || out.Plan.Wallet.Held != 1000 || out.Plan.Wallet.Seq != 6 || ordered.userUpdates != 1 {
		t.Fatal(out, ordered.userUpdates)
	}
	settle := req
	settle.RequestID = "attended"
	paid := reserveNative(t, ordered, settle, WalletReservationCommand{HoldKey: "one", Action: "settle", ChargeAmount: 100})
	if paid.Plan.Wallet.Balance != 1900 || paid.Plan.Wallet.Held != 500 || paid.Plan.Wallet.CashIn != 2000 || paid.Plan.Wallet.CashOut != 0 || len(paid.Plan.Moves) != 2 || paid.Plan.Moves[1].Operation != dbo4wallet.OpCmHoldRelease || paid.Plan.Moves[1].Amount != 400 {
		t.Fatal(paid)
	}
	for _, m := range paid.Plan.Moves {
		if m.Operation != dbo4wallet.OpCmCharge && m.Operation != dbo4wallet.OpCmHoldRelease {
			t.Fatal("unexpected credit/refund", m)
		}
	}
	before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	replay := reserveNative(t, ordered, req, commands...)
	if !replay.Replayed || replay.At != out.At || !reflect.DeepEqual(replay.Plan, out.Plan) || readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
		t.Fatal(replay)
	}
	commands[0].TargetAmount = 1000
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, reservationExplicit(t, commands...)); !errors.Is(err, ErrWalletReservationConflict) {
		t.Fatal("changed replay accepted", err)
	}
	for i, m := range paid.Plan.Moves {
		markerKey := newWalletIdempotencyKey(req.CustomerID, fmt.Sprintf("reservation:%s:%d", reservationReceiptKey(settle).ID, i))
		marker := new(walletMoveIdempotencyDbo)
		if err := db.Get(t.Context(), record.NewRecordWithData(markerKey, marker)); err != nil {
			t.Fatal(err)
		}
		row := dal4wallet.NewTransactionEntry(req.CustomerID, marker.TransactionID, new(dbo4wallet.WalletTransactionDbo))
		if err := db.Get(t.Context(), row.Record); err != nil || row.Data.Result == nil || row.Data.Seq != m.Result.Seq || row.Data.HoldKey != m.HoldKey || row.Data.PaymentMode != req.Mode {
			t.Fatal(row.Data, err)
		}
	}
}

func TestWalletReservationsEveryWriteFailureRollsBackAllParticipants(t *testing.T) {
	for _, phase := range []string{"hold1", "row1", "marker1", "hold2", "row2", "marker2", "fence", "product", "user", "commit"} {
		t.Run(phase, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			fault := &stagedFaultDB{DB: db}
			// Two hold inserts, then row+marker pairs, fence, product Set,
			// final owning user Update, then transaction commit.
			switch phase {
			case "hold1":
				fault.failOnInsertCall = 1
			case "hold2":
				fault.failOnInsertCall = 2
			case "row1":
				fault.failOnInsertCall = 3
			case "marker1":
				fault.failOnInsertCall = 4
			case "row2":
				fault.failOnInsertCall = 5
			case "marker2":
				fault.failOnInsertCall = 6
			case "fence":
				fault.failOnInsertCall = 7
			case "product":
				fault.failOnSetCall = 1
			case "user":
				fault.failOnUpdateCall = 1
			case "commit":
				fault.failOnCommit = true
			}
			before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			out, err := ExecuteWalletReservations(invoiceContext(fault, req.CustomerID), req, reservationExplicit(t, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}, WalletReservationCommand{HoldKey: "two", Action: "reserve", TargetAmount: 500}))
			if !errors.Is(err, errStagedFault) || !reflect.DeepEqual(out, WalletReservationsOutcome{}) {
				t.Fatal(out, err)
			}
			if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
				t.Fatal("partial wallet committed")
			}
			assertNoRecordsPersisted(t, db, fault.insertedRecords)
			if found, err := db.Exists(t.Context(), reservationProjection(req)); err != nil || found {
				t.Fatal("partial product committed", err)
			}
		})
	}
}

func TestWalletReservationsRetryReauthorizesAndSeesRefundContention(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(fmt.Sprint(revoke), func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			calls, allowed := 0, true
			fault := &stagedFaultDB{DB: db, failOnCommit: true, retryOnFail: true, betweenAttempts: func(d dal.DB) error {
				allowed = !revoke
				_, err := WithdrawFromUserWallet(invoiceContext(d, req.CustomerID), WalletMoveRequest{Currency: req.Currency, Amount: 1600, IdempotencyKey: "competing-refund", Operation: "wallet_refund"})
				return err
			}}
			p := reservationPrepare(func(c context.Context, reads dal.ReadTransaction, r WalletReservationsRequest, at time.Time) (WalletReservationsIntent, error) {
				calls++
				if !allowed {
					return WalletReservationsIntent{}, errInjectedReservationAuthority
				}
				return reservationExplicit(t, WalletReservationCommand{HoldKey: "session", Action: "reserve", TargetAmount: 500})(c, reads, r, at)
			})
			_, err := ExecuteWalletReservations(invoiceContext(fault, req.CustomerID), req, p)
			if calls != 2 || (revoke && !errors.Is(err, errInjectedReservationAuthority)) || (!revoke && !errors.Is(err, dbo4wallet.ErrInsufficientAvailable)) {
				t.Fatal(calls, err)
			}
			w := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			if w.Balance != 400 || w.Held != 0 || w.CashOut != 1600 || w.Seq != 5 {
				t.Fatal(w)
			}
			if found, _ := db.Exists(t.Context(), reservationReceiptKey(req)); found {
				t.Fatal("failed retry left receipt")
			}
		})
	}
}

var errInjectedReservationAuthority = errors.New("current product authority revoked")

func TestWalletReservationsRefusesForeignHoldOverflowAndUnfundedBatch(t *testing.T) {
	for _, reason := range []string{"foreign-currency", "foreign-scope", "sequence", "underflow", "unfunded", "duplicate", "unregistered", "tampered-plan"} {
		t.Run(reason, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			commands := []WalletReservationCommand{{HoldKey: "one", Action: "reserve", TargetAmount: 1000}, {HoldKey: "two", Action: "reserve", TargetAmount: 1500}}
			switch reason {
			case "foreign-currency", "foreign-scope", "underflow":
				commands = []WalletReservationCommand{{HoldKey: "one", Action: "settle", ChargeAmount: 100}}
				h := &dbo4wallet.WalletHoldDbo{Scope: req.Scope, Currency: req.Currency, Amount: 500, State: dbo4wallet.HoldStateHeld}
				user := dbo4userus.NewUserEntry(req.CustomerID)
				if err := db.Get(t.Context(), user.Record); err != nil {
					t.Fatal(err)
				}
				h.AccountContinuityID, h.PaymentMode = user.Data.AccountContinuityID, req.Mode
				h.CreatedAt = time.Now()
				if reason == "foreign-currency" {
					h.Currency = "committedme:USD"
				}
				if reason == "foreign-scope" {
					h.Scope, h.Currency = "other", "other:EUR"
				}
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Insert(c, dal4wallet.NewHoldEntry(req.CustomerID, "one", h).Record)
				}); err != nil {
					t.Fatal(err)
				}
				balance, limit := 2000, 1000
				if reason == "underflow" {
					balance, limit = -math.MaxInt+50, math.MaxInt
				}
				initPersistedWallet(t, db, req.CustomerID, req.Currency, balance, 500, 2000, 0, limit, 4)
			case "sequence":
				initPersistedWallet(t, db, req.CustomerID, req.Currency, 2000, 0, 2000, 0, 1000, math.MaxInt)
			case "duplicate":
				commands[1].HoldKey = "one"
			case "unregistered":
				dbo4wallet.ResetScopeRegistry()
			case "tampered-plan":
				commands = commands[:1]
			}
			p := reservationExplicit(t, commands...)
			if reason == "tampered-plan" {
				p = func(c context.Context, tx dal.ReadTransaction, r WalletReservationsRequest, at time.Time) (WalletReservationsIntent, error) {
					i, err := reservationExplicit(t, commands...)(c, tx, r, at)
					original := i.Plan
					i.Plan = func(f WalletReservationsFacts) (WalletReservationsPlan, error) {
						p, e := original(f)
						p.Wallet.CashIn++
						return p, e
					}
					return i, err
				}
			}
			before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			out, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, p)
			if err == nil || !reflect.DeepEqual(out, WalletReservationsOutcome{}) || readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
				t.Fatal(out, err)
			}
		})
	}
}

func TestWalletReservationsRaiseIsAtomicAndReleaseDoesNotCredit(t *testing.T) {
	db, req := reservationNativeFixture(t)
	reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}, WalletReservationCommand{HoldKey: "two", Action: "reserve", TargetAmount: 500})
	raise := req
	raise.RequestID = "raise"
	commands := []WalletReservationCommand{{HoldKey: "one", Action: "increase", TargetAmount: 1500}, {HoldKey: "two", Action: "increase", TargetAmount: 1500}}
	before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), raise, reservationExplicit(t, commands...)); !errors.Is(err, dbo4wallet.ErrInsufficientAvailable) {
		t.Fatal(err)
	}
	if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
		t.Fatal("partial raise committed")
	}
	for _, key := range []string{"one", "two"} {
		h := dal4wallet.NewHoldEntry(req.CustomerID, key, new(dbo4wallet.WalletHoldDbo))
		if err := db.Get(t.Context(), h.Record); err != nil || h.Data.Amount != 500 {
			t.Fatal("partial hold increase", h.Data, err)
		}
	}
	initPersistedWallet(t, db, req.CustomerID, req.Currency, 4000, 1000, 4000, 0, 1000, 6)
	out := reserveNative(t, db, raise, commands...)
	if out.Plan.Wallet.Balance != 4000 || out.Plan.Wallet.Held != 3000 || out.Plan.Wallet.Seq != 8 {
		t.Fatal(out)
	}
	raise.RequestID = "absolute-target-already-held"
	noop := reserveNative(t, db, raise, commands...)
	if len(noop.Plan.Moves) != 0 || noop.Plan.Wallet != out.Plan.Wallet {
		t.Fatal(noop)
	}
	release := req
	release.RequestID = "timely-skip"
	freed := reserveNative(t, db, release, WalletReservationCommand{HoldKey: "one", Action: "release"})
	if freed.Plan.Wallet.Balance != 4000 || freed.Plan.Wallet.CashIn != 4000 || freed.Plan.Wallet.CashOut != 0 || freed.Plan.Wallet.Held != 1500 {
		t.Fatal("release credited/refunded", freed)
	}
	miss := req
	miss.RequestID = "final-missed"
	charged := reserveNative(t, db, miss, WalletReservationCommand{HoldKey: "two", Action: "settle", ChargeAmount: 1500})
	if charged.Plan.Wallet.Balance != 2500 || charged.Plan.Wallet.Held != 0 || len(charged.Plan.Moves) != 1 || charged.Plan.Moves[0].Operation != dbo4wallet.OpCmCharge {
		t.Fatal(charged)
	}
}

func TestWalletReservationsReplayAlwaysRechecksAuthority(t *testing.T) {
	db, req := reservationNativeFixture(t)
	cmd := WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}
	reserveNative(t, db, req, cmd)
	before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	calls := 0
	p := reservationPrepare(func(context.Context, dal.ReadTransaction, WalletReservationsRequest, time.Time) (WalletReservationsIntent, error) {
		calls++
		return WalletReservationsIntent{}, errInjectedReservationAuthority
	})
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, p); !errors.Is(err, errInjectedReservationAuthority) || calls != 1 {
		t.Fatal(calls, err)
	}
	if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
		t.Fatal("revoked replay moved money")
	}
	for _, mode := range []string{"", "TEST", "unknown"} {
		bad := req
		bad.Mode = mode
		if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), bad, reservationExplicit(t, cmd)); !errors.Is(err, ErrWalletReservationConflict) {
			t.Fatal(mode, err)
		}
	}
}

func TestWalletReservationsEveryPreflightReadFailureAborts(t *testing.T) {
	for _, replay := range []bool{false, true} {
		for fail := 1; fail <= 6; fail++ {
			t.Run(fmt.Sprintf("replay%t-read%d", replay, fail), func(t *testing.T) {
				db, req := reservationNativeFixture(t)
				cmd := WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}
				if replay {
					reserveNative(t, db, req, cmd)
				}
				before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
				fault := &providerReadFaultDB{DB: db, fail: fail}
				out, err := ExecuteWalletReservations(invoiceContext(fault, req.CustomerID), req, reservationExplicit(t, cmd))
				if fault.reads < fail {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if !errors.Is(err, errProviderReadFault) || !reflect.DeepEqual(out, WalletReservationsOutcome{}) || readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
					t.Fatal(out, err)
				}
				if !replay {
					if found, _ := db.Exists(t.Context(), reservationReceiptKey(req)); found {
						t.Fatal("failed read persisted fence")
					}
				}
			})
		}
	}
}

func TestWalletReservationsIncompleteParticipantAndConflictingNativeMarker(t *testing.T) {
	for _, reason := range []string{"commit", "plan", "planner-error", "native-marker", "invalid-hold"} {
		t.Run(reason, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			cmd := WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}
			if reason == "native-marker" {
				key := newWalletIdempotencyKey(req.CustomerID, fmt.Sprintf("reservation:%s:0", reservationReceiptKey(req).ID))
				m := &walletMoveIdempotencyDbo{Kind: "hold", Currency: req.Currency, Amount: 500}
				m.CreatedAt = time.Now()
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Insert(c, record.NewRecordWithData(key, m))
				}); err != nil {
					t.Fatal(err)
				}
			}
			if reason == "invalid-hold" {
				// Raw legacy corruption bypasses the typed writer's validation;
				// the owning executor must still reject it on the native read.
				h := map[string]any{"scope": req.Scope, "currency": req.Currency, "amount": -1, "state": string(dbo4wallet.HoldStateHeld), "createdAt": time.Now()}
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Insert(c, record.NewRecordWithData(dal4wallet.NewHoldKey(req.CustomerID, "one"), h))
				}); err != nil {
					t.Fatal(err)
				}
			}
			p := reservationPrepare(func(c context.Context, tx dal.ReadTransaction, r WalletReservationsRequest, at time.Time) (WalletReservationsIntent, error) {
				i, err := reservationExplicit(t, cmd)(c, tx, r, at)
				switch reason {
				case "commit":
					i.Commit = nil
				case "plan":
					i.Plan = nil
				case "planner-error":
					i.Plan = func(WalletReservationsFacts) (WalletReservationsPlan, error) {
						return WalletReservationsPlan{}, errInjectedReservationAuthority
					}
				}
				return i, err
			})
			before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, p); err == nil || readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
				t.Fatal(reason, err)
			}
		})
	}
	db, req := reservationNativeFixture(t)
	err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := ExecuteWalletReservationsTx(invoiceContext(db, req.CustomerID), tx, req, nil)
		return err
	})
	if !errors.Is(err, ErrWalletReservationConflict) {
		t.Fatal(err)
	}
}

func TestWalletReservationsClosedPlanRejectsInvalidSourcesAndCommands(t *testing.T) {
	db, req := reservationNativeFixture(t)
	wallet := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	scope, _ := dbo4wallet.GetScopeSpec(req.Scope)
	for _, reason := range []string{"minint", "invalid-wallet", "aggregate", "operation", "reserve-existing", "reserve-zero", "reserve-charge", "increase-missing", "increase-lower", "increase-charge", "settle-missing", "settle-target", "settle-negative", "settle-excess", "release-charge", "action"} {
		t.Run(reason, func(t *testing.T) {
			f := WalletReservationsFacts{Wallet: wallet, Scope: scope}
			f.Wallet.Held = 500
			f.Holds = []WalletReservationHold{{HoldKey: "one", Amount: 500, State: dbo4wallet.HoldStateHeld}}
			cmd := WalletReservationCommand{HoldKey: "one", Action: "settle", ChargeAmount: 100}
			switch reason {
			case "minint":
				f.Wallet.Balance = math.MinInt
			case "invalid-wallet":
				f.Wallet.CashIn = -1
			case "aggregate":
				f.Holds[0].Amount = 501
			case "operation":
				dbo4wallet.ResetScopeRegistry()
				t.Cleanup(func() { registerCommittedMeScope(t) })
			case "reserve-existing":
				cmd.Action, cmd.TargetAmount, cmd.ChargeAmount = "reserve", 500, 0
			case "reserve-zero":
				cmd = WalletReservationCommand{HoldKey: "new", Action: "reserve"}
			case "reserve-charge":
				cmd = WalletReservationCommand{HoldKey: "new", Action: "reserve", TargetAmount: 500, ChargeAmount: 1}
			case "increase-missing":
				cmd = WalletReservationCommand{HoldKey: "new", Action: "increase", TargetAmount: 500}
			case "increase-lower":
				cmd = WalletReservationCommand{HoldKey: "one", Action: "increase", TargetAmount: 100}
			case "increase-charge":
				cmd = WalletReservationCommand{HoldKey: "one", Action: "increase", TargetAmount: 1000, ChargeAmount: 1}
			case "settle-missing":
				cmd.HoldKey = "new"
			case "settle-target":
				cmd.TargetAmount = 500
			case "settle-negative":
				cmd.ChargeAmount = -1
			case "settle-excess":
				cmd.ChargeAmount = 501
			case "release-charge":
				cmd.Action = "release"
			case "action":
				cmd.Action = "credit"
			}
			p, err := nativeReservationsPlan(req, f, []WalletReservationCommand{cmd})
			if err == nil || !reflect.DeepEqual(p, WalletReservationsPlan{}) {
				t.Fatal("invalid native plan accepted", p, err)
			}
		})
	}
}

func TestWalletReservationsRecreatedAccountCannotUseSurvivingOldHold(t *testing.T) {
	for _, action := range []string{"increase", "settle", "release"} {
		t.Run(action, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			reserveNative(t, db, req, WalletReservationCommand{HoldKey: "old-session", Action: "reserve", TargetAmount: 500})
			old := dal4wallet.NewHoldEntry(req.CustomerID, "old-session", new(dbo4wallet.WalletHoldDbo))
			if err := db.Get(t.Context(), old.Record); err != nil {
				t.Fatal(err)
			}
			oldIncarnation := old.Data.AccountContinuityID
			newIncarnation := recreateReservationAccount(t, db, req.CustomerID)
			if oldIncarnation == newIncarnation || dbo4userus.ValidateAccountContinuityID(newIncarnation) != nil {
				t.Fatal("native recreation did not mint a fresh account")
			}
			initPersistedWallet(t, db, req.CustomerID, req.Currency, 2000, 0, 2000, 0, 1000, 0)
			newReq := req
			newReq.RequestID = "new-account-unrelated"
			reserveNative(t, db, newReq, WalletReservationCommand{HoldKey: "new-session", Action: "reserve", TargetAmount: 500})
			beforeHolds := make(map[string]dbo4wallet.WalletHoldDbo)
			for _, key := range []string{"old-session", "new-session"} {
				h := dal4wallet.NewHoldEntry(req.CustomerID, key, new(dbo4wallet.WalletHoldDbo))
				if err := db.Get(t.Context(), h.Record); err != nil {
					t.Fatal(err)
				}
				beforeHolds[key] = *h.Data
			}
			assertTransactionCount(t, invoiceContext(db, req.CustomerID), 2)
			before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			attack := req
			attack.RequestID = "new-request-old-hold-" + action
			cmd := WalletReservationCommand{HoldKey: "old-session", Action: action}
			if action == "increase" {
				cmd.TargetAmount = 1000
			}
			if action == "settle" {
				cmd.ChargeAmount = 100
			}
			if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), attack, reservationExplicit(t, cmd)); !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
				t.Fatal("old incarnation hold accepted", err)
			}
			if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
				t.Fatal("old hold consumed unrelated new aggregate")
			}
			for _, key := range []string{"old-session", "new-session"} {
				h := dal4wallet.NewHoldEntry(req.CustomerID, key, new(dbo4wallet.WalletHoldDbo))
				if err := db.Get(t.Context(), h.Record); err != nil || !reflect.DeepEqual(*h.Data, beforeHolds[key]) {
					t.Fatal(key, h.Data, err)
				}
			}
			if found, _ := db.Exists(t.Context(), reservationReceiptKey(attack)); found {
				t.Fatal("rejected foreign incarnation left request receipt")
			}
			assertTransactionCount(t, invoiceContext(db, req.CustomerID), 2)
			assertRecordNotExists(t, db, reservationProjection(attack))
			assertRecordNotExists(t, db, newWalletIdempotencyKey(req.CustomerID, fmt.Sprintf("reservation:%s:0", reservationReceiptKey(attack).ID)))
			if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, reservationExplicit(t, WalletReservationCommand{HoldKey: "old-session", Action: "reserve", TargetAmount: 500})); !errors.Is(err, ErrWalletReservationConflict) {
				t.Fatal("old receipt replay accepted by recreated account", err)
			}
		})
	}
}

func TestWalletReservationsRefusesUnboundLegacyHoldWithoutChangingLegacyFacade(t *testing.T) {
	db, req := reservationNativeFixture(t)
	seq := 4
	if _, _, _, err := HoldInUserWallet(invoiceContext(db, req.CustomerID), HoldInUserWalletRequest{Currency: req.Currency, Amount: 500, HoldKey: "legacy", IdempotencyKey: "legacy-hold", ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, reservationExplicit(t, WalletReservationCommand{HoldKey: "legacy", Action: "release"})); !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatal("unbound legacy hold imported", err)
	}
	if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
		t.Fatal("legacy hold refusal changed balance")
	}
	seq = before.Seq
	if _, _, _, err := ReleaseUserWalletHold(invoiceContext(db, req.CustomerID), ReleaseUserWalletHoldRequest{Currency: req.Currency, HoldKey: "legacy", IdempotencyKey: "legacy-release", ExpectedSeq: &seq}); err != nil {
		t.Fatal("ordinary legacy hold behavior changed", err)
	}
}

func TestWalletReservationsRequiresCanonicalCurrentAccount(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	seedInvoiceUser(t, db, "legacy-account")
	req := WalletReservationsRequest{Mode: "test", CustomerID: "legacy-account", Currency: "committedme:EUR", Scope: "committedme", RequestID: "new-reservation"}
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), req, reservationExplicit(t, WalletReservationCommand{HoldKey: "session", Action: "reserve", TargetAmount: 500})); err == nil {
		t.Fatal("legacy account without native incarnation admitted")
	}
}

func TestWalletReservationsRejectsOppositeModeHold(t *testing.T) {
	db, req := reservationNativeFixture(t)
	reserveNative(t, db, req, WalletReservationCommand{HoldKey: "test-session", Action: "reserve", TargetAmount: 500})
	before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	foreign := req
	foreign.Mode, foreign.RequestID = "live", "live-cannot-use-test-hold"
	if _, err := ExecuteWalletReservations(invoiceContext(db, req.CustomerID), foreign, reservationExplicit(t, WalletReservationCommand{HoldKey: "test-session", Action: "settle", ChargeAmount: 100})); !errors.Is(err, dbo4wallet.ErrHoldNotFound) {
		t.Fatal(err)
	}
	if readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
		t.Fatal("opposite mode hold changed wallet")
	}
}
