//go:build integration

package facade4wallet

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/stretchr/testify/require"
	"github.com/strongo/random"
)

// TestProductKeyColonMapKeyFirestoreEmulator is the step-0 proof of the
// per-product wallet design: a map key containing ':' (wallet["committedme:EUR"])
// must survive dalgo Set, field-path updates and whole-item updates on the
// real Firestore emulator.
func TestProductKeyColonMapKeyFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	ctx := t.Context()
	type doc struct {
		Wallet map[string]dbo4wallet.WalletItem `firestore:"wallet"`
	}
	key := record.NewKeyWithID("ppw_colon_proof", "u-"+random.ID(10))
	const pk = "committedme:EUR"

	// Set (insert) with a colon key beside a plain key.
	rec := record.NewRecordWithData(key, &doc{Wallet: map[string]dbo4wallet.WalletItem{
		"EUR": {Balance: 7},
		pk:    {Balance: 100, CashIn: 100},
	}})
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, rec)
	}))
	read := func() map[string]dbo4wallet.WalletItem {
		out := record.NewRecordWithData(key, &doc{})
		require.NoError(t, db.Get(ctx, out))
		return out.Data().(*doc).Wallet
	}
	w := read()
	require.Equal(t, 100, w[pk].Balance)
	require.Equal(t, 7, w["EUR"].Balance)

	// Field-path update of a leaf inside the colon key.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(c, key, []update.Update{update.ByFieldPath([]string{"wallet", pk, "balance"}, 250)})
	}))
	w = read()
	require.Equal(t, 250, w[pk].Balance)
	require.Equal(t, 100, w[pk].CashIn)
	require.Equal(t, 7, w["EUR"].Balance)

	// Dotted-string field name, as written in the brief.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(c, key, []update.Update{update.ByFieldName("wallet."+pk+".balance", 300)})
	}))
	require.Equal(t, 300, read()[pk].Balance)

	// Whole-item update, then a new colon key created by field path.
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Update(c, key, []update.Update{
			update.ByFieldPath([]string{"wallet", pk}, dbo4wallet.WalletItem{Balance: 5, Held: 2}),
			update.ByFieldPath([]string{"wallet", "askstage:EUR"}, dbo4wallet.WalletItem{Balance: 9}),
		})
	}))
	w = read()
	require.Equal(t, dbo4wallet.WalletItem{Balance: 5, Held: 2}, w[pk])
	require.Equal(t, 9, w["askstage:EUR"].Balance)
	require.Equal(t, 7, w["EUR"].Balance)
}

// TestProductWalletPrimitivesFirestoreEmulator drives the real primitives with
// a product key through dalgo's field-path updates on the Firestore emulator.
func TestProductWalletPrimitivesFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "ppw-emu-" + random.ID(10)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, _, err := TopupUserWallet(ctx, TopupUserWalletRequest{Product: "committedme", Currency: "EUR", Amount: 2000, PaymentProviderChargeID: "emu-" + userID})
	require.NoError(t, err)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "qnastage", Currency: "EUR", Amount: 300, IdempotencyKey: "credit-" + userID, Operation: "gift"})
	require.NoError(t, err)
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 500, IdempotencyKey: "spend-" + userID, Operation: "fee"})
	require.NoError(t, err)
	_, err = SpendFromUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 1600, IdempotencyKey: "over-" + userID, Operation: "fee"})
	require.ErrorIs(t, err, ErrInsufficientFunds)
	past := time.Now().Add(-time.Hour)
	_, err = RecordEarning(ctx, ppEarning("emu-e-"+userID, "committedme", 700, past))
	require.NoError(t, err)
	released, _, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)

	require.Equal(t, dbo4wallet.WalletItem{Balance: 2200, CashIn: 2000, EarnedIn: 700, LastTransaction: dbo4wallet.LastTransaction{ProviderPaymentChargeID: "emu-" + userID}}, readCommittedWallet(t, db, userID, "committedme:EUR"))
	require.Equal(t, 300, readCommittedWallet(t, db, userID, "qnastage:EUR").Balance)
	require.Zero(t, readCommittedWallet(t, db, userID, "EUR").Balance)
}

// TestTwoProductKeysOneTransactionFirestoreEmulator releases earnings of two
// products in one release batch, so a single Firestore transaction updates two
// product keys of the same user (field paths wallet.committedme:EUR and
// wallet.qnastage:EUR), and proves a cross-product replay is a conflict there.
func TestTwoProductKeysOneTransactionFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "ppw-two-" + random.ID(10)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)
	past := time.Now().Add(-time.Hour)
	_, err := RecordEarning(ctx, ppEarning("two-cm-"+userID, "committedme", 400, past))
	require.NoError(t, err)
	_, err = RecordEarning(ctx, ppEarning("two-qs-"+userID, "qnastage", 250, past))
	require.NoError(t, err)
	released, more, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, released)
	require.False(t, more)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 400, EarnedIn: 400}, readCommittedWallet(t, db, userID, "committedme:EUR"))
	require.Equal(t, dbo4wallet.WalletItem{Balance: 250, EarnedIn: 250}, readCommittedWallet(t, db, userID, "qnastage:EUR"))

	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "committedme", Currency: "EUR", Amount: 10, IdempotencyKey: "replay-" + userID, Operation: "gift"})
	require.NoError(t, err)
	_, err = CreditUserWallet(ctx, WalletMoveRequest{Product: "qnastage", Currency: "EUR", Amount: 10, IdempotencyKey: "replay-" + userID, Operation: "gift"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

// TestEarningVatFieldsFirestoreEmulator stores a supplier-VAT earning on the
// real emulator: vatPercent and vatMinor round-trip, Held rises by the credit,
// and an equal replay after a rate change returns the stored values.
func TestEarningVatFieldsFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "vat-emu-" + random.ID(10)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)
	past := time.Now().Add(-time.Hour)
	req := ppEarning("vat-e-"+userID, "committedme", 4000, past)
	req.Kind, req.BaseMinor, req.BaseKind, req.RateBP = dbo4wallet.EarningKindService, 0, "", 0
	req.VatPercent = "23"
	held, err := RecordEarning(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 4920, held)

	entry := dal4wallet.NewEarningEntry(userID, req.EarningID, new(dbo4wallet.EarningDbo))
	require.NoError(t, db.Get(t.Context(), entry.Record))
	stored := entry.Data
	require.Equal(t, 4000, stored.Amount)
	require.Equal(t, "23", stored.VatPercent)
	require.Equal(t, 920, stored.VatMinor)

	req.VatPercent = "20" // the supplier changed rate: a replay moves nothing
	_, err = RecordEarning(ctx, req)
	require.ErrorIs(t, err, ErrAlreadyProcessed)
	require.Equal(t, 4920, readCommittedWallet(t, db, userID, "committedme:EUR").Held)

	released, _, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 4920, EarnedIn: 4920}, readCommittedWallet(t, db, userID, "committedme:EUR"))
}

// TestLegacyEarningWithoutVatFieldsFirestoreEmulator releases an earning stored
// before the VAT fields existed: it reads as unconfirmed, credit = amount.
func TestLegacyEarningWithoutVatFieldsFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "vat-legacy-" + random.ID(10)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)
	past := time.Now().Add(-time.Hour)
	legacy := &dbo4wallet.EarningDbo{
		Kind: dbo4wallet.EarningKindService, Product: "committedme", ProductRef: "session/legacy", Currency: dbo4wallet.EUR,
		Amount: 700, EarnedAt: past.Add(-48 * time.Hour), ReleaseAt: past, RecordedAt: past.Add(-47 * time.Hour), Status: dbo4wallet.EarningStatusHeld,
	}
	entry := dal4wallet.NewEarningEntry(userID, "legacy-"+userID, legacy)
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(c, entry.Record); err != nil {
			return err
		}
		return tx.Update(c, dbo4userus.NewUserKey(userID), []update.Update{
			update.ByFieldPath([]string{"wallet", "committedme:EUR"}, dbo4wallet.WalletItem{Held: 700}),
		})
	}))
	released, _, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)
	require.Equal(t, dbo4wallet.WalletItem{Balance: 700, EarnedIn: 700}, readCommittedWallet(t, db, userID, "committedme:EUR"))
}
