package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/invitus/contract4invitus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/logus"
)

func TestGrantInviteGiftTx_GrantsCreditAndLogsPrunedAfterCommit(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-gift-prune"
	seedInvoiceUser(t, db, userID)

	// Seed an already-expired promo credit so GrantInviteGiftTx prunes it.
	past := time.Now().UTC().Add(-2 * time.Hour)
	expiredAt := past.Add(time.Minute)
	seeded := dbo4wallet.WalletItem{
		PromoAmount: 250,
		Promos: []dbo4wallet.PromoCredit{{
			ID:        "old-expired-credit",
			Amount:    250,
			Remaining: 250,
			Currency:  dbo4wallet.EUR,
			Source:    dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
			GrantedAt: dbo4wallet.CanonicalTime(past),
			ExpiresAt: dbo4wallet.CanonicalTimePtr(&expiredAt),
		}},
	}
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry(userID)
		return tx.Update(c, u.Record.Key(), []update.Update{update.ByFieldPath([]string{"wallet", "committedme:EUR"}, seeded)})
	}); err != nil {
		t.Fatal(err)
	}

	readLogs := captureWalletLogs(t)
	expiresAt := time.Now().UTC().Add(90 * 24 * time.Hour)
	var afterCommit func()
	if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		afterCommit, err = GrantInviteGiftTx(facade.NewContextWithUserID(c, userID), tx, contract4invitus.InviteGiftGrant{
			Product:     "committedme",
			UserID:      userID,
			InviteID:    "mi_gift1",
			Currency:    dbo4wallet.EUR,
			AmountMinor: 1500,
			ExpiresAt:   &expiresAt,
		})
		return err
	}); err != nil {
		t.Fatalf("GrantInviteGiftTx: %v", err)
	}

	// Nothing logged during the transaction.
	if entries := readLogs(); len(entries) != 0 {
		t.Fatalf("GrantInviteGiftTx logged before afterCommit: %+v", entries)
	}
	if afterCommit == nil {
		t.Fatal("expected non-nil afterCommit callback")
	}

	// Verify wallet state.
	item := readCommittedWallet(t, db, userID, "committedme:EUR")
	if item.PromoAmount != 1500 || len(item.Promos) != 1 {
		t.Fatalf("wallet item = %+v, want PromoAmount=1500 and 1 credit", item)
	}
	c := item.Promos[0]
	if c.ID != "invitus:gift:mi_gift1" || c.Amount != 1500 || c.Remaining != 1500 || c.Currency != dbo4wallet.EUR ||
		c.Source.Kind != dbo4wallet.PromoSourceInvite || c.Source.ID != "mi_gift1" ||
		c.ExpiresAt == nil || !c.ExpiresAt.Equal(dbo4wallet.CanonicalTime(expiresAt)) {
		t.Fatalf("unexpected credit: %+v", c)
	}

	// Invoking afterCommit logs the pruned expired credit.
	afterCommit()
	var sawPruned bool
	for _, e := range readLogs() {
		if e.severity == logus.SeverityInfo && contains(e.message, "old-expired-credit") && contains(e.message, "250") {
			sawPruned = true
		}
	}
	if !sawPruned {
		t.Fatalf("expected afterCommit to log pruned expired credit, got %+v", readLogs())
	}
}

func TestGrantInviteGiftTx_ReplayIsNoOp(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-gift-replay"
	seedInvoiceUser(t, db, userID)

	grant := contract4invitus.InviteGiftGrant{
		Product:     "committedme",
		UserID:      userID,
		InviteID:    "mi_replay1",
		Currency:    dbo4wallet.EUR,
		AmountMinor: 1500,
	}

	run := func() (func(), error) {
		var afterCommit func()
		err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			var err error
			afterCommit, err = GrantInviteGiftTx(facade.NewContextWithUserID(c, userID), tx, grant)
			return err
		})
		return afterCommit, err
	}

	ac1, err := run()
	if err != nil || ac1 == nil {
		t.Fatalf("first grant: afterCommit=%v err=%v", ac1 != nil, err)
	}
	ac1()

	ac2, err := run()
	if err != nil {
		t.Fatalf("replay must be a successful no-op, got err=%v", err)
	}
	if ac2 != nil {
		t.Fatal("replay must return nil afterCommit")
	}

	item := readCommittedWallet(t, db, userID, "committedme:EUR")
	if item.PromoAmount != 1500 || len(item.Promos) != 1 {
		t.Fatalf("replay altered wallet: %+v", item)
	}
}

func TestGrantInviteGiftTx_Errors(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	const userID = "u-gift-err"
	seedInvoiceUser(t, db, userID)

	t.Run("user ID mismatch fails closed", func(t *testing.T) {
		err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			_, err := GrantInviteGiftTx(facade.NewContextWithUserID(c, userID), tx, contract4invitus.InviteGiftGrant{
				Product:     "committedme",
				UserID:      "u-other",
				InviteID:    "mi_mismatch",
				Currency:    dbo4wallet.EUR,
				AmountMinor: 100,
			})
			return err
		})
		if err == nil {
			t.Fatal("expected error for mismatched user ID")
		}
	})

	t.Run("missing user fails closed", func(t *testing.T) {
		err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			_, err := GrantInviteGiftTx(facade.NewContextWithUserID(c, "u-nonexistent"), tx, contract4invitus.InviteGiftGrant{
				Product:     "committedme",
				UserID:      "u-nonexistent",
				InviteID:    "mi_nouser",
				Currency:    dbo4wallet.EUR,
				AmountMinor: 100,
			})
			return err
		})
		if err == nil {
			t.Fatal("expected error for missing user record")
		}
	})

	t.Run("full wallet returns ErrPromoCreditsFull", func(t *testing.T) {
		now := dbo4wallet.CanonicalTime(time.Now().UTC())
		promos := make([]dbo4wallet.PromoCredit, dbo4wallet.MaxPromoCreditsPerCurrency)
		for i := range promos {
			promos[i] = dbo4wallet.PromoCredit{
				ID:        fmt.Sprintf("existing-%02d", i),
				Amount:    100,
				Remaining: 100,
				Currency:  dbo4wallet.EUR,
				Source:    dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op"},
				GrantedAt: now,
			}
		}
		if err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			u := dbo4userus.NewUserEntry(userID)
			return tx.Update(c, u.Record.Key(), []update.Update{
				update.ByFieldPath([]string{"wallet", "committedme:EUR"}, dbo4wallet.WalletItem{
					PromoAmount: 100 * dbo4wallet.MaxPromoCreditsPerCurrency,
					Promos:      promos,
				}),
			})
		}); err != nil {
			t.Fatal(err)
		}

		err := db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			_, err := GrantInviteGiftTx(facade.NewContextWithUserID(c, userID), tx, contract4invitus.InviteGiftGrant{
				Product:     "committedme",
				UserID:      userID,
				InviteID:    "mi_full",
				Currency:    dbo4wallet.EUR,
				AmountMinor: 100,
			})
			return err
		})
		if !errors.Is(err, ErrPromoCreditsFull) {
			t.Fatalf("err = %v, want ErrPromoCreditsFull", err)
		}
	})
}

func TestGrantInviteGiftTx_ProductIsMandatoryAndPicksTheWallet(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u-gift-product")
	grant := func(product, invite string) error {
		return db.RunReadwriteTransaction(t.Context(), func(c context.Context, tx dal.ReadwriteTransaction) error {
			_, err := GrantInviteGiftTx(facade.NewContextWithUserID(c, "u-gift-product"), tx, contract4invitus.InviteGiftGrant{
				Product: product, UserID: "u-gift-product", InviteID: invite, Currency: dbo4wallet.EUR, AmountMinor: 700,
			})
			return err
		})
	}
	// An empty product is refused: no generic Sneat account.
	require.ErrorIs(t, grant("", "mi_noproduct"), dbo4wallet.ErrProductRequired)
	require.Empty(t, ppWallet(t, db, "u-gift-product"))
	// A gift to committedme lands in committedme:EUR only.
	require.NoError(t, grant("committedme", "mi_cm"))
	w := ppWallet(t, db, "u-gift-product")
	require.Equal(t, 700, w["committedme:EUR"].PromoAmount)
	require.Len(t, w, 1)
	// An unregistered product is refused.
	require.ErrorIs(t, grant("nobody", "mi_nobody"), dbo4wallet.ErrScopedCurrencyNotAllowed)
}
