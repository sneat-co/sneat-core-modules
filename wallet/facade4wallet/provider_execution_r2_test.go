package facade4wallet

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

// Seed the pre-owner persisted credit/index shape, without an owning event.
func providerLegacyAbsorption(t *testing.T, db dal.DB, req ProviderWalletRequest) WalletMoveRequest {
	t.Helper()
	key := "cm:wallet_withdrawal_absorbed:" + req.Source.OutflowRef
	credit := WalletMoveRequest{Currency: req.Source.Currency, Amount: 100, Operation: dbo4wallet.OpCmCredit, Ref: "wallet_withdrawal_absorbed:" + req.Source.OutflowRef, IdempotencyKey: key}
	item := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
	item.Balance += 100
	item.Seq++
	row := &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Operation: credit.Operation, Currency: credit.Currency, Amount: 100, Balance: item.Balance, Scope: dbo4wallet.ScopeProduct(credit.Currency), Ref: credit.Ref, Seq: item.Seq, Result: dbo4wallet.NewWalletMoveResult(item, 0, 0)}
	row.CreatedAt = providerEventRecord(t, db, req.Source.CustomerID, req.EventKey).Data().(*dbo4wallet.ProviderWalletEvent).CreatedAt
	marker := &walletMoveIdempotencyDbo{Kind: "credit", Operation: credit.Operation, Currency: credit.Currency, Amount: 100, TransactionID: "legacy-credit-row"}
	marker.CreatedAt = row.CreatedAt
	providerSet(t, db, dal4wallet.NewTransactionEntry(req.Source.CustomerID, marker.TransactionID, row).Record)
	providerSet(t, db, record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, key), marker))
	initPersistedWallet(t, db, req.Source.CustomerID, req.Source.Currency, item.Balance, item.Held, item.CashIn, item.CashOut, 1000, item.Seq)
	return credit
}
func TestProviderWalletLegacyOrdinaryAbsorptionReplay(t *testing.T) {
	for _, damage := range []string{"none", "missing-seq", "wrong-amount", "wrong-ref", "wrong-kind", "wrong-scope", "legacy-no-result", "missing-row", "fresh"} {
		t.Run(damage, func(t *testing.T) {
			db, req := providerGuardSetup(t, false)
			credit := providerLegacyAbsorption(t, db, req)
			original, err := GetUserWalletMove(invoiceContext(db, req.Source.CustomerID), credit.IdempotencyKey)
			if err != nil {
				t.Fatal(err)
			}
			saved := *original.Data.Result
			full := providerFull(req)
			full.OriginalAbsorptionKey = credit.IdempotencyKey
			providerRun(t, db, full, 100, 100)
			another := req
			another.Source.OutflowKey = "dispute:later:out"
			another.Source.FullReturnKey = "dispute:later:in"
			another.Source.CorrectionKey = "later-correction"
			another.Source.OutflowRef = "wallet_chargeback:later"
			another.EventKey = another.Source.OutflowKey
			providerRun(t, db, another, 0, 0)
			stale := 0
			credit.ExpectedSeq = &stale
			switch damage {
			case "missing-seq":
				credit.ExpectedSeq = nil
			case "wrong-amount":
				credit.Amount++
			case "wrong-ref":
				credit.Ref += "other"
			case "fresh":
				credit.IdempotencyKey += "#a2"
				credit.Ref += "#a2"
			case "wrong-kind":
				idx := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, credit.IdempotencyKey), new(walletMoveIdempotencyDbo))
				if err := db.Get(t.Context(), idx); err != nil {
					t.Fatal(err)
				}
				idx.Data().(*walletMoveIdempotencyDbo).Kind = "debit"
				providerSet(t, db, idx)
			case "wrong-scope", "legacy-no-result", "missing-row":
				row := dal4wallet.NewTransactionEntry(req.Source.CustomerID, original.ID, new(dbo4wallet.WalletTransactionDbo))
				if err := db.Get(t.Context(), row.Record); err != nil {
					t.Fatal(err)
				}
				switch damage {
				case "wrong-scope":
					row.Data.Scope = "other"
					providerSet(t, db, row.Record)
				case "legacy-no-result":
					row.Data.Result = nil
					providerSet(t, db, row.Record)
				default:
					if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, row.Key) }); err != nil {
						t.Fatal(err)
					}
				}
			}
			auditBefore := providerReplayAuditSnapshot(t, db, req, original.ID)
			before := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
			state := providerPersistedState(t, db, req)
			event := providerEventRecord(t, db, req.Source.CustomerID, full.EventKey).Data().(*dbo4wallet.ProviderWalletEvent)
			_, err = CreditUserWallet(invoiceContext(db, req.Source.CustomerID), credit)
			if damage == "none" || damage == "missing-seq" || damage == "legacy-no-result" {
				if !errors.Is(err, ErrAlreadyProcessed) {
					t.Fatalf("historical replay: %v", err)
				}
				move, e := GetUserWalletMove(invoiceContext(db, req.Source.CustomerID), credit.IdempotencyKey)
				if damage == "legacy-no-result" {
					if e != nil || move.Data.Result != nil {
						t.Fatalf("legacy receipt absence was fabricated: %+v %v", move, e)
					}
				} else if e != nil || move.Data.Result == nil || *move.Data.Result != saved {
					t.Fatalf("historical receipt changed: %+v %v", move, e)
				}
			} else if err == nil || errors.Is(err, ErrAlreadyProcessed) {
				t.Fatalf("bad evidence accepted: %v", err)
			}
			if !reflect.DeepEqual(auditBefore, providerReplayAuditSnapshot(t, db, req, original.ID)) {
				t.Fatal("ordinary replay changed native rows, indices or participant projection")
			}
			if after := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency); after != before {
				t.Fatal("replay mutated wallet")
			}
			if providerPersistedState(t, db, req) != state || !reflect.DeepEqual(event, providerEventRecord(t, db, req.Source.CustomerID, full.EventKey).Data()) {
				t.Fatal("replay mutated owner evidence")
			}
		})
	}
}

func TestProviderWalletAppliedReceiptOmissionsAndBindings(t *testing.T) {
	for _, damage := range []string{"return-id", "return-key", "correction-id", "correction-key", "zero-correction-id", "zero-correction-key", "return-scope", "correction-scope", "return-kind", "correction-kind", "correction-ref", "progression", "negative-amount", "outflow-id", "absorption-id"} {
		t.Run(damage, func(t *testing.T) {
			zero := damage == "zero-correction-id" || damage == "zero-correction-key"
			db, req := providerGuardSetup(t, !zero)
			target := providerFull(req)
			a, k := 100, 100
			if zero {
				k = 0
			}
			switch damage {
			case "outflow-id":
				target = req
			case "absorption-id":
				target = providerAbsorb(req, 1)
			default:
				providerRun(t, db, target, a, k)
			}
			r := providerEventRecord(t, db, req.Source.CustomerID, target.EventKey)
			e := r.Data().(*dbo4wallet.ProviderWalletEvent)
			switch damage {
			case "return-id":
				e.ReturnRowID = ""
			case "return-key":
				e.ReturnKey = ""
			case "correction-id":
				e.CorrectionRowID = ""
			case "correction-key":
				e.CorrectionMoveKey = ""
			case "zero-correction-id":
				e.CorrectionRowID = "unexpected"
			case "zero-correction-key":
				e.CorrectionMoveKey = "unexpected"
			case "progression":
				e.BeforeReturned++
			case "negative-amount":
				e.Amount = -1
			case "outflow-id":
				e.OutflowRowID = ""
			case "absorption-id":
				e.AbsorptionRowID = ""
			default:
				key, id := e.ReturnKey, e.ReturnRowID
				if damage == "correction-scope" || damage == "correction-kind" || damage == "correction-ref" {
					key, id = e.CorrectionMoveKey, e.CorrectionRowID
				}
				if damage == "return-kind" || damage == "correction-kind" {
					idx := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, key), new(walletMoveIdempotencyDbo))
					if err := db.Get(t.Context(), idx); err != nil {
						t.Fatal(err)
					}
					idx.Data().(*walletMoveIdempotencyDbo).Kind = "credit"
					providerSet(t, db, idx)
				} else {
					row := dal4wallet.NewTransactionEntry(req.Source.CustomerID, id, new(dbo4wallet.WalletTransactionDbo))
					if err := db.Get(t.Context(), row.Record); err != nil {
						t.Fatal(err)
					}
					if damage == "correction-ref" {
						row.Data.Ref = "other"
					} else {
						row.Data.Scope = "other"
					}
					providerSet(t, db, row.Record)
				}
			}
			providerSet(t, db, r)
			called := false
			p := providerPrepare(func(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error) {
				called = true
				return ProviderWalletPlan{}, errors.New("should not prepare")
			})
			providerReject(t, db, target, p)
			if called {
				t.Fatal("incomplete native receipt reached participant")
			}
			if !reflect.DeepEqual(e, providerEventRecord(t, db, req.Source.CustomerID, target.EventKey).Data()) {
				t.Fatal("damaged evidence was repaired")
			}
		})
	}
}

// Direct private validation contracts cover malformed persisted shapes before
// I/O; these cases do not assert that public admission can create such data.
func TestProviderWalletStoredEventShapeContracts(t *testing.T) {
	db, req := providerGuardSetup(t, true)
	outflow := *providerEventRecord(t, db, req.Source.CustomerID, req.EventKey).Data().(*dbo4wallet.ProviderWalletEvent)
	absorption := *providerEventRecord(t, db, req.Source.CustomerID, providerAbsorb(req, 1).EventKey).Data().(*dbo4wallet.ProviderWalletEvent)
	providerRun(t, db, providerFull(req), 100, 100)
	full := *providerEventRecord(t, db, req.Source.CustomerID, req.Source.FullReturnKey).Data().(*dbo4wallet.ProviderWalletEvent)
	deferred := dbo4wallet.ProviderWalletEvent{Source: req.Source, Action: dbo4wallet.ProviderWalletFullReturn, Key: req.Source.FullReturnKey, TargetReturned: 100, Status: dbo4wallet.ProviderWalletDeferred}
	for _, e := range []dbo4wallet.ProviderWalletEvent{outflow, absorption, full, deferred} {
		if err := validateStoredProviderEvent(&e); err != nil {
			t.Fatalf("valid %s/%s: %v", e.Action, e.Status, err)
		}
	}
	for _, tc := range []struct {
		name   string
		base   dbo4wallet.ProviderWalletEvent
		damage func(*dbo4wallet.ProviderWalletEvent)
	}{
		{"deferred-row", deferred, func(e *dbo4wallet.ProviderWalletEvent) { e.ReturnRowID = "unexpected" }},
		{"invalid-status", full, func(e *dbo4wallet.ProviderWalletEvent) { e.Status = "unknown" }},
		{"absorption-money", absorption, func(e *dbo4wallet.ProviderWalletEvent) { e.Amount = 1; e.AfterReturned = 1 }},
		{"outflow-alias", outflow, func(e *dbo4wallet.ProviderWalletEvent) { e.AliasOf = "unexpected" }},
		{"outflow-partial-return", outflow, func(e *dbo4wallet.ProviderWalletEvent) { e.Amount = 40; e.AfterReturned = 40 }},
		{"full-empty", full, func(e *dbo4wallet.ProviderWalletEvent) { e.Amount = 0; e.Clawback = 0; e.BeforeReturned = 100 }},
		{"full-wrong-total", full, func(e *dbo4wallet.ProviderWalletEvent) { e.Amount = 90; e.Clawback = 0; e.AfterReturned = 90 }},
		{"full-wrong-alias", full, func(e *dbo4wallet.ProviderWalletEvent) { e.AliasOf = "unexpected" }},
		{"full-partial-without-alias", full, func(e *dbo4wallet.ProviderWalletEvent) { e.Amount = 60; e.Clawback = 0; e.BeforeReturned = 40 }},
		{"outflow-forbidden-return", outflow, func(e *dbo4wallet.ProviderWalletEvent) { e.ReturnKey = "unexpected" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.base
			tc.damage(&e)
			if !errors.Is(validateStoredProviderEvent(&e), ErrProviderWalletEvidence) {
				t.Fatal("malformed receipt shape accepted")
			}
		})
	}
	// An original-only replay and a completed absorption replay remain valid.
	if !providerRun(t, db, req, 0, 0).Replayed || !providerRun(t, db, providerAbsorb(req, 1), 0, 0).Replayed {
		t.Fatal("valid applied control did not replay")
	}
}

func TestProviderWalletAppliedOriginalRowIdentityCorruption(t *testing.T) {
	for _, abs := range []bool{false, true} {
		t.Run(map[bool]string{false: "outflow", true: "absorption"}[abs], func(t *testing.T) {
			db, req := providerGuardSetup(t, abs)
			target := req
			if abs {
				target = providerAbsorb(req, 1)
			}
			r := providerEventRecord(t, db, req.Source.CustomerID, target.EventKey)
			e := r.Data().(*dbo4wallet.ProviderWalletEvent)
			if abs {
				e.AbsorptionRowID = "other"
			} else {
				e.OutflowRowID = "other"
			}
			providerSet(t, db, r)
			providerReject(t, db, target, providerExplicitPlan(t, 0, 0))
		})
	}
}

func providerReplayAuditSnapshot(t *testing.T, db dal.DB, req ProviderWalletRequest, legacyRowID string) map[string]any {
	t.Helper()
	records := []record.Record{
		dal4wallet.NewTransactionEntry(req.Source.CustomerID, legacyRowID, new(dbo4wallet.WalletTransactionDbo)).Record,
		dal4wallet.NewTransactionEntry(req.Source.CustomerID, req.Source.FullReturnKey, new(dbo4wallet.WalletTransactionDbo)).Record,
		dal4wallet.NewTransactionEntry(req.Source.CustomerID, req.Source.CorrectionKey, new(dbo4wallet.WalletTransactionDbo)).Record,
		record.NewRecordWithData(providerProjectionKey(req.Source.CustomerID, req.Source.FullReturnKey), new(providerProjectionFixture)),
	}
	for _, key := range []string{req.Source.OutflowKey, "cm:wallet_withdrawal_absorbed:" + req.Source.OutflowRef, req.Source.FullReturnKey, req.Source.CorrectionKey} {
		records = append(records, record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, key), new(walletMoveIdempotencyDbo)))
	}
	out := make(map[string]any)
	for _, r := range records {
		if err := db.Get(t.Context(), r); err != nil {
			if record.IsNotFound(err) {
				out[r.Key().String()] = nil
				continue
			}
			t.Fatal(err)
		}
		out[r.Key().String()] = r.Data()
	}
	return out
}

func TestProviderWalletLegacyReplayReadFailuresRemainReadOnly(t *testing.T) {
	for fail := 1; fail <= 3; fail++ {
		t.Run(string(rune('0'+fail)), func(t *testing.T) {
			db, req := providerGuardSetup(t, false)
			credit := providerLegacyAbsorption(t, db, req)
			before := providerReplayAuditSnapshot(t, db, req, "legacy-credit-row")
			wallet := readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency)
			fault := &providerReadFaultDB{DB: db, fail: fail}
			if _, err := CreditUserWallet(invoiceContext(fault, req.Source.CustomerID), credit); !errors.Is(err, errProviderReadFault) {
				t.Fatalf("read %d failure escaped: %v", fail, err)
			}
			if fault.reads != fail || wallet != readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency) || !reflect.DeepEqual(before, providerReplayAuditSnapshot(t, db, req, "legacy-credit-row")) {
				t.Fatal("failed replay changed evidence")
			}
		})
	}
}
