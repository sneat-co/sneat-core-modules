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

func TestProviderWalletCanonicalFullAliasIndexBinding(t *testing.T) {
	for _, damage := range []string{"none", "missing-index", "empty-transaction", "missing-row", "rebound-valid-row", "kind", "amount", "currency", "operation"} {
		t.Run(damage, func(t *testing.T) {
			db, req := providerGuardSetup(t, true)
			first := providerBank(req, 40)
			providerRun(t, db, first, 40, 40)
			final := providerBank(req, 100)
			completed := providerRun(t, db, final, 60, 60)
			historical := *completed.Moves[0].Data.Result
			providerRun(t, db, providerFull(req), 0, 0)
			// Current native state must not stand in for the historical final tranche.
			later := req
			later.Source.OutflowKey = "dispute:later:out"
			later.Source.OutflowRef = "wallet_chargeback:later"
			later.Source.FullReturnKey = "dispute:later:in"
			later.Source.CorrectionKey = "later-correction"
			later.EventKey = later.Source.OutflowKey
			providerRun(t, db, later, 0, 0)
			full := providerFull(req)
			recovered, err := GetUserWalletMove(invoiceContext(db, req.Source.CustomerID), req.Source.FullReturnKey)
			if err != nil || recovered.ID != completed.Moves[0].TransactionID || recovered.Data.Result == nil || *recovered.Data.Result != historical {
				t.Fatalf("canonical historical lookup disagrees: %+v %v", recovered, err)
			}
			idx := record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, req.Source.FullReturnKey), new(walletMoveIdempotencyDbo))
			if err := db.Get(t.Context(), idx); err != nil {
				t.Fatal(err)
			}
			m := idx.Data().(*walletMoveIdempotencyDbo)
			switch damage {
			case "missing-index":
				if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(c, idx.Key()) }); err != nil {
					t.Fatal(err)
				}
			case "empty-transaction":
				m.TransactionID = ""
			case "missing-row":
				m.TransactionID = "absent-native-return"
			case "rebound-valid-row":
				earlier, err := GetUserWalletMove(invoiceContext(db, req.Source.CustomerID), first.EventKey)
				if err != nil {
					t.Fatal(err)
				}
				m.TransactionID = earlier.ID
			case "kind":
				m.Kind = "provider_return"
			case "amount":
				m.Amount--
			case "currency":
				m.Currency = "USD"
			case "operation":
				m.Operation = "other"
			}
			if damage != "none" && damage != "missing-index" {
				providerSet(t, db, idx)
			}
			before := providerAliasAuditSnapshot(t, db, req)
			if damage == "none" {
				replay := providerRun(t, db, full, 0, 0)
				if !replay.Replayed || replay.Event.AliasOf != final.EventKey || len(replay.Moves) != 2 || replay.Moves[0].Data.Result == nil || *replay.Moves[0].Data.Result != historical {
					t.Fatalf("canonical replay disagrees: %+v", replay)
				}
			} else {
				prepared, committed := false, false
				p := providerPrepare(func(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error) {
					prepared = true
					return ProviderWalletPlan{Evidence: []byte("unexpected"), Commit: func(context.Context, dal.WriteSession, ProviderWalletOutcome) error {
						committed = true
						return errors.New("unexpected commit")
					}}, nil
				})
				providerReject(t, db, full, p)
				if prepared || committed {
					t.Fatal("invalid canonical index reached participant")
				}
			}
			if !reflect.DeepEqual(before, providerAliasAuditSnapshot(t, db, req)) {
				t.Fatal("canonical replay repaired or changed wallet/source/event/row/index/projection evidence")
			}
		})
	}
}

func providerAliasAuditSnapshot(t *testing.T, db dal.DB, req ProviderWalletRequest) map[string]any {
	t.Helper()
	out := map[string]any{"wallet": readPersistedUserWallet(t, db, req.Source.CustomerID, req.Source.Currency), "source": providerPersistedState(t, db, req)}
	keys := []string{req.Source.OutflowKey, providerAbsorb(req, 1).EventKey, req.Source.FullReturnKey, providerBank(req, 40).EventKey, providerBank(req, 100).EventKey, req.Source.CorrectionKey + ":returned:40", req.Source.CorrectionKey + ":returned:100"}
	for _, key := range keys {
		records := []record.Record{
			record.NewRecordWithData(newWalletIdempotencyKey(req.Source.CustomerID, key), new(walletMoveIdempotencyDbo)),
			record.NewRecordWithData(dal4wallet.NewProviderWalletEventKey(req.Source.CustomerID, key), new(dbo4wallet.ProviderWalletEvent)),
			record.NewRecordWithData(providerProjectionKey(req.Source.CustomerID, key), new(providerProjectionFixture)),
			dal4wallet.NewTransactionEntry(req.Source.CustomerID, key, new(dbo4wallet.WalletTransactionDbo)).Record,
		}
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
	}
	return out
}
