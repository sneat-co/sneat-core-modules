package facade4wallet

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func providerGuardSetup(t *testing.T, absorb bool) (dal.DB, ProviderWalletRequest) {
	t.Helper()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	db := sneatcoretesting.NewMemoryDB()
	req := providerRequest("provider-guard")
	seedInvoiceUser(t, db, req.Source.CustomerID)
	initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
	providerRun(t, db, req, 0, 0)
	if absorb {
		providerRun(t, db, providerAbsorb(req, 1), 0, 0)
	}
	return db, req
}
func providerSet(t *testing.T, db dal.DB, r record.Record) {
	t.Helper()
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(c, r) }); err != nil {
		t.Fatal(err)
	}
}
func providerEventRecord(t *testing.T, db dal.DB, user, key string) record.Record {
	t.Helper()
	r := record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(user, key), new(dbo4wallet.ProviderWalletEvent))
	if err := db.Get(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r
}
func providerStateRecord(t *testing.T, db dal.DB, req ProviderWalletRequest) record.Record {
	t.Helper()
	r := record.NewRecordWithData(dal4wallet.NewProviderWalletStateKey(req.Source.CustomerID, req.Source.OutflowKey), new(dbo4wallet.ProviderWalletState))
	if err := db.Get(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	return r
}
func providerReject(t *testing.T, db dal.DB, req ProviderWalletRequest, p ProviderWalletParticipant) {
	t.Helper()
	before := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
	out, err := ExecuteProviderWallet(invoiceContext(db, req.Source.CustomerID), req, p)
	if err == nil || !reflect.DeepEqual(out, ProviderWalletOutcome{}) {
		t.Fatalf("invalid execution accepted %+v %v", out, err)
	}
	if after := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency); after != before {
		t.Fatalf("failed execution mutated wallet %+v", after)
	}
}

func TestProviderWalletClosedRequestValidation(t *testing.T) {
	for _, change := range []func(*ProviderWalletRequest){
		func(r *ProviderWalletRequest) { r.Source.CustomerID = "" }, func(r *ProviderWalletRequest) { r.OriginalAbsorptionKey = "bad/path" }, func(r *ProviderWalletRequest) { r.Source.FullReturnKey = r.Source.OutflowKey }, func(r *ProviderWalletRequest) { r.Source.Currency = "COIN" }, func(r *ProviderWalletRequest) { r.Source.Currency = "ZZZ" }, func(r *ProviderWalletRequest) { r.Source.OutflowOperation = "topup" }, func(r *ProviderWalletRequest) { r.EventKey = "other" }, func(r *ProviderWalletRequest) { *r = providerFull(*r); r.TargetReturned-- }, func(r *ProviderWalletRequest) { *r = providerBank(*r, 10); r.EventKey = "other" }, func(r *ProviderWalletRequest) { *r = providerAbsorb(*r, 0); r.EventKey = "other" }, func(r *ProviderWalletRequest) { *r = providerAbsorb(*r, 0); r.EventKey += "#a1" }, func(r *ProviderWalletRequest) { r.Action = "unknown" },
	} {
		r := providerRequest("user")
		change(&r)
		if _, err := ExecuteProviderWallet(nil, r, nil); err == nil {
			t.Fatal("invalid request accepted")
		}
		if _, err := ExecuteProviderWalletTx(nil, nil, r, nil); err == nil {
			t.Fatal("explicit owner accepted invalid request")
		}
	}
	valid := providerRequest("user")
	if _, err := ExecuteProviderWallet(nil, valid, nil); !errors.Is(err, ErrProviderWalletEvidence) {
		t.Fatalf("nil participant %v", err)
	}
	if _, err := ExecuteProviderWalletTx(nil, nil, valid, nil); !errors.Is(err, ErrProviderWalletEvidence) {
		t.Fatalf("explicit nil participant %v", err)
	}
	for _, r := range []WalletMoveRequest{{Currency: "EUR", Amount: 1, IdempotencyKey: "x", Operation: dbo4wallet.ProviderReturnOperation}, {Currency: "EUR", Amount: 1, IdempotencyKey: "x", Ref: "wallet_withdrawal_absorbed:x"}} {
		if err := r.validate(); !errors.Is(err, ErrProviderWalletExecutionRequired) {
			t.Fatalf("ordinary facade bypass accepted: %v", err)
		}
	}
}

func TestProviderWalletParticipantFailuresAndBounds(t *testing.T) {
	for _, tc := range []struct {
		name             string
		amount, clawback int
		mutate           func(dal.DB, *ProviderWalletRequest)
	}{
		{name: "missing-plan", mutate: nil},
		{name: "stale", amount: 100, mutate: func(_ dal.DB, r *ProviderWalletRequest) { n := 99; r.ExpectedSeq = &n }},
		{name: "wrong-delta", amount: 99},
		{name: "zero-delta", amount: 0},
		{name: "negative-clawback", amount: 100, clawback: -1},
		{name: "too-large-clawback", amount: 100, clawback: 101},
		{name: "no-absorption", amount: 100, clawback: 1},
		{name: "sequence-exhausted", amount: 100, mutate: func(db dal.DB, r *ProviderWalletRequest) {
			initPersistedWallet(t, db, r.Source.CustomerID, r.Source.Currency, 0, 0, 100, 100, 1000, math.MaxInt)
		}},
		{name: "balance-overflow", amount: 100, mutate: func(db dal.DB, r *ProviderWalletRequest) {
			initPersistedWallet(t, db, r.Source.CustomerID, r.Source.Currency, math.MaxInt, 0, 100, 100, 1000, 1)
		}},
		{name: "cash-overflow", amount: 100, mutate: func(db dal.DB, r *ProviderWalletRequest) {
			initPersistedWallet(t, db, r.Source.CustomerID, r.Source.Currency, 0, 0, math.MaxInt, 100, 1000, 1)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, req := providerGuardSetup(t, false)
			req = providerFull(req)
			if tc.mutate != nil {
				tc.mutate(db, &req)
			}
			p := providerExplicitPlan(t, tc.amount, tc.clawback)
			if tc.name == "missing-plan" {
				p = func(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error) {
					return ProviderWalletPlan{}, nil
				}
			}
			providerReject(t, db, req, p)
		})
	}
	db, req := providerGuardSetup(t, false)
	full := providerFull(req)
	providerReject(t, db, full, providerPrepare(func(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error) {
		return ProviderWalletPlan{}, errStagedFault
	}))
	missingSeq := providerAbsorb(req, 1)
	missingSeq.ExpectedSeq = nil
	providerReject(t, db, missingSeq, providerExplicitPlan(t, 0, 0))
	seedInvoiceUser(t, db, "other-owner")
	if _, err := ExecuteProviderWallet(invoiceContext(db, "other-owner"), full, providerExplicitPlan(t, 100, 0)); !errors.Is(err, ErrProviderWalletConflict) {
		t.Fatalf("foreign owner accepted %v", err)
	}
}

func TestProviderWalletMissingOriginalAndDeferredConflicts(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	req := providerRequest("provider-missing")
	seedInvoiceUser(t, db, req.Source.CustomerID)
	initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
	providerReject(t, db, providerBank(req, 50), providerExplicitPlan(t, 50, 0))
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 0))
	full := providerFull(req)
	providerRun(t, db, full, 0, 0)
	changedProof := providerPrepare(func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		p, e := providerExplicitPlan(t, 0, 0)(c, r, f)
		p.Evidence = []byte("conflicting source event")
		return p, e
	})
	providerReject(t, db, full, changedProof)
	providerReject(t, db, providerBank(req, 50), providerExplicitPlan(t, 50, 0))
	state := providerStateRecord(t, db, req)
	state.Data().(*dbo4wallet.ProviderWalletState).PendingFullReturnKey = "other"
	providerSet(t, db, state)
	providerReject(t, db, req, providerExplicitPlan(t, 100, 0))
}

func TestProviderWalletCorruptNativeStateAndEventRefused(t *testing.T) {
	for _, damage := range []string{"source", "returned", "outflow-id", "pending-evidence", "event-source", "event-status", "event-proof", "event-row", "full-identity"} {
		t.Run(damage, func(t *testing.T) {
			db, req := providerGuardSetup(t, false)
			full := providerFull(req)
			switch damage {
			case "source", "returned", "outflow-id", "pending-evidence":
				r := providerStateRecord(t, db, req)
				d := r.Data().(*dbo4wallet.ProviderWalletState)
				switch damage {
				case "source":
					d.Source.Currency = "USD"
				case "returned":
					d.Returned = -1
				case "outflow-id":
					d.OutflowTransactionID = "other"
				case "pending-evidence":
					d.PendingFullReturnKey = req.Source.FullReturnKey
				}
				providerSet(t, db, r)
			case "full-identity":
				r := record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(req.Source.CustomerID, req.Source.FullReturnKey), &dbo4wallet.ProviderWalletEvent{Key: "other"})
				providerSet(t, db, r)
			default:
				providerRun(t, db, full, 100, 0)
				r := providerEventRecord(t, db, req.Source.CustomerID, full.EventKey)
				d := r.Data().(*dbo4wallet.ProviderWalletEvent)
				switch damage {
				case "event-source":
					d.Source.Amount++
				case "event-status":
					d.Status = "unknown"
				case "event-proof":
					d.Evidence = nil
				case "event-row":
					d.ReturnRowID = "other"
				}
				providerSet(t, db, r)
			}
			providerReject(t, db, full, providerExplicitPlan(t, 100, 0))
		})
	}
}

func TestProviderWalletNativeIndexAndHistoricalResultRequired(t *testing.T) {
	for _, damage := range []string{"kind", "marker-amount", "marker-no-row", "marker-empty-row", "marker-operation", "row-result", "row-negative-result", "row-ref", "row-min-amount"} {
		t.Run(damage, func(t *testing.T) {
			db, req := providerGuardSetup(t, false)
			key := newWalletIdempotencyKey(req.Source.CustomerID, req.Source.OutflowKey)
			idx := record.NewRecordWithData(key, new(walletMoveIdempotencyDbo))
			if err := db.Get(t.Context(), idx); err != nil {
				t.Fatal(err)
			}
			m := idx.Data().(*walletMoveIdempotencyDbo)
			if damage == "row-result" || damage == "row-negative-result" || damage == "row-ref" || damage == "row-min-amount" {
				row := dal4wallet.NewTransactionEntry(req.Source.CustomerID, m.TransactionID, new(dbo4wallet.WalletTransactionDbo))
				if err := db.Get(t.Context(), row.Record); err != nil {
					t.Fatal(err)
				}
				switch damage {
				case "row-result":
					row.Data.Result = nil
				case "row-negative-result":
					row.Data.Result.Held = -1
				case "row-ref":
					row.Data.Ref = "other"
				case "row-min-amount":
					row.Data.Amount = math.MinInt
				}
				providerSet(t, db, row.Record)
			} else {
				switch damage {
				case "kind":
					m.Kind = "debit"
				case "marker-amount":
					m.Amount++
				case "marker-no-row":
					m.TransactionID = "missing"
				case "marker-empty-row":
					m.TransactionID = ""
				case "marker-operation":
					m.Operation = "other"
				}
				providerSet(t, db, idx)
			}
			providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 0))
		})
	}
}

func TestProviderWalletExistingNativeWithdrawAndHistoricalAbsorption(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	user := "provider-legacy"
	seedInvoiceUser(t, db, user)
	req := providerRequest(user)
	req.Source.OutflowOperation = "wallet_refund"
	initPersistedWallet(t, db, user, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
	if _, err := WithdrawFromUserWallet(invoiceContext(db, user), WalletMoveRequest{Currency: req.Source.Currency, Amount: 100, IdempotencyKey: req.Source.OutflowKey, Ref: req.Source.OutflowRef, Operation: "wallet_refund"}); err != nil {
		t.Fatal(err)
	}
	providerRun(t, db, req, 0, 0)
	// Native adoption acquires an actual historical credit row, never current counters.
	seq := 1
	abs := providerAbsorb(req, seq)
	providerRun(t, db, abs, 0, 0)
	full := providerFull(req)
	full.OriginalAbsorptionKey = abs.EventKey
	out := providerRun(t, db, full, 100, 100)
	if len(out.Moves) != 2 || out.State.ClawedBack != 100 {
		t.Fatalf("actual original absorption not bound %+v", out)
	}
	full.OriginalAbsorptionKey += "#a2"
	providerReject(t, db, full, providerExplicitPlan(t, 100, 100))
}

func TestProviderWalletPrivateSourcePreflightRejectsUnrepresentableItem(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	req := providerRequest("private")
	p := seedParams("private", req.Source.Currency, math.MinInt)
	err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := readProviderWallet(invoiceContext(db, "private"), tx, p, req)
		return err
	})
	if !errors.Is(err, ErrProviderWalletEvidence) {
		t.Fatalf("independent preflight failed to reject MinInt: %v", err)
	}
}

func TestProviderWalletNewOutflowNativeBoundsAndEmptyWallet(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		balance, limit, seq, amount int
		operation                   string
		success                     bool
	}{
		{"requested", 100, 1000, 0, 100, "wallet_refund", true},
		{"requested-spent", 0, 1000, 0, 100, "wallet_refund", false},
		{"exhausted", 100, 1000, math.MaxInt, 100, "dispute_withdrawal", false},
		{"unrepresentable", math.MinInt + 100, math.MaxInt, 0, 100, "dispute_withdrawal", false},
		{"empty-wallet", 0, 1000, 0, 100, "dispute_withdrawal", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sneatcoretesting.NewMemoryDB()
			registerCommittedMeScope(t)
			t.Cleanup(dbo4wallet.ResetScopeRegistry)
			req := providerRequest("new-provider-bound")
			req.Source.Amount = tc.amount
			req.Source.OutflowOperation = tc.operation
			seedInvoiceUser(t, db, req.Source.CustomerID)
			if tc.name != "empty-wallet" {
				initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, tc.balance, 0, 100, 0, tc.limit, tc.seq)
			}
			if tc.success {
				out := providerRun(t, db, req, 0, 0)
				if len(out.Moves) != 1 {
					t.Fatalf("new original not persisted %+v", out)
				}
			} else {
				providerReject(t, db, req, providerExplicitPlan(t, 0, 0))
			}
		})
	}
}

func TestProviderWalletAppliedReplayAndNonReturnPlanConflict(t *testing.T) {
	db, req := providerGuardSetup(t, true)
	full := providerFull(req)
	providerRun(t, db, full, 100, 100)
	conflict := providerPrepare(func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		p, e := providerExplicitPlan(t, 0, 0)(c, r, f)
		p.ClawbackAmount++
		return p, e
	})
	providerReject(t, db, full, conflict)
	for _, action := range []string{dbo4wallet.ProviderWalletOutflow, dbo4wallet.ProviderWalletAbsorption} {
		db, req := providerGuardSetup(t, false)
		if action == dbo4wallet.ProviderWalletOutflow {
			req.Source.OutflowKey = "another-native-outflow"
			req.Source.OutflowRef = "wallet_chargeback:another"
			req.Source.FullReturnKey = "another-return"
			req.Source.CorrectionKey = "another-correction"
			req.EventKey = req.Source.OutflowKey
		} else {
			req = providerAbsorb(req, 1)
		}
		providerReject(t, db, req, providerExplicitPlan(t, 1, 0))
	}
	db, req = providerGuardSetup(t, true)
	initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, 100, 0, 100, 100, 1000, math.MaxInt-1)
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 100))
}

func TestProviderWalletDeepDebtRecoveryAndFullAfterTrancheDenied(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, -200, 0, 100, 300, 1000, 2)
	first := providerBank(req, 30)
	out := providerRun(t, db, first, 30, 0)
	if out.Moves[0].Data.Result.Recovered != 30 || out.Moves[0].Data.Result.Balance != -170 {
		t.Fatalf("partial debt recovery %+v", out)
	}
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 70, 0))
}

func TestProviderWalletCanonicalAbsorptionAttemptAndStoredPairGuards(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	abs := providerAbsorb(req, 1)
	abs.EventKey += "#a2"
	providerRun(t, db, abs, 0, 0)
	full := providerFull(req)
	full.OriginalAbsorptionKey = abs.EventKey
	providerRun(t, db, full, 100, 100)
	for _, field := range []string{"outflow", "absorption", "correction"} {
		r := providerEventRecord(t, db, req.Source.CustomerID, full.EventKey)
		e := r.Data().(*dbo4wallet.ProviderWalletEvent)
		before := *e
		switch field {
		case "outflow":
			e.OutflowRowID = "wrong"
		case "absorption":
			e.AbsorptionRowID = "wrong"
		case "correction":
			e.CorrectionRowID = "wrong"
		}
		providerSet(t, db, r)
		providerReject(t, db, full, providerExplicitPlan(t, 100, 100))
		*e = before
		providerSet(t, db, r)
	}
}

func TestProviderWalletOrphanIndexAndSourceRecordFailClosed(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	state := providerStateRecord(t, db, req)
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, state.Key()) }); err != nil {
		t.Fatal(err)
	}
	providerReject(t, db, req, providerExplicitPlan(t, 0, 0))
	providerSet(t, db, state)
	idx := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, req.Source.OutflowKey), new(walletMoveIdempotencyDbo))
	if err := db.Get(t.Context(), idx); err != nil {
		t.Fatal(err)
	}
	// Both index and row absent while the source claims a booked original.
	m := idx.Data().(*walletMoveIdempotencyDbo)
	row := dal4wallet.NewTransactionEntry(req.Source.CustomerID, m.TransactionID, new(dbo4wallet.WalletTransactionDbo))
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Delete(c, idx.Key()); err != nil {
			return err
		}
		return tx.Delete(c, row.Key)
	}); err != nil {
		t.Fatal(err)
	}
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 0))
}

func TestProviderWalletAbsorptionCalcAndScopeRefundGuards(t *testing.T) {
	for _, name := range []string{"sequence", "balance"} {
		db, req := providerGuardSetup(t, false)
		balance, seq := 100, math.MaxInt
		if name == "balance" {
			balance = math.MaxInt
			seq = 1
		}
		initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, balance, 0, 100, 100, 1000, seq)
		providerReject(t, db, providerAbsorb(req, seq), providerExplicitPlan(t, 0, 0))
	}
	db, req := providerGuardSetup(t, false)
	spec, _ := dbo4wallet.GetScopeSpec("committedme")
	spec.RefundableToOriginalMethod = false
	if err := dbo4wallet.RegisterScope(spec); err != nil {
		t.Fatal(err)
	}
	req.Source.OutflowOperation = "wallet_refund"
	req.Source.OutflowKey = "new-request"
	req.Source.OutflowRef = "new-source"
	req.Source.FullReturnKey = "new-return"
	req.Source.CorrectionKey = "new-correction"
	req.EventKey = req.Source.OutflowKey
	providerReject(t, db, req, providerExplicitPlan(t, 0, 0))
}

func TestProviderWalletCanonicalFullCollisionBeforeTrancheCompletion(t *testing.T) {
	db, req := providerGuardSetup(t, true)
	providerRun(t, db, providerBank(req, 40), 40, 40)
	e := &dbo4wallet.ProviderWalletEvent{Source: req.Source, Action: dbo4wallet.ProviderWalletFullReturn, Key: req.Source.FullReturnKey, Status: dbo4wallet.ProviderWalletApplied, Evidence: []byte("contradictory canonical history")}
	providerSet(t, db, record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(req.Source.CustomerID, req.Source.FullReturnKey), e))
	providerReject(t, db, providerBank(req, 100), providerExplicitPlan(t, 60, 60))
	e.Source.Amount++
	providerSet(t, db, record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(req.Source.CustomerID, req.Source.FullReturnKey), e))
	providerReject(t, db, providerAbsorb(req, 3), providerExplicitPlan(t, 0, 0))
}

func TestProviderWalletAbsorptionRowAndIndexBindings(t *testing.T) {
	for _, damage := range []string{"index-kind", "row-ref"} {
		db, req := providerGuardSetup(t, true)
		abs := providerAbsorb(req, 1)
		r := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, abs.EventKey), new(walletMoveIdempotencyDbo))
		if err := db.Get(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		if damage == "index-kind" {
			r.Data().(*walletMoveIdempotencyDbo).Kind = "topup"
			providerSet(t, db, r)
		} else {
			row := dal4wallet.NewTransactionEntry(req.Source.CustomerID, r.Data().(*walletMoveIdempotencyDbo).TransactionID, new(dbo4wallet.WalletTransactionDbo))
			if err := db.Get(t.Context(), row.Record); err != nil {
				t.Fatal(err)
			}
			row.Data.Ref = "other-source"
			providerSet(t, db, row.Record)
		}
		providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 100))
	}
}

func TestProviderWalletCannotAdoptUnpairedNativeReturnIndex(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	seq := 1
	if _, err := CreditUserWallet(invoiceContext(db, req.Source.CustomerID), WalletMoveRequest{Currency: req.Source.Currency, Amount: 1, Operation: dbo4wallet.OpCmCredit, IdempotencyKey: req.Source.FullReturnKey, ExpectedSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 0))
}

func TestProviderWalletPrivateReturnPreflightAndOrphanRowContracts(t *testing.T) {
	db, req := providerGuardSetup(t, true)
	idx := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, req.Source.OutflowKey), new(walletMoveIdempotencyDbo))
	if err := db.Get(t.Context(), idx); err != nil {
		t.Fatal(err)
	}
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, idx.Key()) }); err != nil {
		t.Fatal(err)
	}
	providerReject(t, db, providerFull(req), providerExplicitPlan(t, 100, 100))
	// Independently defensive stage contracts never accept a missing original or
	// a previously occupied correction identity, even if a caller bypasses the
	// normal owning preflight. These are not public malformed-state admission.
	params := seedParams(req.Source.CustomerID, req.Source.Currency, 100)
	stage := &providerWalletStage{state: dbo4wallet.ProviderWalletState{Source: req.Source}, item: params.User.Data.Wallet[req.Source.Currency], loaded: make(map[string]*ProviderWalletMove)}
	if _, _, err := stage.stageReturn(providerFull(req), ProviderWalletPlan{ReturnAmount: 100}, params); !errors.Is(err, ErrProviderWalletOutflowMissing) {
		t.Fatalf("missing original stage accepted %v", err)
	}
	stage.outflow = &ProviderWalletMove{TransactionID: "original"}
	stage.loaded[req.Source.CorrectionKey] = &ProviderWalletMove{TransactionID: "occupied"}
	before := stage.item
	if _, _, err := stage.stageReturn(providerFull(req), ProviderWalletPlan{ReturnAmount: 100, ClawbackAmount: 100}, params); !errors.Is(err, ErrProviderWalletEvidence) || stage.item != before || len(stage.writes) != 0 {
		t.Fatalf("occupied pair identity accepted: %v", err)
	}
}

func TestProviderWalletDetachedFactsAndNativeTimestampPrecision(t *testing.T) {
	db, req := providerGuardSetup(t, false)
	full := providerFull(req)
	seq := 1
	full.ExpectedSeq = &seq
	p := providerPrepare(func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		if f.At.Nanosecond()%1000 != 0 {
			t.Fatalf("noncanonical native storage timestamp %s", f.At)
		}
		if f.Request.ExpectedSeq == full.ExpectedSeq {
			t.Fatal("caller precondition pointer leaked")
		}
		*f.Request.ExpectedSeq = 99
		f.Outflow.Data.Result.Balance = 999
		return providerExplicitPlan(t, 100, 0)(c, r, f)
	})
	out, err := ExecuteProviderWallet(invoiceContext(db, req.Source.CustomerID), full, p)
	if err != nil || seq != 1 || out.Moves[0].Data.Result.Balance != 100 {
		t.Fatalf("callback mutated native owner state %+v %v", out, err)
	}
	original, err := GetUserWalletMove(invoiceContext(db, req.Source.CustomerID), req.Source.OutflowKey)
	if err != nil || original.Data.Result.Balance != 0 {
		t.Fatalf("callback mutated original evidence %+v %v", original.Data, err)
	}
	reqCredit := WalletMoveRequest{Currency: req.Source.Currency, Amount: 1, Operation: dbo4wallet.OpCmCredit, IdempotencyKey: "cm:wallet_withdrawal_absorbed:" + req.Source.OutflowRef, ExpectedSeq: &seq}
	if err := reqCredit.validate(); !errors.Is(err, ErrProviderWalletExecutionRequired) {
		t.Fatalf("recognized absorption identity bypassed owner %v", err)
	}
}
