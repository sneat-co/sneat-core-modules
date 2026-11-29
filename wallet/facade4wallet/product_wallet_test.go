package facade4wallet

import (
	"context"
	"errors"
	"math"
	"strings"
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
	"github.com/stretchr/testify/require"
)

// Per-product wallets (founder, 2026-11-29): every primitive takes a Product,
// core builds the key "{product}:{CUR}", and two products never cross.

func ppUser(t *testing.T, id string) (dal.DB, facade.ContextWithUser) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, id)
	return db, invoiceContext(db, id)
}

func ppWallet(t *testing.T, db dal.DB, id string) map[string]dbo4wallet.WalletItem {
	t.Helper()
	u := dbo4userus.NewUserEntry(id)
	require.NoError(t, db.Get(t.Context(), u.Record))
	return u.Data.Wallet
}

func TestProductWallets_TopUpIsolatedPerProduct(t *testing.T) {
	db, ctx := ppUser(t, "pp-topup")
	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 5000, PaymentProviderChargeID: "c1", PaymentMode: PaymentModeTest})
	require.NoError(t, err)
	require.Equal(t, 5000, bal)
	_, bal, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "qnastage", Currency: "EUR", Amount: 700, PaymentProviderChargeID: "c2"})
	require.NoError(t, err)
	require.Equal(t, 700, bal)
	txnID, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 30, PaymentProviderChargeID: "c3"}) // general wallet
	require.NoError(t, err)
	require.Equal(t, 30, bal)

	w := ppWallet(t, db, "pp-topup")
	require.Equal(t, 5000, w["committedme:EUR"].Balance)
	require.Equal(t, 5000, w["committedme:EUR"].CashIn)
	require.Equal(t, 700, w["qnastage:EUR"].Balance)
	require.Equal(t, 30, w["sneat:EUR"].Balance)
	require.Len(t, w, 3)

	// Side records carry the product, the general wallet included.
	plain := dal4wallet.NewTransactionEntry("pp-topup", txnID, new(dbo4wallet.WalletTransactionDbo))
	require.NoError(t, db.Get(t.Context(), plain.Record))
	require.Equal(t, "sneat", plain.Data.Product)
	rows, err := ListUserTransactions(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Len(t, TransactionsOfProduct(rows, "committedme"), 1)
	require.Len(t, TransactionsOfProduct(rows, "qnastage"), 1)
	require.Len(t, TransactionsOfProduct(rows, "sneat"), 1)
	require.Empty(t, TransactionsOfProduct(rows, "nobody"))
	charge := new(topupChargeDbo)
	require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(newTopupChargeKey("pp-topup", "c1"), charge)))
	require.Equal(t, "committedme", charge.Product)
	require.NoError(t, charge.Validate())
	charge.Product = "Bad Slug"
	require.Error(t, charge.Validate())
}

func TestProductWallets_TopUpRefusals(t *testing.T) {
	_, ctx := ppUser(t, "pp-refuse")
	for name, req := range map[string]TopupUserWalletRequest{
		"unregistered product": {Product: "nobody", Currency: "EUR", Amount: 1, PaymentProviderChargeID: "x"},
		"top-up disabled":      {Product: "askstage", Currency: "EUR", Amount: 1, PaymentProviderChargeID: "x"},
		"currency not offered": {Product: "qnastage", Currency: "USD", Amount: 1, PaymentProviderChargeID: "x"},
		"game coins":           {Product: "committedme", Currency: dbo4wallet.GameCoinCurrency, Amount: 1, PaymentProviderChargeID: "x"},
		"bad slug":             {Product: "Committed Me", Currency: "EUR", Amount: 1, PaymentProviderChargeID: "x"},
	} {
		_, _, err := TopupUserWallet(ctx, req)
		require.Error(t, err, name)
	}
}

func TestProductWallets_TopUpWorkerRefusesUnregisteredProductAndOverflow(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "", 0)
	// The worker is also reached directly by the bot settlement, so it checks the key itself.
	_, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "nobody", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "w1"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)

	params = seedParams("u1", "committedme:EUR", math.MaxInt-4)
	_, _, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "w2"})
	require.ErrorContains(t, err, "balance overflow")
	require.Equal(t, math.MaxInt-4, params.User.Data.Wallet["committedme:EUR"].Balance)

	params.User.Data.Wallet["committedme:EUR"] = dbo4wallet.WalletItem{Balance: 1, CashIn: math.MaxInt - 4}
	_, _, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "w3"})
	require.ErrorContains(t, err, "cashIn overflow")

	// The same overflow guards the general wallet.
	params = seedParams("u1", "EUR", math.MaxInt)
	_, _, err = runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 1, PaymentProviderChargeID: "w4"})
	require.ErrorContains(t, err, "balance overflow")
}

func TestProductWallets_SpendCreditWithdrawNeverCross(t *testing.T) {
	db, ctx := ppUser(t, "pp-cross")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 1000, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	// AskStage money arrives by an internal credit (its top-ups are disabled).
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "askstage", Currency: "EUR", Amount: 400, IdempotencyKey: "ask-credit", Operation: "gift"})
	require.NoError(t, err)

	// A CommittedMe spend can never use AskStage money, and vice versa.
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1400, IdempotencyKey: "s-over", Operation: "fee"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "askstage", Currency: "EUR", Amount: 401, IdempotencyKey: "s-over2", Operation: "fee"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1, IdempotencyKey: "s-plain", Operation: "fee"})
	require.ErrorIs(t, err, ErrInsufficientFunds, "the general wallet is empty")
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Currency: "EUR", Amount: 1, IdempotencyKey: "s-none", Operation: "fee"})
	require.ErrorIs(t, err, dbo4wallet.ErrProductRequired, "an empty product is refused")

	bal, err := SpendFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 300, IdempotencyKey: "s1", Operation: "fee"})
	require.NoError(t, err)
	require.Equal(t, 700, bal)
	w := ppWallet(t, db, "pp-cross")
	require.Equal(t, 700, w["committedme:EUR"].Balance)
	require.Equal(t, 400, w["askstage:EUR"].Balance)

	// Withdrawal ceiling is per wallet: AskStage has no paid-in cash.
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "askstage", Currency: "EUR", Amount: 100, IdempotencyKey: "w-ask", Operation: "refund"})
	require.ErrorIs(t, err, ErrWithdrawalExceedsPaidIn)
	bal, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 700, IdempotencyKey: "w-cm", Operation: "refund"})
	require.NoError(t, err)
	require.Zero(t, bal)
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1, IdempotencyKey: "w-cm2", Operation: "refund"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	w = ppWallet(t, db, "pp-cross")
	require.Equal(t, 700, w["committedme:EUR"].CashOut)
	require.Equal(t, 400, w["askstage:EUR"].Balance)
	require.Zero(t, w["askstage:EUR"].CashOut)

	// The journal and the receipt carry the product.
	rows, err := ListUserTransactions(ctx, 20)
	require.NoError(t, err)
	require.Len(t, TransactionsOfProduct(rows, "askstage"), 1)
	marker := new(walletMoveIdempotencyDbo)
	require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(newWalletIdempotencyKey("pp-cross", "s1"), marker)))
	require.Equal(t, "committedme", marker.Product)
	require.NoError(t, marker.Validate())
	marker.Product = "NOT OK"
	require.Error(t, marker.Validate())

	// Game coins live in games:COIN only; no other product reaches them and
	// games offers nothing else.
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: dbo4wallet.GameCoinCurrency, Amount: 5, IdempotencyKey: "coin-p", Operation: "win"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "games", Currency: dbo4wallet.TelegramStarsCurrency, Amount: 5, IdempotencyKey: "games-xtr", Operation: "win"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "games", Currency: dbo4wallet.GameCoinCurrency, Amount: 5, IdempotencyKey: "coin", Operation: "win"})
	require.NoError(t, err)
	require.Equal(t, 5, ppWallet(t, db, "pp-cross")["games:COIN"].Balance)
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "games", Currency: dbo4wallet.GameCoinCurrency, Amount: 5, IdempotencyKey: "coin-w", Operation: "cash"})
	require.ErrorIs(t, err, dbo4wallet.ErrGameCurrencyNotAllowed)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "games", Currency: dbo4wallet.GameCoinCurrency, Amount: 5, PaymentProviderChargeID: "coin-t"})
	require.Error(t, err, "coins are never bought")
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "nobody", Currency: "EUR", Amount: 5, IdempotencyKey: "np", Operation: "win"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
}

func TestProductWallets_PromoPurchaseAndCancelStayInTheirWallet(t *testing.T) {
	db, ctx := ppUser(t, "pp-promo")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 1000, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "qnastage", Currency: "EUR", Amount: 1000, PaymentProviderChargeID: "t2"})
	require.NoError(t, err)
	promo, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{Product: "committedme", Currency: "EUR", Amount: 200, IdempotencyKey: "g1", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "g1"}})
	require.NoError(t, err)
	require.Equal(t, 200, promo)
	_, err = GrantPromoCredit(ctx, GrantPromoCreditRequest{Product: "nobody", Currency: "EUR", Amount: 200, IdempotencyKey: "g2", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "g2"}})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
	w := ppWallet(t, db, "pp-promo")
	require.Equal(t, 200, w["committedme:EUR"].PromoAmount)
	require.Zero(t, w["qnastage:EUR"].PromoAmount)

	// QnAStage cannot spend CommittedMe's promo credit: price 1100 is short.
	res, err := PayFromWallet(ctx, WalletPurchaseRequest{Product: "qnastage", Currency: "EUR", Price: 1100, IdempotencyKey: "p-short", Operation: "buy"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	require.Equal(t, 100, res.Card)
	require.Zero(t, res.Promo)

	res, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "committedme", Currency: "EUR", Price: 600, IdempotencyKey: "p1", Operation: "buy"})
	require.NoError(t, err)
	require.Equal(t, 200, res.Promo)
	require.Equal(t, 400, res.Paid)
	// Replaying the key under another product is a conflict, not a second spend.
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "qnastage", Currency: "EUR", Price: 600, IdempotencyKey: "p1", Operation: "buy"})
	require.ErrorIs(t, err, ErrPurchaseConflict)
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "committedme", Currency: "EUR", Price: 600, IdempotencyKey: "p1", Operation: "buy"})
	require.ErrorIs(t, err, ErrAlreadyProcessed)
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "nobody", Currency: "EUR", Price: 1, IdempotencyKey: "p-np", Operation: "buy"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)

	w = ppWallet(t, db, "pp-promo")
	require.Equal(t, 600, w["committedme:EUR"].Balance)
	require.Equal(t, 1000, w["qnastage:EUR"].Balance)

	purchase := new(dbo4wallet.WalletPurchaseDbo)
	require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(newWalletIdempotencyKey("pp-promo", "p1"), purchase)))
	require.Equal(t, "committedme", purchase.Product)
	require.NoError(t, purchase.Validate())

	// The cancel names no product: it restores into the wallet that paid.
	cres, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
	require.NoError(t, err)
	require.Equal(t, 1000, cres.Balance)
	require.Equal(t, 200, cres.PromoAmount)
	w = ppWallet(t, db, "pp-promo")
	require.Equal(t, 1000, w["committedme:EUR"].Balance)
	require.Equal(t, 1000, w["qnastage:EUR"].Balance)
	require.Empty(t, w["EUR"].Promos)
	rows, err := ListUserTransactions(ctx, 20)
	require.NoError(t, err)
	require.Len(t, TransactionsOfProduct(rows, "committedme"), 4) // top-up, grant, purchase, cancel
}

func TestProductWallets_GeneralWalletIsSneatBesideProductKeys(t *testing.T) {
	db, ctx := ppUser(t, "pp-plain")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 900, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "XTR", Amount: 50, PaymentProviderChargeID: "t1x"})
	require.NoError(t, err)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 100, PaymentProviderChargeID: "t2"})
	require.NoError(t, err)
	res, err := PayFromWallet(ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 900, IdempotencyKey: "plain-buy", Operation: "buy"})
	require.NoError(t, err)
	require.Equal(t, 900, res.Paid)
	// A sneat purchase cannot reach the product money.
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "sneat", Currency: "EUR", Price: 1, IdempotencyKey: "plain-buy2", Operation: "buy"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Currency: "EUR", Price: 1, IdempotencyKey: "plain-buy3", Operation: "buy"})
	require.ErrorIs(t, err, dbo4wallet.ErrProductRequired)
	_, err = CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "plain-buy"})
	require.NoError(t, err)
	w := ppWallet(t, db, "pp-plain")
	require.Equal(t, 900, w["sneat:EUR"].Balance)
	require.Equal(t, 50, w["sneat:XTR"].Balance)
	require.Equal(t, 100, w["committedme:EUR"].Balance)
	require.NotContains(t, w, "EUR")
	user := dbo4userus.NewUserEntry("pp-plain")
	require.NoError(t, db.Get(t.Context(), user.Record))
	require.Equal(t, 100, user.Data.GetProductBalance("committedme", "EUR"))
}

func TestProductWallets_CancelFailsClosedWhenStoredProductIsNotRegistered(t *testing.T) {
	db, ctx := ppUser(t, "pp-gone")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 100, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	_, err = PayFromWallet(ctx, WalletPurchaseRequest{Product: "committedme", Currency: "EUR", Price: 100, IdempotencyKey: "p1", Operation: "buy"})
	require.NoError(t, err)
	// A purchase record whose product slug is valid but unregistered.
	purchase := new(dbo4wallet.WalletPurchaseDbo)
	key := newWalletIdempotencyKey("pp-gone", "p1")
	require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(key, purchase)))
	purchase.Product = "retired"
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, record.NewRecordWithData(key, purchase))
	}))
	_, err = CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "p1"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
}

func ppEarning(id, product string, amount int, releaseAt time.Time) RecordEarningRequest {
	return RecordEarningRequest{
		EarningID: id, Kind: dbo4wallet.EarningKindReferralCommission, Product: product, ProductRef: "ref/" + id,
		Currency: dbo4wallet.EUR, Amount: amount, BaseMinor: amount * 10, BaseKind: dbo4wallet.EarningBaseKindAfterVAT, RateBP: 1000,
		EarnedAt: releaseAt.Add(-48 * time.Hour), ReleaseAt: releaseAt,
	}
}

func TestProductWallets_EarningsLandInTheirProductWallet(t *testing.T) {
	db, ctx := ppUser(t, "pp-earn")
	past := time.Now().Add(-time.Hour)
	_, err := RecordEarning(ctx, ppEarning("e-cm", "committedme", 1000, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("e-qna", "qnastage", 300, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("e-cancel", "committedme", 50, time.Now().Add(24*time.Hour)))
	require.NoError(t, err)
	w := ppWallet(t, db, "pp-earn")
	require.Equal(t, 1050, w["committedme:EUR"].Held)
	require.Equal(t, 300, w["qnastage:EUR"].Held)
	require.NotContains(t, w, "EUR")

	// An earning of an unregistered product fails closed.
	_, err = RecordEarning(ctx, ppEarning("e-bad", "nobody", 10, past))
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)

	res, err := CancelEarning(ctx, CancelEarningRequest{EarningID: "e-cancel", Reason: "refunded"})
	require.NoError(t, err)
	require.Equal(t, 1000, res.Held)

	released, more, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, released)
	require.False(t, more)
	w = ppWallet(t, db, "pp-earn")
	require.Equal(t, dbo4wallet.WalletItem{Balance: 1000, EarnedIn: 1000}, w["committedme:EUR"])
	require.Equal(t, dbo4wallet.WalletItem{Balance: 300, EarnedIn: 300}, w["qnastage:EUR"])
	rows, err := ListUserTransactions(ctx, 20)
	require.NoError(t, err)
	require.Len(t, TransactionsOfProduct(rows, "committedme"), 1)
	require.Len(t, TransactionsOfProduct(rows, "qnastage"), 1)

	// Released QnAStage earnings are not CommittedMe money.
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1001, IdempotencyKey: "over", Operation: "fee"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "qnastage", Currency: "EUR", Amount: 300, IdempotencyKey: "payout", Operation: "payout"})
	require.NoError(t, err)
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "qnastage", Currency: "EUR", Amount: 1, IdempotencyKey: "payout2", Operation: "payout"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
}

func TestProductWallets_EarningWithRetiredProductFailsClosedOnCancelAndRelease(t *testing.T) {
	db, ctx := ppUser(t, "pp-retired")
	past := time.Now().Add(-time.Hour)
	_, err := RecordEarning(ctx, ppEarning("e1", "committedme", 100, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("e2", "committedme", 100, past))
	require.NoError(t, err)
	for _, id := range []string{"e1", "e2"} {
		entry := dal4wallet.NewEarningEntry("pp-retired", id, new(dbo4wallet.EarningDbo))
		require.NoError(t, db.Get(t.Context(), entry.Record))
		entry.Data.Product = "retired"
		require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(c, entry.Record)
		}))
	}
	_, err = CancelEarning(ctx, CancelEarningRequest{EarningID: "e1", Reason: "x"})
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
	_, _, err = ReleaseDueEarnings(ctx)
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
}

func TestProductWallets_ServiceWithdrawalAndCombinedReturnBindProduct(t *testing.T) {
	db, ctx := ppUser(t, "pp-svc")
	user := "pp-svc"
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 1000, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	op := "wd_" + strings.Repeat("b", 64)
	run := func(product string, movement ServiceWithdrawalMovement) error {
		return db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			return ApplyProductServiceWithdrawalTx(facade.NewContextWithUserID(c, user), tx, product, op, "EUR", 400, movement)
		})
	}
	require.ErrorIs(t, run("nobody", ReserveServiceWithdrawal), dbo4wallet.ErrScopedCurrencyNotAllowed)
	require.ErrorIs(t, run("qnastage", ReserveServiceWithdrawal), ErrInsufficientFunds, "QnAStage has no wallet record")
	require.NoError(t, run("committedme", ReserveServiceWithdrawal))
	require.NoError(t, run("committedme", ReserveServiceWithdrawal), "an exact replay is a no-op")
	// A receipt written for CommittedMe cannot be replayed for another product.
	require.ErrorContains(t, run("qnastage", BookServiceWithdrawal), "binding differs")
	require.NoError(t, run("committedme", BookServiceWithdrawal))
	w := ppWallet(t, db, "pp-svc")
	require.Equal(t, 600, w["committedme:EUR"].Balance)
	require.Equal(t, 400, w["committedme:EUR"].CashOut)
	require.Equal(t, 400, w["committedme:EUR"].ServiceNetOutMinor)
	require.NotContains(t, w, "EUR")
	// The unchanged signature still addresses the general wallet.
	require.ErrorIs(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return ApplyProductServiceWithdrawalTx(facade.NewContextWithUserID(c, user), tx, "sneat", "wd_"+strings.Repeat("c", 64), "EUR", 1, ReserveServiceWithdrawal)
	}), ErrInsufficientFunds)

	// Combined purchase return credits and holds in the named product wallet.
	op2 := "wd_" + strings.Repeat("d", 64)
	credit := WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 250, IdempotencyKey: "return-1", Operation: "purchase-return"}
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return CreditAndReserveServiceWithdrawalTx(facade.NewContextWithUserID(c, user), tx, credit, op2)
	}))
	w = ppWallet(t, db, "pp-svc")
	require.Equal(t, 600, w["committedme:EUR"].Balance, "credited 250 then held 250")
	bad := credit
	bad.Product = "nobody"
	require.ErrorIs(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return CreditAndReserveServiceWithdrawalTx(facade.NewContextWithUserID(c, user), tx, bad, op2)
	}), dbo4wallet.ErrScopedCurrencyNotAllowed)
}

func TestProductWallets_DirectPaymentRefusesProduct(t *testing.T) {
	req := DirectPaymentRequest{Product: "committedme", Operation: "pay", Currency: "EUR", Amount: 5, AppPlatform: "tg", AppID: "bot"}
	require.ErrorContains(t, req.Validate(), dbo4wallet.ErrScopedCurrencyNotAllowed.Error())
	req.Product = ""
	require.NoError(t, req.Validate())
}

func TestProductWallets_BotSettlementCreditsTheProductWallet(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	b := invoiceBinding()
	seedInvoiceUser(t, db, b.AppUserID)
	ctx := invoiceContext(db, b.AppUserID)
	payload, err := IssueBotWalletInvoice(ctx, b, "")
	require.NoError(t, err)
	got, err := SettleBotWalletInvoice(ctx, BotWalletInvoiceSettlement{Product: "committedme", Binding: b, InvoicePayload: payload, MessengerChargeID: "tg1"})
	require.NoError(t, err)
	require.Equal(t, b.Amount, got.Balance)
	w := ppWallet(t, db, b.AppUserID)
	require.Equal(t, b.Amount, w["committedme:"+b.Currency].Balance)
	require.NotContains(t, w, b.Currency)
}

func TestProductWallets_GetBalanceAndItemAccessors(t *testing.T) {
	w := dbo4wallet.WithWallet{Wallet: map[string]dbo4wallet.WalletItem{"committedme:EUR": {Balance: 7}, "sneat:EUR": {Balance: 3}}}
	require.Equal(t, 7, w.GetProductBalance("committedme", "EUR"))
	require.Equal(t, 3, w.GetProductBalance("sneat", "EUR"))
	require.Zero(t, w.GetProductBalance("", "EUR"))
	require.Zero(t, w.GetProductBalance("nobody", "EUR"))
	item, err := w.WalletItemOf("committedme", "EUR")
	require.NoError(t, err)
	require.Equal(t, 7, item.Balance)
	_, err = w.WalletItemOf("nobody", "EUR")
	require.True(t, errors.Is(err, dbo4wallet.ErrScopedCurrencyNotAllowed))
	_, err = w.WalletItemOf("", "EUR")
	require.ErrorIs(t, err, dbo4wallet.ErrProductRequired)
}

// Replay binding (Astra M3, Fable m1): an idempotency key or charge id already
// used for another product, currency or amount is a CONFLICT, never "already
// processed" (callers treat ErrAlreadyProcessed as "the money moved").
func TestProductWallets_ReplayBindsProductCurrencyAndAmount(t *testing.T) {
	_, ctx := ppUser(t, "pp-replay")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 5000, PaymentProviderChargeID: "t1"})
	require.NoError(t, err)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 50, PaymentProviderChargeID: "t-plain"})
	require.NoError(t, err)

	src := dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "x"}
	type op func(product, currency string, amount int) error
	move := func(f func(facade.ContextWithUser, WalletMoveRequest) (int, error), key string) op {
		return func(product, currency string, amount int) error {
			_, err := f(ctx, WalletMoveRequest{Product: product, Currency: currency, Amount: amount, IdempotencyKey: key, Operation: "op"})
			return err
		}
	}
	ops := map[string]op{
		"spend":    move(SpendFromUserWallet, "k-spend"),
		"credit":   move(CreditUserWallet, "k-credit"),
		"withdraw": move(WithdrawFromUserWallet, "k-withdraw"),
		"promo": func(product, currency string, amount int) error {
			_, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{Product: product, Currency: currency, Amount: amount, IdempotencyKey: "k-promo", Source: src})
			return err
		},
		"topup": func(product, currency string, amount int) error {
			_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: product, Currency: currency, Amount: amount, PaymentProviderChargeID: "k-topup"})
			return err
		},
	}
	for name, do := range ops {
		t.Run(name, func(t *testing.T) {
			// Spend/withdraw need funds; the first call uses committedme EUR 100.
			require.NoError(t, do("committedme", "EUR", 100))
			require.ErrorIs(t, do("committedme", "EUR", 100), ErrAlreadyProcessed, "exact replay")
			for what, args := range map[string]struct {
				product, currency string
				amount            int
			}{
				"other product":  {"askstage", "EUR", 100},
				"general wallet": {"sneat", "EUR", 100},
				"other amount":   {"committedme", "EUR", 101},
				"other currency": {"committedme", "USD", 100},
			} {
				err := do(args.product, args.currency, args.amount)
				if name == "topup" && args.product == "askstage" {
					// askstage has top-ups disabled; the key refusal still is not "already processed".
					require.Error(t, err, what)
					require.NotErrorIs(t, err, ErrAlreadyProcessed, what)
					continue
				}
				require.ErrorIs(t, err, ErrIdempotencyConflict, name+" "+what)
				require.NotErrorIs(t, err, ErrAlreadyProcessed, name+" "+what)
			}
		})
	}

}

// An old marker has no product field. A replay against it is ALWAYS a conflict:
// never ErrAlreadyProcessed (the money did not move in a product wallet) and
// never a plain-key write.
func TestProductWallets_LegacyMarkerWithoutProductIsAlwaysAConflict(t *testing.T) {
	db, ctx := ppUser(t, "pp-legacy")
	now := time.Now()
	move := &walletMoveIdempotencyDbo{Kind: "credit", Currency: "EUR", Amount: 7}
	move.CreatedAt = now
	charge := &topupChargeDbo{Currency: "EUR", Amount: 7}
	charge.CreatedAt = now
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(c, record.NewRecordWithData(newWalletIdempotencyKey("pp-legacy", "old-key"), move)); err != nil {
			return err
		}
		return tx.Insert(c, record.NewRecordWithData(newTopupChargeKey("pp-legacy", "old-charge"), charge))
	}))
	_, err := CreditUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 7, IdempotencyKey: "old-key", Operation: "gift"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	require.NotErrorIs(t, err, ErrAlreadyProcessed)
	_, err = GrantPromoCredit(ctx, GrantPromoCreditRequest{Product: "sneat", Currency: "EUR", Amount: 7, IdempotencyKey: "old-key", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "x"}})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, _, err = TopupUserWallet(ctx, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 7, PaymentProviderChargeID: "old-charge"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	require.NotErrorIs(t, err, ErrAlreadyProcessed)
	require.Empty(t, ppWallet(t, db, "pp-legacy"), "nothing was written, plain or otherwise")
}

func TestProductWallets_TopUpReplayAcrossRegisteredProducts(t *testing.T) {
	_, ctx := ppUser(t, "pp-topup-replay")
	req := TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 100, PaymentProviderChargeID: "c1"}
	_, _, err := TopupUserWallet(ctx, req)
	require.NoError(t, err)
	req.Product = "qnastage"
	_, _, err = TopupUserWallet(ctx, req)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

func TestProductWallets_BotSettlementReplayBindsProduct(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	b := invoiceBinding()
	seedInvoiceUser(t, db, b.AppUserID)
	ctx := invoiceContext(db, b.AppUserID)
	payload, err := IssueBotWalletInvoice(ctx, b, "")
	require.NoError(t, err)
	req := BotWalletInvoiceSettlement{Product: "committedme", Binding: b, InvoicePayload: payload, MessengerChargeID: "tg1"}
	first, err := SettleBotWalletInvoice(ctx, req)
	require.NoError(t, err)

	// Exact replay is acknowledged.
	again, err := SettleBotWalletInvoice(ctx, req)
	require.NoError(t, err)
	require.True(t, again.AlreadyProcessed)
	require.Equal(t, first.TransactionID, again.TransactionID)

	// Another registered product (here the general wallet) is a conflict.
	other := req
	other.Product = "sneat"
	_, err = SettleBotWalletInvoice(ctx, other)
	require.ErrorIs(t, err, ErrIdempotencyConflict)

	// An empty product is refused before the replay branch.
	other.Product = ""
	_, err = SettleBotWalletInvoice(ctx, other)
	require.ErrorIs(t, err, dbo4wallet.ErrProductRequired)

	// An unregistered product is refused before the replay branch.
	other.Product = "nobody"
	_, err = SettleBotWalletInvoice(ctx, other)
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)

	// A missing charge record on a settled admission surfaces as an error.
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(c, newTopupChargeKey(b.AppUserID, ""+req.MessengerChargeID))
	}))
	_, err = SettleBotWalletInvoice(ctx, req)
	require.ErrorContains(t, err, "settled topup charge")
}

func TestProductWallets_ReplayMarkerReadErrors(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	boom := errors.New("get boom")
	params := seedParams("u1", "EUR", 100)
	_, _, err := runTopup(t, db, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "r1"})
	require.NoError(t, err)
	_ = db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		fctx := facade.NewContextWithUserID(c, "u1")
		_, _, err = topupUserWalletTxWorker(fctx, &faultyTx{ReadwriteTransaction: tx, failGet: boom}, params, TopupUserWalletRequest{Product: "sneat", Currency: "EUR", Amount: 5, PaymentProviderChargeID: "r1"})
		return err
	})
	require.ErrorIs(t, err, boom)
}

// A direct payment never touches a wallet balance, so it keeps no product: it
// writes an equal credit/debit pair and no wallet key.
func TestProductWallets_DirectPaymentTouchesNoWalletAndKeepsNoProduct(t *testing.T) {
	db, ctx := ppUser(t, "pp-direct")
	_, err := RecordDirectPayment(ctx, DirectPaymentRequest{Operation: "pay", Currency: "EUR", Amount: 5, AppPlatform: "tg", AppID: "bot"})
	require.NoError(t, err)
	require.Empty(t, ppWallet(t, db, "pp-direct"))
	rows, err := ListUserTransactions(ctx, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	for _, r := range rows {
		require.Empty(t, r.Data.Product)
	}
	require.Len(t, TransactionsOfProduct(rows, ""), 2)
}

// Two product keys of one user update in ONE transaction without interfering.
func TestProductWallets_TwoProductKeysInOneTransaction(t *testing.T) {
	db, ctx := ppUser(t, "pp-two")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 500, PaymentProviderChargeID: "a"})
	require.NoError(t, err)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "askstage", Currency: "EUR", Amount: 300, IdempotencyKey: "b", Operation: "gift"})
	require.NoError(t, err)
	// Earnings of both products recorded and released in one release transaction.
	past := time.Now().Add(-time.Hour)
	_, err = RecordEarning(ctx, ppEarning("two-cm", "committedme", 100, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("two-as", "askstage", 40, past))
	require.NoError(t, err)
	released, _, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, released)
	w := ppWallet(t, db, "pp-two")
	require.Equal(t, 600, w["committedme:EUR"].Balance)
	require.Equal(t, 340, w["askstage:EUR"].Balance)
}

// An unregistered host (a process that never called RegisterScope) cannot run
// the user worker for a user holding a product key: the stored product is
// rejected on load, before the callback. Pinned expected behaviour.
func TestProductWallets_UnregisteredHostFailsUserWorker(t *testing.T) {
	_, ctx := ppUser(t, "pp-host")
	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 500, PaymentProviderChargeID: "a"})
	require.NoError(t, err)
	dbo4wallet.ResetScopeRegistry()
	t.Cleanup(registerTestProducts)
	ran := false
	err = dal4userus.RunUserWorker(ctx, true, func(facade.ContextWithUser, dal.ReadwriteTransaction, *dal4userus.UserWorkerParams) error {
		ran = true
		return nil
	})
	require.Error(t, err)
	require.ErrorContains(t, err, "user record loaded from DB is not valid", "the stored product is rejected on load")
	require.ErrorContains(t, err, "fields=[wallet]")
	require.False(t, ran, "the callback never runs")
}

// A cancelled purchase whose stored product is missing is a failure, never
// "already processed" (the stored wallet cannot be resolved).
func TestProductWallets_CancelledPurchaseWithoutProductIsNotAlreadyProcessed(t *testing.T) {
	db, ctx := ppUser(t, "pp-cancelled")
	cancelledAt := time.Now()
	p := &dbo4wallet.WalletPurchaseDbo{CreatedAt: cancelledAt.Add(-time.Hour), Kind: dbo4wallet.WalletPurchaseKind, Currency: "EUR", Amount: 10, PaidAmount: 10, TransactionID: "t", CancelledAt: &cancelledAt}
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, record.NewRecordWithData(newWalletIdempotencyKey("pp-cancelled", "old-p"), p))
	}))
	_, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "old-p"})
	require.ErrorIs(t, err, dbo4wallet.ErrProductRequired)
	require.NotErrorIs(t, err, ErrAlreadyProcessed)
}

// A release batch holding an earning of an unregistered product fails closed
// with an error that names the product; nothing is released.
func TestProductWallets_ReleaseBatchFailsClosedNamingUnregisteredProduct(t *testing.T) {
	db, ctx := ppUser(t, "pp-batch")
	past := time.Now().Add(-time.Hour)
	_, err := RecordEarning(ctx, ppEarning("b1", "committedme", 100, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("b2", "qnastage", 70, past))
	require.NoError(t, err)
	entry := dal4wallet.NewEarningEntry("pp-batch", "b2", new(dbo4wallet.EarningDbo))
	require.NoError(t, db.Get(t.Context(), entry.Record))
	entry.Data.Product = "gone"
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, entry.Record)
	}))
	released, _, err := ReleaseDueEarnings(ctx)
	require.Error(t, err)
	require.ErrorIs(t, err, dbo4wallet.ErrScopedCurrencyNotAllowed)
	require.ErrorContains(t, err, `"gone"`)
	require.Zero(t, released)
	w := ppWallet(t, db, "pp-batch")
	require.Equal(t, 100, w["committedme:EUR"].Held, "nothing released")
}

func TestProductWallets_PurchaseRequestValidation(t *testing.T) {
	_, ctx := ppUser(t, "pp-purchase-validate")
	for name, req := range map[string]WalletPurchaseRequest{
		"no currency": {Product: "sneat", Price: 1, IdempotencyKey: "k"},
		"no product":  {Currency: "EUR", Price: 1, IdempotencyKey: "k"},
		"zero price":  {Product: "sneat", Currency: "EUR", IdempotencyKey: "k"},
		"bad key":     {Product: "sneat", Currency: "EUR", Price: 1, IdempotencyKey: "a/b"},
	} {
		_, err := PayFromWallet(ctx, req)
		require.Error(t, err, name)
	}
}

// The replay check also binds the move kind: a credit replayed as a spend (or
// as a promo grant) is a conflict, not "already processed".
func TestProductWallets_ReplayBindsKind(t *testing.T) {
	_, ctx := ppUser(t, "pp-kind")
	_, err := CreditUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "kind-k", Operation: "gift"})
	require.NoError(t, err)
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "kind-k", Operation: "fee"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = WithdrawFromUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "kind-k", Operation: "cash"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = GrantPromoCredit(ctx, GrantPromoCreditRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "kind-k", Source: dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "x"}})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 100, IdempotencyKey: "kind-k", Operation: "gift"})
	require.ErrorIs(t, err, ErrAlreadyProcessed)
}

// Same kind, product, currency and amount but another operation is a collision
// (a daily grant must not swallow an award that reuses its key); the exact
// replay is still "already processed". Promo grants always carry the same
// operation, and top-up markers have a single operation, so neither has this gap.
func TestProductWallets_ReplayBindsOperation(t *testing.T) {
	_, ctx := ppUser(t, "pp-op")
	credit := func(op string) error {
		_, err := CreditUserWallet(ctx, WalletMoveRequest{Product: "games", Currency: "COIN", Amount: 100, IdempotencyKey: "same-key", Operation: op})
		return err
	}
	require.NoError(t, credit("coin_daily_grant"))
	require.ErrorIs(t, credit("coin_daily_grant"), ErrAlreadyProcessed)
	err := credit("coin_award")
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	require.NotErrorIs(t, err, ErrAlreadyProcessed)
}
