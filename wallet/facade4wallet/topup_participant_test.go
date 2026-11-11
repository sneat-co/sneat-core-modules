package facade4wallet

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type topupPrepare func(context.Context, dal.ReadSession, WalletTopupFacts) (WalletTopupPlan, error)

func (f topupPrepare) Prepare(c context.Context, r dal.ReadSession, v WalletTopupFacts) (WalletTopupPlan, error) {
	return f(c, r, v)
}
func topupReq() WalletTopupRequest {
	return WalletTopupRequest{Topup: TopupUserWalletRequest{Currency: "EUR", Amount: 100, PaymentProviderChargeID: "pi_participant", PaymentMode: "test"}}
}
func topupNoop(apply bool) topupPrepare {
	return func(context.Context, dal.ReadSession, WalletTopupFacts) (WalletTopupPlan, error) {
		return WalletTopupPlan{Apply: apply, Commit: func(context.Context, dal.WriteSession, WalletTopupOutcome) error { return nil }}, nil
	}
}

func topupParticipantRoundtrip(t *testing.T, raw dal.DB, user string) {
	t.Helper()
	seedInvoiceUser(t, raw, user)
	db := &providerOrderDB{DB: raw}
	req := topupReq()
	ctx := invoiceContext(db, user)
	key := providerProjectionKey(user, "topup-projection")
	var captured *WalletTopupMove
	p := topupPrepare(func(c context.Context, r dal.ReadSession, f WalletTopupFacts) (WalletTopupPlan, error) {
		if _, ok := r.(dal.WriteSession); ok {
			t.Fatal("Prepare received writes")
		}
		if f.Request != req || f.Existing != nil || f.Proposed == nil || f.Proposed.Data.Result == nil {
			t.Fatal("missing proposed receipt", f)
		}
		captured = cloneWalletTopupMove(f.Proposed)
		if captured.Data.Result.Balance != 100 || captured.Data.Result.Held != 0 || captured.Data.Result.Available != 100 || captured.Data.Result.CashIn != 100 || captured.Data.Result.CashOut != 0 || captured.Data.Result.Seq != 1 || captured.Data.Result.Overdrawn != 0 || captured.Data.Result.Recovered != 0 {
			t.Fatal("receipt", captured)
		}
		f.Proposed.Data.Result.CashIn = 999 // participant cannot edit native staging
		if exists, e := r.Exists(c, key); e != nil || exists {
			t.Fatal("projection read", exists, e)
		}
		return WalletTopupPlan{Apply: true, Commit: func(c context.Context, w dal.WriteSession, o WalletTopupOutcome) error {
			if _, ok := w.(dal.ReadSession); ok {
				t.Fatal("Commit received reads")
			}
			if o.Replayed || !reflect.DeepEqual(o.Move, captured) {
				t.Fatal("outcome differs from proposed", o)
			}
			o.Move.Data.Result.CashIn = 777 // callback cannot edit returned/persisted receipt
			return w.Set(c, record.NewRecordWithData(key, &providerProjectionFixture{Evidence: []byte("atomic-owned-proof")}))
		}}, nil
	})
	out, err := ExecuteWalletTopup(ctx, req, p)
	if err != nil || out.Move == nil || out.Move.Data.Result.CashIn != 100 || db.userUpdates != 1 {
		t.Fatal("atomic credit", out, err, db.userUpdates)
	}
	row, err := GetUserTopupByChargeInSession(ctx, raw, req.Topup.PaymentProviderChargeID)
	if err != nil || row.ID != out.Move.TransactionID || !reflect.DeepEqual(*row.Data, out.Move.Data) {
		t.Fatal("persisted row/marker", row, err)
	}
	var projection providerProjectionFixture
	if err = raw.Get(ctx, record.NewRecordWithData(key, &projection)); err != nil || string(projection.Evidence) != "atomic-owned-proof" {
		t.Fatal("missing participant write", projection, err)
	}
	// Intervening provider activity cannot rewrite the original receipt.
	if _, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Currency: "EUR", Amount: 50, PaymentProviderChargeID: "pi_later", PaymentMode: "test"}); err != nil {
		t.Fatal(err)
	}
	updates := db.userUpdates
	req.LookupOnly = true
	replay, err := ExecuteWalletTopup(ctx, req, topupPrepare(func(_ context.Context, _ dal.ReadSession, f WalletTopupFacts) (WalletTopupPlan, error) {
		if f.Proposed != nil || !reflect.DeepEqual(f.Existing, captured) {
			t.Fatal("replay rebuilt current receipt", f)
		}
		return topupNoop(true)(ctx, nil, f)
	}))
	if err != nil || !replay.Replayed || !reflect.DeepEqual(replay.Move, captured) || db.userUpdates != updates {
		t.Fatal("historical replay", replay, err)
	}
	if _, _, err = TopupUserWallet(ctx, req.Topup); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatal("legacy duplicate behavior changed", err)
	}
}
func TestWalletTopupParticipantAtomicRoundtrip(t *testing.T) {
	topupParticipantRoundtrip(t, sneatcoretesting.NewMemoryDB(), "participant-buyer")
}

func TestWalletTopupParticipantDenialAndRollback(t *testing.T) {
	for _, kind := range []string{"prepare", "commit", "insert", "update", "decline", "nil-commit", "lookup-apply"} {
		t.Run(kind, func(t *testing.T) {
			raw := sneatcoretesting.NewMemoryDB()
			user := "topup-" + kind
			seedInvoiceUser(t, raw, user)
			req := topupReq()
			db := dal.DB(raw)
			sentinel := errors.New("owner rejected")
			key := providerProjectionKey(user, "not-committed")
			if kind == "insert" {
				db = &stagedFaultDB{DB: raw, failOnInsertCall: 2}
			}
			if kind == "update" {
				db = &stagedFaultDB{DB: raw, failOnUpdateCall: 1}
			}
			if kind == "lookup-apply" {
				req.LookupOnly = true
			}
			p := topupPrepare(func(_ context.Context, _ dal.ReadSession, f WalletTopupFacts) (WalletTopupPlan, error) {
				if kind == "prepare" {
					return WalletTopupPlan{}, sentinel
				}
				if kind == "lookup-apply" && (f.Existing != nil || f.Proposed != nil) {
					t.Fatal("lookup offered new credit")
				}
				plan := WalletTopupPlan{Apply: kind != "decline", Commit: func(c context.Context, w dal.WriteSession, o WalletTopupOutcome) error {
					if kind == "decline" {
						if o.Move != nil || o.Replayed {
							t.Fatal("decline received credit")
						}
						return nil
					}
					if err := w.Set(c, record.NewRecordWithData(key, &providerProjectionFixture{Returned: 100})); err != nil {
						return err
					}
					if kind == "update" {
						return nil
					}
					return sentinel
				}}
				if kind == "nil-commit" {
					plan.Commit = nil
				}
				return plan, nil
			})
			out, err := ExecuteWalletTopup(invoiceContext(db, user), req, p)
			if kind == "decline" {
				if err != nil || out.Move != nil {
					t.Fatal(out, err)
				}
			} else if err == nil || !reflect.DeepEqual(out, WalletTopupOutcome{}) {
				t.Fatal("failed transaction exposed receipt", out, err)
			}
			if w := readPersistedUserWallet(t, raw, user, "EUR"); w.Balance != 0 || w.CashIn != 0 || w.Seq != 0 {
				t.Fatal("failed/declined move persisted", w)
			}
			if exists, e := raw.Exists(t.Context(), newTopupChargeKey(user, req.Topup.PaymentProviderChargeID)); e != nil || exists {
				t.Fatal("failed marker persisted", exists, e)
			}
			if exists, e := raw.Exists(t.Context(), key); e != nil || exists {
				t.Fatal("failed participant persisted", exists, e)
			}
		})
	}
}

func TestWalletTopupParticipantLookupAndRecoveryBeforeChangedGuard(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	user := "recover-topup"
	seedInvoiceUser(t, db, user)
	ctx := invoiceContext(db, user)
	req := topupReq()
	req.LookupOnly = true
	empty, err := ExecuteWalletTopup(ctx, req, topupNoop(false))
	if err != nil || empty.Move != nil || empty.Replayed {
		t.Fatal(empty, err)
	}
	id, _, err := TopupUserWallet(ctx, req.Topup)
	if err != nil {
		t.Fatal(err)
	}
	for _, guardErr := range []error{errors.New("denied"), errors.New("unknown")} {
		got, err := ExecuteWalletTopup(ctx, req, topupPrepare(func(c context.Context, r dal.ReadSession, f WalletTopupFacts) (WalletTopupPlan, error) {
			if f.Existing == nil {
				return WalletTopupPlan{}, guardErr
			}
			return WalletTopupPlan{Apply: true, Commit: func(c context.Context, w dal.WriteSession, o WalletTopupOutcome) error {
				if !o.Replayed || o.Move.TransactionID != id {
					t.Fatal(o)
				}
				return w.Set(c, record.NewRecordWithData(providerProjectionKey(user, guardErr.Error()), &providerProjectionFixture{Evidence: []byte("recovered")}))
			}}, nil
		}))
		if err != nil || got.Move.TransactionID != id {
			t.Fatal("mutable guard hid real prior credit", got, err)
		}
	}
	if _, err = ExecuteWalletTopup(ctx, req, topupNoop(false)); !errors.Is(err, ErrWalletTopupEvidence) {
		t.Fatal("existing credit reclassified", err)
	}
	row, err := GetUserTopupByChargeInSession(ctx, db, req.Topup.PaymentProviderChargeID)
	if err != nil {
		t.Fatal(err)
	}
	row.Data.Result = nil
	if err = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(c, row.Record) }); err != nil {
		t.Fatal(err)
	}
	if _, err = ExecuteWalletTopup(ctx, req, topupNoop(true)); !errors.Is(err, ErrWalletTopupEvidence) {
		t.Fatal("missing historical receipt invented", err)
	}
}

type topupAdmissionFixture struct{ Allowed bool }

func TestWalletTopupParticipantRetryUsesFreshAdmission(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	user := "topup-retry"
	seedInvoiceUser(t, raw, user)
	key := providerProjectionKey(user, "admission")
	if err := raw.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, record.NewRecordWithData(key, &topupAdmissionFixture{Allowed: true}))
	}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	sentinel := errors.New("fresh persisted denial")
	// Explicit memory retry injection, not claimed to be an SDK transaction retry.
	db := &stagedFaultDB{DB: raw, failOnCommit: true, retryOnFail: true, betweenAttempts: func(d dal.DB) error {
		return d.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(c, record.NewRecordWithData(key, &topupAdmissionFixture{Allowed: false}))
		})
	}}
	out, err := ExecuteWalletTopup(invoiceContext(db, user), topupReq(), topupPrepare(func(c context.Context, r dal.ReadSession, f WalletTopupFacts) (WalletTopupPlan, error) {
		calls++
		if f.Existing != nil || f.Proposed == nil {
			t.Fatal("aborted native credit leaked into retry", f)
		}
		var admission topupAdmissionFixture
		if err := r.Get(c, record.NewRecordWithData(key, &admission)); err != nil {
			return WalletTopupPlan{}, err
		}
		if !admission.Allowed {
			return WalletTopupPlan{}, sentinel
		}
		return WalletTopupPlan{Apply: true, Commit: func(context.Context, dal.WriteSession, WalletTopupOutcome) error { return nil }}, nil
	}))
	if !errors.Is(err, sentinel) || calls != 2 || out.Move != nil {
		t.Fatal("retry reused admitted effect", out, err, calls)
	}
	if w := readPersistedUserWallet(t, raw, user, "EUR"); w.Balance != 0 || w.CashIn != 0 {
		t.Fatal("aborted credit survived retry", w)
	}
}

func TestWalletTopupParticipantSaturatedReceipt(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	user := "topup-saturation"
	seedInvoiceUser(t, db, user)
	registerCommittedMeScope(t)
	initPersistedWallet(t, db, user, "committedme:EUR", -1000, math.MaxInt, 0, math.MaxInt, 1000, 3)
	req := topupReq()
	req.Topup.Currency = "committedme:EUR"
	out, err := ExecuteWalletTopup(invoiceContext(db, user), req, topupNoop(true))
	if err != nil {
		t.Fatal(err)
	}
	want := dbo4wallet.WalletMoveResult{Balance: -900, Held: math.MaxInt, Available: math.MinInt, CashIn: 100, CashOut: math.MaxInt, Seq: 4, Recovered: 100}
	if out.Move == nil || out.Move.Data.Scope != "committedme" || out.Move.Data.Result == nil || *out.Move.Data.Result != want {
		t.Fatal("native saturation changed", out)
	}
	got, err := GetUserTopupByChargeInSession(invoiceContext(db, user), db, req.Topup.PaymentProviderChargeID)
	if err != nil || *got.Data.Result != want {
		t.Fatal("persisted saturation", got, err)
	}
}

func TestWalletTopupParticipantInputAndBindingRefusals(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	user := "topup-bindings"
	seedInvoiceUser(t, db, user)
	ctx := invoiceContext(db, user)
	req := topupReq()
	var absent topupPrepare
	emptyUser := selectedTransactionUser("")
	for _, tc := range []struct {
		ctx facade.ContextWithUser
		req WalletTopupRequest
		p   WalletTopupParticipant
	}{{nil, req, topupNoop(true)}, {ctx, req, nil}, {ctx, req, absent}, {&selectedTransactionContext{ContextWithUser: ctx, principal: &emptyUser}, req, topupNoop(true)}} {
		if _, err := ExecuteWalletTopup(tc.ctx, tc.req, tc.p); err == nil {
			t.Fatal("missing dependency accepted")
		}
	}
	for _, change := range []func(*WalletTopupRequest){func(r *WalletTopupRequest) { r.Topup.Amount = 0 }, func(r *WalletTopupRequest) { r.Topup.Currency = "" }, func(r *WalletTopupRequest) { r.Topup.PaymentProviderChargeID = "bad/charge" }} {
		bad := req
		change(&bad)
		if _, err := ExecuteWalletTopup(ctx, bad, topupNoop(true)); err == nil {
			t.Fatal("bad request accepted")
		}
	}
	if _, err := ExecuteWalletTopup(ctx, req, topupNoop(true)); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*WalletTopupRequest){func(r *WalletTopupRequest) { r.Topup.Amount++ }, func(r *WalletTopupRequest) { r.Topup.Currency = "USD" }, func(r *WalletTopupRequest) { r.Topup.PaymentMode = "live" }} {
		bad := req
		change(&bad)
		if _, err := ExecuteWalletTopup(ctx, bad, topupNoop(true)); !errors.Is(err, ErrWalletTopupEvidence) {
			t.Fatal("conflicting replay accepted", err)
		}
	}
	// A foreign principal sees no marker/row, and lookup cannot manufacture it.
	foreign := "other-topup-owner"
	seedInvoiceUser(t, db, foreign)
	req.LookupOnly = true
	out, err := ExecuteWalletTopup(invoiceContext(db, foreign), req, topupNoop(false))
	if err != nil || out.Move != nil {
		t.Fatal("foreign receipt exposed", out, err)
	}
	// Corrupt marker relation must refuse even in lookup-only mode.
	marker := new(topupChargeDbo)
	if err = db.Get(ctx, record.NewRecordWithData(newTopupChargeKey(user, req.Topup.PaymentProviderChargeID), marker)); err != nil {
		t.Fatal(err)
	}
	marker.TransactionID = "missing-row"
	if err = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, record.NewRecordWithData(newTopupChargeKey(user, req.Topup.PaymentProviderChargeID), marker))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = ExecuteWalletTopup(ctx, req, topupNoop(true)); err == nil {
		t.Fatal("missing canonical row accepted")
	}
}

func TestCloneWalletTopupMoveDetachedRefundTime(t *testing.T) {
	at := time.Now()
	move := &WalletTopupMove{TransactionID: "historical", Data: dbo4wallet.WalletTransactionDbo{RefundedAt: &at}}
	got := cloneWalletTopupMove(move)
	*got.Data.RefundedAt = at.Add(time.Hour)
	if *move.Data.RefundedAt != at {
		t.Fatal("refund time aliases")
	}
	if cloneWalletTopupMove(nil) != nil {
		t.Fatal("absence invented")
	}
}

func TestWalletTopupParticipantMessengerAndGlobalBotGuard(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	user := "messenger-topup"
	seedInvoiceUser(t, db, user)
	req := WalletTopupRequest{Topup: TopupUserWalletRequest{Currency: "XTR", Amount: 100, MessengerChargeID: "tg-topup-native", BotPlatform: "telegram", BotCode: "native-fixture-bot", MessengerUserID: "origin-payer", InvoicePayload: "issued-invoice"}}
	out, err := ExecuteWalletTopup(invoiceContext(db, user), req, topupNoop(true))
	if err != nil || out.Move == nil || out.Move.Data.MessengerChargeID != req.Topup.MessengerChargeID || out.Move.Data.AppID != req.Topup.BotCode {
		t.Fatal(out, err)
	}
	req.LookupOnly = true
	replay, err := ExecuteWalletTopup(invoiceContext(db, user), req, topupNoop(true))
	if err != nil || !replay.Replayed || !reflect.DeepEqual(out.Move, replay.Move) {
		t.Fatal(replay, err)
	}
	foreign := "messenger-foreign"
	seedInvoiceUser(t, db, foreign)
	req.LookupOnly = false
	if _, err = ExecuteWalletTopup(invoiceContext(db, foreign), req, topupPrepare(func(context.Context, dal.ReadSession, WalletTopupFacts) (WalletTopupPlan, error) {
		t.Fatal("globally duplicate bot charge reached admission")
		return WalletTopupPlan{}, nil
	})); !errors.Is(err, ErrAlreadyProcessed) {
		t.Fatal("global bot dedup changed", err)
	}
	if w := readPersistedUserWallet(t, db, foreign, "XTR"); w.Balance != 0 {
		t.Fatal("foreign bot charge credited", w)
	}
}
func TestWalletTopupParticipantNativePreflightFailure(t *testing.T) {
	raw := sneatcoretesting.NewMemoryDB()
	user := "topup-read-failure"
	seedInvoiceUser(t, raw, user)
	fault := &providerReadFaultDB{DB: raw, fail: 2}
	if _, err := ExecuteWalletTopup(invoiceContext(fault, user), topupReq(), topupNoop(true)); !errors.Is(err, errProviderReadFault) {
		t.Fatal("failed marker read admitted credit", err)
	}
	if w := readPersistedUserWallet(t, raw, user, "EUR"); w.Balance != 0 || w.CashIn != 0 {
		t.Fatal("read failure credited wallet", w)
	}
}
