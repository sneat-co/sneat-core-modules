package facade4wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/botcharges"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type replayTraceDB struct {
	dal.DB
	keys   []string
	writes int
}
type replayTraceTx struct {
	dal.ReadwriteTransaction
	trace *replayTraceDB
}

func (db *replayTraceDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, &replayTraceTx{ReadwriteTransaction: tx, trace: db})
	}, opts...)
}
func (tx *replayTraceTx) Exists(ctx context.Context, key *record.Key) (bool, error) {
	tx.trace.keys = append(tx.trace.keys, key.String())
	return tx.ReadwriteTransaction.Exists(ctx, key)
}
func (tx *replayTraceTx) Get(ctx context.Context, r record.Record) error {
	tx.trace.keys = append(tx.trace.keys, r.Key().String())
	return tx.ReadwriteTransaction.Get(ctx, r)
}
func (tx *replayTraceTx) Insert(ctx context.Context, row record.Record, opts ...dal.InsertOption) error {
	tx.trace.writes++
	return tx.ReadwriteTransaction.Insert(ctx, row, opts...)
}
func (tx *replayTraceTx) Set(ctx context.Context, row record.Record) error {
	tx.trace.writes++
	return tx.ReadwriteTransaction.Set(ctx, row)
}

// Retained user charge markers, not retired bot/journal records or the wallet's
// overwritten last-transaction pointer, fence a redelivered provider charge.
func TestRetainedUserChargeMarkerFencesReplayWithEmptyNewJournals(t *testing.T) {
	for _, oldJournal := range []bool{false, true} {
		t.Run(map[bool]string{false: "journals-absent", true: "old-journal-decoy"}[oldJournal], func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			if oldJournal {
				if err := raw.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(ctx, record.NewRecordWithData(record.NewKeyWithID("moneyEvents", "old-event"), map[string]any{"sent": true}))
				}); err != nil {
					t.Fatal(err)
				}
			}
			db, err := firestorepolicy.ProtectRootCollections(raw)
			if err != nil {
				t.Fatal(err)
			}
			params := seedParams("retained-user", "EUR", 0)
			first := TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 500, PaymentProviderChargeID: "original-provider", PaymentMode: PaymentModeLive}
			firstID, balance, err := runTopup(t, db, params, first)
			if err != nil || balance != 500 {
				t.Fatalf("original credit: %d %v", balance, err)
			}
			if _, balance, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 300, PaymentProviderChargeID: "intervening-provider", PaymentMode: PaymentModeLive}); err != nil || balance != 800 {
				t.Fatalf("intervening credit: %d %v", balance, err)
			}
			marker := newTopupChargeKey(params.User.ID, first.PaymentProviderChargeID)
			if marker.String() != "users/retained-user/ext/wallet/walletTopupChargeKeys/original-provider" {
				t.Fatal(marker)
			}
			var retained topupChargeDbo
			if err := raw.Get(t.Context(), record.NewRecordWithData(marker, &retained)); err != nil || retained.TransactionID != firstID || retained.PaymentMode != PaymentModeLive {
				t.Fatalf("retained marker=%+v %v", retained, err)
			}
			// The new global bot and payment journals contain no record of the charge.
			for _, key := range []*record.Key{record.NewKeyWithID("botPlatforms", "telegram"), record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "bots"), "platforms", "telegram"), record.NewKeyWithID("ext", "paymentus")} {
				if exists, err := raw.Exists(t.Context(), key); err != nil || exists {
					t.Fatalf("unexpected journal authority: %s %v %v", key, exists, err)
				}
			}
			if processed, err := botcharges.IsProcessedCharge(t.Context(), db, "telegram", "SneatBot", first.PaymentProviderChargeID); err != nil || processed {
				t.Fatalf("new bot journal not empty: %v %v", processed, err)
			}
			first.BotPlatform, first.BotCode = "telegram", "SneatBot"
			traced := &replayTraceDB{DB: db}
			if _, _, err = runTopup(t, traced, params, first); !errors.Is(err, ErrAlreadyProcessed) {
				t.Fatalf("old provider charge recredited: %v", err)
			}
			wallet := params.User.Data.Wallet["sneat:EUR"]
			if wallet.Balance != 800 || wallet.CashIn != 800 || wallet.LastTransaction.ProviderPaymentChargeID != "intervening-provider" {
				t.Fatalf("replay changed wallet: %+v", wallet)
			}
			if traced.writes != 0 || len(traced.keys) != 1 || traced.keys[0] != marker.String() {
				t.Fatalf("replay did not stop at retained fence: writes=%d reads=%v", traced.writes, traced.keys)
			}
		})
	}
}
