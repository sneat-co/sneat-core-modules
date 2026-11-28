//go:build integration

package facade4wallet

import (
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/stretchr/testify/require"
	"github.com/strongo/random"
	"google.golang.org/api/option"
)

func newWalletEmulatorDB(t *testing.T) dal.DB {
	t.Helper()
	emulatorHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if emulatorHost == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is not set")
	}
	host, _, err := net.SplitHostPort(emulatorHost)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	project := os.Getenv("GCLOUD_PROJECT")
	require.True(t, strings.HasPrefix(project, "demo-"))
	client, err := firestore.NewClient(t.Context(), project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return dalgo2firestore.NewDatabase("(default)", client)
}

func TestEarningsFirestoreEmulatorRoundtrip(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "earnings-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	now := time.Now().UTC()
	req := RecordEarningRequest{
		EarningID:    "emu-earn-1",
		Kind:         dbo4wallet.EarningKindReferralCommission,
		Product:      "askstage",
		ProductRef:   "attr/emu-earn-1",
		Currency:     dbo4wallet.EUR,
		Amount:       1000,
		BaseAfterVat: 10000,
		RateBP:       1000,
		EarnedAt:     now.Add(-2 * time.Hour),
		ReleaseAt:    now.Add(-time.Hour),
	}

	held, err := RecordEarning(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1000, held)

	afterRecord := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 1000, afterRecord.Held)
	require.Equal(t, 0, afterRecord.EarnedIn)
	require.Equal(t, 0, afterRecord.Balance)

	released, more, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)
	require.False(t, more)

	afterRelease := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 0, afterRelease.Held)
	require.Equal(t, 1000, afterRelease.EarnedIn)
	require.Equal(t, 1000, afterRelease.Balance)

	stored := getEarning(t, db, userID, req.EarningID)
	require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
	require.NotNil(t, stored.ReleasedAt)

	released, more, err = ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, released)
	require.False(t, more)
}

func TestPromoCreditFirestoreEmulatorRoundtrip(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	cet := time.FixedZone("CET", 3600)
	exp := time.Now().Add(24*time.Hour + 456*time.Nanosecond).In(cet)
	wantExp := dbo4wallet.CanonicalTime(exp)
	source := dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-1"}

	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-g1",
		ExpiresAt:      &exp,
		Source:         source,
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	afterGrant := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 1000, afterGrant.Balance)
	require.Equal(t, 500, afterGrant.PromoAmount)
	require.Len(t, afterGrant.Promos, 1)
	require.NotNil(t, afterGrant.Promos[0].ExpiresAt)
	require.True(t, afterGrant.Promos[0].ExpiresAt.Equal(wantExp), "after grant ExpiresAt=%v want=%v", afterGrant.Promos[0].ExpiresAt, wantExp)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	afterPay := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 700, afterPay.Balance)
	require.Equal(t, 0, afterPay.PromoAmount)
	require.Len(t, afterPay.Promos, 1)
	require.Equal(t, 500, afterPay.Promos[0].Redeemed)
	require.Equal(t, 0, afterPay.Promos[0].Remaining)
	require.NotNil(t, afterPay.Promos[0].ExpiresAt)
	require.True(t, afterPay.Promos[0].ExpiresAt.Equal(wantExp), "after pay ExpiresAt=%v want=%v", afterPay.Promos[0].ExpiresAt, wantExp)

	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-p1"})
	require.NoError(t, err)
	require.Equal(t, 500, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Equal(t, 0, cancelRes.ForfeitedPromo)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 500, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 1000, afterCancel.Balance)
	require.Equal(t, 500, afterCancel.PromoAmount)
	require.Len(t, afterCancel.Promos, 1)
	got := afterCancel.Promos[0]
	require.Equal(t, "promo-emu-g1", got.ID)
	require.Equal(t, 500, got.Amount)
	require.Equal(t, 0, got.Redeemed)
	require.Equal(t, 500, got.Remaining)
	require.Equal(t, dbo4wallet.EUR, got.Currency)
	require.Equal(t, source, got.Source)
	require.NotNil(t, got.ExpiresAt)
	require.True(t, got.ExpiresAt.Equal(wantExp), "after cancel ExpiresAt=%v want=%v", got.ExpiresAt, wantExp)
	require.True(t, got.GrantedAt.Equal(afterGrant.Promos[0].GrantedAt))
	require.Equal(t, afterGrant.Promos, afterCancel.Promos)
}

const emulatorPromoExpiryTTL = 5 * time.Second

func TestPromoCreditFirestoreEmulatorExpiredCancelForfeit(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-exp-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	exp := time.Now().UTC().Add(emulatorPromoExpiryTTL)
	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-exp-g1",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-exp-1"},
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-exp-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	if wait := time.Until(exp.Add(200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}

	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-exp-p1"})
	require.NoError(t, err)
	require.Equal(t, 500, cancelRes.ForfeitedPromo)
	require.Equal(t, 0, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Empty(t, cancelRes.MissingPromoCredits)
	require.Empty(t, cancelRes.MissingPromoUses)
	require.Equal(t, []PrunedPromoCredit{{CreditID: "promo-emu-exp-g1", Remaining: 0}}, cancelRes.PrunedPromoCredits)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 0, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Empty(t, afterCancel.Promos)
	require.Equal(t, 0, afterCancel.PromoAmount)
	require.Equal(t, 1000, afterCancel.Balance)
}

func TestPromoCreditFirestoreEmulatorPrunedCancelGrantRecord(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-pruned-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	exp := time.Now().UTC().Add(emulatorPromoExpiryTTL)
	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-pruned-g1",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-pruned-1"},
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-pruned-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	if wait := time.Until(exp.Add(200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}

	// Second promo write after expiry prunes promo-emu-pruned-g1 from the user's wallet.
	promoAmt, err = GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Currency:       dbo4wallet.EUR,
		Amount:         200,
		IdempotencyKey: "promo-emu-pruned-g2",
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op-emu-pruned-2"},
	})
	require.NoError(t, err)
	require.Equal(t, 200, promoAmt)

	afterPrune := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 700, afterPrune.Balance)
	require.Equal(t, 200, afterPrune.PromoAmount)
	require.Len(t, afterPrune.Promos, 1)
	require.Equal(t, "promo-emu-pruned-g2", afterPrune.Promos[0].ID)

	// Cancel the first purchase: promo-emu-pruned-g1 is absent on entry, so
	// CancelWalletPurchaseTx must read its grant idempotency record in Firestore
	// before any write, forfeit the promo part, and restore the paid part.
	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-pruned-p1"})
	require.NoError(t, err)
	require.Equal(t, []string{"promo-emu-pruned-g1"}, cancelRes.MissingPromoCredits)
	require.Equal(t, []dbo4wallet.PromoUse{{CreditID: "promo-emu-pruned-g1", Amount: 500}}, cancelRes.MissingPromoUses)
	require.Equal(t, 500, cancelRes.ForfeitedPromo)
	require.Equal(t, 0, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Empty(t, cancelRes.PrunedPromoCredits)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 200, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.NoError(t, afterCancel.Validate())
	require.Equal(t, 1000, afterCancel.Balance)
	require.Equal(t, 200, afterCancel.PromoAmount)
	require.Len(t, afterCancel.Promos, 1)
	require.Equal(t, "promo-emu-pruned-g2", afterCancel.Promos[0].ID)
	require.Equal(t, 200, afterCancel.Promos[0].Remaining)
	require.Equal(t, 0, afterCancel.Promos[0].Redeemed)

	purchase := new(dbo4wallet.WalletPurchaseDbo)
	err = db.Get(t.Context(), record.NewRecordWithData(newWalletIdempotencyKey(userID, "promo-emu-pruned-p1"), purchase))
	require.NoError(t, err)
	require.NotNil(t, purchase.CancelledAt)
}
