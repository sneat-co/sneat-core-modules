package facade4wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

func reservationEvidence(t *testing.T, db dal.DB, req WalletReservationsRequest, key string) (WalletReservationEvidence, error) {
	t.Helper()
	var out WalletReservationEvidence
	err := db.RunReadonlyTransaction(t.Context(), func(c context.Context, tx dal.ReadTransaction) error {
		var err error
		// No facade DB or principal context is supplied: this is caller-
		// transaction evidence, not an authorization grant or a nested facade.
		out, err = ReadWalletReservationEvidence(c, tx, req, key)
		return err
	})
	return out, err
}

func TestWalletReservationReadCurrentExactResizeAndDetachedHistory(t *testing.T) {
	db, req := reservationNativeFixture(t)
	original := reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500})
	first, err := reservationEvidence(t, db, req, "one")
	if err != nil || first.Request != req || first.Command.Action != "reserve" || first.Command.TargetAmount != 500 || first.Hold.Amount != 500 || first.Hold.AccountContinuityID != first.AccountContinuityID || first.Hold.PaymentMode != req.Mode || !reflect.DeepEqual(first.Outcome, original) {
		t.Fatal(first, err)
	}
	raise := req
	raise.RequestID = "resize"
	reserveNative(t, db, raise, WalletReservationCommand{HoldKey: "one", Action: "increase", TargetAmount: 1000})
	if out, err := reservationEvidence(t, db, req, "one"); err == nil || !reflect.DeepEqual(out, WalletReservationEvidence{}) {
		t.Fatal("stale reserve receipt authorized resized hold", out, err)
	}
	got, err := reservationEvidence(t, db, raise, "one")
	if err != nil || got.Command.Action != "increase" || got.Command.TargetAmount != 1000 || got.Hold.Amount != 1000 || got.Hold.State != dbo4wallet.HoldStateHeld || got.Hold.UpdatedAt == nil || got.Wallet.Held != 1000 {
		t.Fatal(got, err)
	}
	before := got
	got.Outcome.Plan.Holds[0].Amount = 1
	got.Outcome.Plan.Moves[0].Amount = 1
	*got.Hold.UpdatedAt = time.Time{}
	again, err := reservationEvidence(t, db, raise, "one")
	if err != nil || again.Hold.UpdatedAt.IsZero() || again.Outcome.Plan.Holds[0].Amount != 1000 || again.Outcome.Plan.Moves[0].Amount != 500 || again.Wallet != before.Wallet {
		t.Fatal("returned data changed owning records", again, err)
	}
}

func TestWalletReservationReadUsesFreshWalletAcrossRefundRetry(t *testing.T) {
	db, req := reservationNativeFixture(t)
	reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500})
	fault := &stagedFaultDB{DB: db, failOnCommit: true, retryOnFail: true, betweenAttempts: func(d dal.DB) error {
		_, err := WithdrawFromUserWallet(invoiceContext(d, req.CustomerID), WalletMoveRequest{Currency: req.Currency, Amount: 1000, IdempotencyKey: "refund-between-read-attempts", Operation: "wallet_refund"})
		return err
	}}
	var balances []int
	err := fault.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		facts, err := ReadWalletReservationEvidence(c, tx, req, "one")
		if err != nil {
			return err
		}
		balances = append(balances, facts.Wallet.Balance)
		if facts.Outcome.Plan.Wallet.Balance != 2000 || facts.Hold.Amount != 500 || facts.Wallet.Held != 500 {
			t.Fatal(facts)
		}
		return nil
	})
	if err != nil || !reflect.DeepEqual(balances, []int{2000, 1000}) {
		t.Fatal(balances, err)
	}
	current := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
	if current.Balance != 1000 || current.CashOut != 1000 || current.Held != 500 || current.Seq != 6 {
		t.Fatal(current)
	}
}

func TestWalletReservationReadResizingOneBatchHoldPreservesOtherBinding(t *testing.T) {
	db, req := reservationNativeFixture(t)
	reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500}, WalletReservationCommand{HoldKey: "two", Action: "reserve", TargetAmount: 500})
	raise := req
	raise.RequestID = "resize-one-only"
	reserveNative(t, db, raise, WalletReservationCommand{HoldKey: "one", Action: "increase", TargetAmount: 1000})
	other, err := reservationEvidence(t, db, req, "two")
	if err != nil || other.Command.HoldKey != "two" || other.Hold.Amount != 500 || other.Outcome.Plan.Wallet.Held != 1000 || other.Wallet.Held != 1500 {
		t.Fatal("unrelated resize invalidated exact unchanged hold", other, err)
	}
	if _, err := reservationEvidence(t, db, raise, "two"); err == nil {
		t.Fatal("resize receipt was accepted for a hold absent from its immutable commands")
	}
}

func TestWalletReservationReadRejectsAccountModeReleasedAndMissing(t *testing.T) {
	for _, reason := range []string{"recreated", "opposite-mode", "released", "settled", "missing-user", "missing-receipt", "missing-hold", "legacy-account", "unregistered", "legacy-hold", "foreign-hold-account", "foreign-hold-mode", "foreign-currency", "aggregate", "sequence", "invalid-hold", "invalid-user"} {
		t.Run(reason, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500})
			switch reason {
			case "recreated":
				recreateReservationAccount(t, db, req.CustomerID)
				initPersistedWallet(t, db, req.CustomerID, req.Currency, 2000, 0, 2000, 0, 1000, 0)
				fresh := req
				fresh.RequestID = "new-account-hold"
				reserveNative(t, db, fresh, WalletReservationCommand{HoldKey: "unrelated", Action: "reserve", TargetAmount: 500})
			case "opposite-mode":
				req.Mode = "live"
			case "released", "settled":
				r := req
				r.RequestID = "finish"
				c := WalletReservationCommand{HoldKey: "one", Action: "release"}
				if reason == "settled" {
					c.Action, c.ChargeAmount = "settle", 100
				}
				reserveNative(t, db, r, c)
			case "missing-user", "missing-receipt", "missing-hold":
				key := reservationReceiptKey(req)
				if reason == "missing-user" {
					key = dbo4userus.NewUserKey(req.CustomerID)
				}
				if reason == "missing-hold" {
					key = dal4wallet.NewHoldKey(req.CustomerID, "one")
				}
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, key) }); err != nil {
					t.Fatal(err)
				}
			case "legacy-account", "aggregate", "sequence", "invalid-user":
				u := dbo4userus.NewUserEntry(req.CustomerID)
				if err := db.Get(t.Context(), u.Record); err != nil {
					t.Fatal(err)
				}
				if reason == "legacy-account" {
					u.Data.AccountContinuityID = ""
				}
				w := u.Data.Wallet[req.Currency]
				if reason == "aggregate" {
					w.Held = 499
				}
				if reason == "sequence" {
					w.Seq = 0
				}
				u.Data.Wallet[req.Currency] = w
				var data any = u.Data
				if reason == "invalid-user" {
					b, err := json.Marshal(u.Data)
					if err != nil {
						t.Fatal(err)
					}
					var raw map[string]any
					if err := json.Unmarshal(b, &raw); err != nil {
						t.Fatal(err)
					}
					raw["wallet"].(map[string]any)[req.Currency].(map[string]any)["held"] = -1
					data = raw
				}
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(c, record.NewRecordWithData(u.Key, data))
				}); err != nil {
					t.Fatal(err)
				}
			case "unregistered":
				dbo4wallet.ResetScopeRegistry()
			default:
				h := dal4wallet.NewHoldEntry(req.CustomerID, "one", new(dbo4wallet.WalletHoldDbo))
				if err := db.Get(t.Context(), h.Record); err != nil {
					t.Fatal(err)
				}
				switch reason {
				case "legacy-hold":
					h.Data.AccountContinuityID = ""
				case "foreign-hold-account":
					h.Data.AccountContinuityID = "11111111111111111111111111111111"
				case "foreign-hold-mode":
					h.Data.PaymentMode = "live"
				case "foreign-currency":
					h.Data.Currency = "committedme:USD"
				}
				var data any = h.Data
				if reason == "invalid-hold" {
					data = map[string]any{"scope": req.Scope, "currency": req.Currency, "amount": 0, "state": "held", "createdAt": time.Now()}
				}
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(c, record.NewRecordWithData(h.Key, data))
				}); err != nil {
					t.Fatal(err)
				}
			}
			out, err := reservationEvidence(t, db, req, "one")
			if err == nil || !reflect.DeepEqual(out, WalletReservationEvidence{}) {
				t.Fatal("invalid owning evidence returned", out, err)
			}
		})
	}
}

func TestWalletReservationReadRefusesCorruptImmutableReceipt(t *testing.T) {
	for _, reason := range []string{"account", "request", "time", "replayed", "length", "wallet", "duplicate-command", "invalid-command-key", "missing-command", "action", "amount", "charge", "duplicate-planned-hold", "invalid-planned-key", "missing-planned-hold", "planned-amount", "planned-state", "planned-aggregate"} {
		t.Run(reason, func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500})
			key := reservationReceiptKey(req)
			r := new(walletReservationsReceipt)
			if err := db.Get(t.Context(), record.NewRecordWithData(key, r)); err != nil {
				t.Fatal(err)
			}
			switch reason {
			case "account":
				r.AccountContinuityID = ""
			case "request":
				r.Outcome.Request.Currency = "committedme:USD"
			case "time":
				r.Outcome.At = time.Time{}
			case "replayed":
				r.Outcome.Replayed = true
			case "length":
				r.Commands = nil
			case "wallet":
				r.Outcome.Plan.Wallet.CashIn = -1
			case "duplicate-command":
				r.Commands = append(r.Commands, r.Commands[0])
				r.Outcome.Plan.Holds = append(r.Outcome.Plan.Holds, WalletReservationHold{HoldKey: "two", Amount: 500, State: dbo4wallet.HoldStateHeld})
			case "invalid-command-key":
				r.Commands[0].HoldKey = "invalid/key"
			case "missing-command":
				r.Commands[0].HoldKey = "other"
			case "action":
				r.Commands[0].Action = "settle"
			case "amount":
				r.Commands[0].TargetAmount = 0
			case "charge":
				r.Commands[0].ChargeAmount = 100
			case "duplicate-planned-hold":
				r.Commands = append(r.Commands, WalletReservationCommand{HoldKey: "two", Action: "reserve", TargetAmount: 500})
				r.Outcome.Plan.Holds = append(r.Outcome.Plan.Holds, r.Outcome.Plan.Holds[0])
			case "invalid-planned-key":
				r.Outcome.Plan.Holds[0].HoldKey = "invalid/key"
			case "missing-planned-hold":
				r.Outcome.Plan.Holds[0].HoldKey = "other"
			case "planned-amount":
				r.Outcome.Plan.Holds[0].Amount = 1000
			case "planned-state":
				r.Outcome.Plan.Holds[0].State = dbo4wallet.HoldStateReleased
			case "planned-aggregate":
				r.Outcome.Plan.Wallet.Held = 499
			}
			if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(c, record.NewRecordWithData(key, r))
			}); err != nil {
				t.Fatal(err)
			}
			if out, err := reservationEvidence(t, db, req, "one"); err == nil || !reflect.DeepEqual(out, WalletReservationEvidence{}) {
				t.Fatal(out, err)
			}
		})
	}
}

type reservationEvidenceReadFault struct {
	dal.ReadTransaction
	at, reads int
}

var errReservationEvidenceRead = errors.New("injected reservation evidence read failure")

func (t *reservationEvidenceReadFault) Get(c context.Context, r record.Record) error {
	t.reads++
	if t.reads == t.at {
		return errReservationEvidenceRead
	}
	return t.ReadTransaction.Get(c, r)
}

func TestWalletReservationReadOnlyCallerTransactionAndEveryReadFailure(t *testing.T) {
	for fail := 1; fail <= 3; fail++ {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			db, req := reservationNativeFixture(t)
			reserveNative(t, db, req, WalletReservationCommand{HoldKey: "one", Action: "reserve", TargetAmount: 500})
			before := readPersistedUserWallet(t, db, req.CustomerID, req.Currency)
			err := db.RunReadonlyTransaction(t.Context(), func(c context.Context, tx dal.ReadTransaction) error {
				out, err := ReadWalletReservationEvidence(c, &reservationEvidenceReadFault{ReadTransaction: tx, at: fail}, req, "one")
				if !reflect.DeepEqual(out, WalletReservationEvidence{}) {
					t.Fatal(out)
				}
				return err
			})
			if !errors.Is(err, errReservationEvidenceRead) || readPersistedUserWallet(t, db, req.CustomerID, req.Currency) != before {
				t.Fatal(err)
			}
			assertTransactionCount(t, invoiceContext(db, req.CustomerID), 1)
		})
	}
	db, req := reservationNativeFixture(t)
	for _, reason := range []string{"nil-tx", "mode", "customer", "request", "currency", "scope", "hold-key"} {
		t.Run(reason, func(t *testing.T) {
			r := req
			key := "one"
			switch reason {
			case "mode":
				r.Mode = ""
			case "customer":
				r.CustomerID = ""
			case "request":
				r.RequestID = "unsafe/key"
			case "currency":
				r.Currency = "EUR"
			case "scope":
				r.Scope = "foreign"
			case "hold-key":
				key = "unsafe/key"
			}
			err := db.RunReadonlyTransaction(t.Context(), func(c context.Context, tx dal.ReadTransaction) error {
				if reason == "nil-tx" {
					tx = nil
				}
				_, err := ReadWalletReservationEvidence(c, tx, r, key)
				return err
			})
			if !errors.Is(err, ErrWalletReservationConflict) {
				t.Fatal(err)
			}
		})
	}
}
