package facade4wallet

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func pmWD(c string) string { return "wd_" + strings.Repeat(c, 64) }

// pmWorld is one payer with a sneat:EUR wallet item seeded directly.
func pmWorld(t *testing.T, item *dbo4wallet.WalletItem) (dal.DB, func(tx *countingTx, f func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error) error) {
	t.Helper()
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "pm")
	if item != nil {
		require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Update(ctx, dbo4userus.NewUserKey("pm"), []update.Update{update.ByFieldPath([]string{"wallet", "sneat:EUR"}, *item)})
		}))
	}
	run := func(tx *countingTx, f func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error) (err error) {
		_ = db.RunReadwriteTransaction(t.Context(), func(c context.Context, inner dal.ReadwriteTransaction) error {
			tx.ReadwriteTransaction = inner
			err = f(facade.NewContextWithUserID(c, "pm"), tx)
			return err
		})
		return err
	}
	return db, run
}

func TestApplyProductServiceWithdrawalsTx_Refusals(t *testing.T) {
	_, run := pmWorld(t, &dbo4wallet.WalletItem{Balance: 100})
	ok := []ServiceWithdrawalPart{{OperationID: pmWD("a"), AmountMinor: 10}}
	call := func(tx *countingTx, product, currency string, parts []ServiceWithdrawalPart, m ServiceWithdrawalMovement) error {
		return run(tx, func(ctx facade.ContextWithUser, t dal.ReadwriteTransaction) error {
			_, err := ApplyProductServiceWithdrawalsTx(ctx, t, product, currency, parts, m)
			return err
		})
	}
	_, err := ApplyProductServiceWithdrawalsTx(nil, nil, "sneat", "EUR", ok, ReserveServiceWithdrawal)
	require.ErrorContains(t, err, "requires a payer and a transaction")
	for name, tc := range map[string]struct {
		product, currency string
		parts             []ServiceWithdrawalPart
		movement          ServiceWithdrawalMovement
		want              string
	}{
		"no parts":     {"sneat", "EUR", nil, ReserveServiceWithdrawal, "at least one part"},
		"duplicate":    {"sneat", "EUR", append(ok, ok...), ReserveServiceWithdrawal, "duplicate"},
		"bad id":       {"sneat", "EUR", []ServiceWithdrawalPart{{OperationID: "wd_x", AmountMinor: 1}}, ReserveServiceWithdrawal, "invalid service withdrawal"},
		"zero amount":  {"sneat", "EUR", []ServiceWithdrawalPart{{OperationID: pmWD("a")}}, ReserveServiceWithdrawal, "invalid service withdrawal"},
		"currency":     {"sneat", "XTR", ok, ReserveServiceWithdrawal, "invalid service withdrawal"},
		"movement":     {"sneat", "EUR", ok, "other", "unknown service withdrawal movement"},
		"unregistered": {"nope", "EUR", ok, ReserveServiceWithdrawal, "not registered"},
	} {
		tx := &countingTx{}
		require.ErrorContains(t, call(tx, tc.product, tc.currency, tc.parts, tc.movement), tc.want, name)
		require.Zero(t, tx.writes, name)
	}
	for name, tc := range map[string]struct {
		tx   *countingTx
		want string
	}{
		"receipt read":   {&countingTx{failGetOf: IdempotencyKeysCollection}, "read service withdrawal receipt"},
		"journal insert": {&countingTx{failInsertOnCall: 1}, "injected insert failure"},
		"marker insert":  {&countingTx{failInsertOnCall: 2}, "injected insert failure"},
	} {
		require.ErrorContains(t, call(tc.tx, "sneat", "EUR", ok, ReserveServiceWithdrawal), tc.want, name)
	}
	// Book without a reserve is refused for the batch, before any write.
	tx := &countingTx{}
	require.ErrorContains(t, call(tx, "sneat", "EUR", ok, BookServiceWithdrawal), "no matching reserve")
	require.Zero(t, tx.writes)
}

func TestApplyProductServiceWithdrawalsTx_NoWalletEntry(t *testing.T) {
	_, run := pmWorld(t, nil)
	err := run(&countingTx{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
		_, err := ApplyProductServiceWithdrawalsTx(ctx, tx, "sneat", "EUR", []ServiceWithdrawalPart{{OperationID: pmWD("a"), AmountMinor: 1}}, ReserveServiceWithdrawal)
		return err
	})
	require.ErrorIs(t, err, ErrInsufficientFunds)
}

func pmOut(handle string, amount int64) ProviderOutflow {
	return ProviderOutflow{Handle: handle, Operation: "refund", Currency: "EUR", AmountMinor: amount}
}

func pmBack(out ProviderOutflow) ProviderOutflow {
	b := out
	b.OutHandle, b.Handle = out.Handle, "refund-reversed:"+out.Handle
	return b
}

func TestApplyProductProviderOutflowTx_Refusals(t *testing.T) {
	_, run := pmWorld(t, &dbo4wallet.WalletItem{Balance: 100})
	call := func(tx *countingTx, product string, m ProviderOutflowMovement, o ProviderOutflow) error {
		return run(tx, func(ctx facade.ContextWithUser, t dal.ReadwriteTransaction) error {
			_, err := ApplyProductProviderOutflowTx(ctx, t, product, m, o)
			return err
		})
	}
	_, err := ApplyProductProviderOutflowTx(nil, nil, "sneat", ProviderOutflowOut, pmOut("h", 1))
	require.ErrorContains(t, err, "requires a payer and a transaction")
	withOut := pmOut("h", 1)
	withOut.OutHandle = "x"
	noOut := pmBack(pmOut("h", 1))
	noOut.OutHandle = ""
	badOut := pmBack(pmOut("h", 1))
	badOut.OutHandle = "a/b"
	for name, tc := range map[string]struct {
		product  string
		movement ProviderOutflowMovement
		o        ProviderOutflow
		want     string
	}{
		"movement":        {"sneat", "sideways", pmOut("h", 1), "unknown provider outflow movement"},
		"handle":          {"sneat", ProviderOutflowOut, pmOut("a/b", 1), "handle"},
		"out with out":    {"sneat", ProviderOutflowOut, withOut, "outHandle"},
		"back no out":     {"sneat", ProviderOutflowBack, noOut, "outHandle"},
		"back bad out":    {"sneat", ProviderOutflowBack, badOut, "outHandle"},
		"operation":       {"sneat", ProviderOutflowOut, ProviderOutflow{Handle: "h", Operation: "fee", Currency: "EUR", AmountMinor: 1}, "operation"},
		"currency":        {"sneat", ProviderOutflowOut, ProviderOutflow{Handle: "h", Operation: "refund", Currency: "XTR", AmountMinor: 1}, "currency"},
		"amount":          {"sneat", ProviderOutflowOut, pmOut("h", 0), "amount"},
		"unregistered":    {"nope", ProviderOutflowOut, pmOut("h", 1), "not registered"},
		"receipt read":    {"sneat", ProviderOutflowOut, pmOut("h", 1), "read provider outflow receipt"},
		"absent wallet":   {"askstage", ProviderOutflowOut, pmOut("h", 1), "no askstage:EUR wallet"},
		"journal insert":  {"sneat", ProviderOutflowOut, pmOut("h", 1), "injected insert failure"},
		"receipt insert":  {"sneat", ProviderOutflowOut, pmOut("h", 1), "injected insert failure"},
		"back read fault": {"sneat", ProviderOutflowBack, pmBack(pmOut("h", 1)), "read provider outflow receipt"},
		"out read fault":  {"sneat", ProviderOutflowBack, pmBack(pmOut("h", 1)), "read provider outflow receipt"},
		"back slot read":  {"sneat", ProviderOutflowOut, pmOut("h", 1), "read provider outflow receipt"},
	} {
		tx := &countingTx{}
		switch name {
		case "receipt read", "back read fault":
			tx.failGetOf = IdempotencyKeysCollection
		case "back slot read":
			tx.failGetID = "back:h" // the out's own receipt reads fine; its back's slot fails
		case "out read fault":
			tx.failGetID = "h" // the back's own receipt reads fine; its out receipt fails
		case "journal insert":
			tx.failInsertOnCall = 1
		case "receipt insert":
			tx.failInsertOnCall = 2
		}
		require.ErrorContains(t, call(tx, tc.product, tc.movement, tc.o), tc.want, name)
		if tx.failInsertOnCall == 0 {
			require.Zero(t, tx.writes, name)
		}
	}
}

func TestApplyProductProviderOutflowTx_CounterLimits(t *testing.T) {
	apply := func(item dbo4wallet.WalletItem, m ProviderOutflowMovement, o ProviderOutflow, seedOut bool) error {
		_, run := pmWorld(t, &item)
		if seedOut {
			require.NoError(t, run(&countingTx{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
				_, err := ApplyProductProviderOutflowTx(ctx, tx, "sneat", ProviderOutflowOut, pmOut("h", o.AmountMinor))
				return err
			}))
		}
		return run(&countingTx{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
			_, err := ApplyProductProviderOutflowTx(ctx, tx, "sneat", m, o)
			return err
		})
	}
	require.ErrorContains(t, apply(dbo4wallet.WalletItem{CashOut: math.MaxInt, ServiceNetOutMinor: 0}, ProviderOutflowOut, pmOut("h", 1), false), "cannot book provider outflow")
	require.ErrorContains(t, apply(dbo4wallet.WalletItem{Balance: 1, CashIn: math.MaxInt}, ProviderOutflowBack, pmBack(pmOut("h", 1)), true), "cannot reverse provider outflow")
}

func TestWalletMoveIdempotencyDbo_BalanceDebitMinor(t *testing.T) {
	m := walletMoveIdempotencyDbo{Kind: providerOutflowOutKind, Currency: "EUR", Amount: 5, BalanceDebitMinor: -1}
	m.CreatedAt = m.CreatedAt.AddDate(2026, 0, 0)
	require.ErrorContains(t, m.Validate(), "balanceDebitMinor")
	m.BalanceDebitMinor = 6
	require.ErrorContains(t, m.Validate(), "balanceDebitMinor")
	m.BalanceDebitMinor = 5
	require.NoError(t, m.Validate())
}

// Review 1, non-blocking: a back restores no more than its out's amount,
// whatever a (hand-edited) out receipt claims.
func TestApplyProductProviderOutflowTx_BackRefusesOversizedDebitOnOut(t *testing.T) {
	_, run := pmWorld(t, &dbo4wallet.WalletItem{Balance: 100})
	out := pmOut("h", 100)
	require.NoError(t, run(&countingTx{}, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
		_, err := ApplyProductProviderOutflowTx(ctx, tx, "sneat", ProviderOutflowOut, out)
		return err
	}))
	tx := &countingTx{corruptOutDebit: 200}
	err := run(tx, func(ctx facade.ContextWithUser, t dal.ReadwriteTransaction) error {
		_, err := ApplyProductProviderOutflowTx(ctx, t, "sneat", ProviderOutflowBack, pmBack(out))
		return err
	})
	require.ErrorContains(t, err, "balanceDebitMinor")
	require.Zero(t, tx.writes)
}

func TestApplyProductServiceWithdrawalsTx_ExtraLegFaults(t *testing.T) {
	_, run := pmWorld(t, &dbo4wallet.WalletItem{Balance: 100})
	leg := UserWalletLeg{Kind: WalletMoveSpend, WalletMoveRequest: WalletMoveRequest{Product: "sneat", Currency: "EUR", Amount: 1, IdempotencyKey: "fee", Operation: "fee"}}
	for name, tc := range map[string]struct {
		tx   *countingTx
		want string
	}{
		"leg receipt read": {&countingTx{failGetID: "fee"}, "failed to check wallet idempotency key"},
		"leg insert":       {&countingTx{failInsertOnCall: 3}, "injected insert failure"},
	} {
		err := run(tc.tx, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction) error {
			_, err := ApplyProductServiceWithdrawalsTx(ctx, tx, "sneat", "EUR", []ServiceWithdrawalPart{{OperationID: pmWD(map[string]string{"leg receipt read": "a", "leg insert": "b"}[name]), AmountMinor: 1}}, ReserveServiceWithdrawal, leg)
			return err
		})
		require.ErrorContains(t, err, tc.want, name)
	}
}

// A back with no out books both receipts (sneat-co/backstage#864); its faults
// and limits refuse it as a whole.
func TestApplyProductProviderOutflowTx_GiveBackWithoutOutFaults(t *testing.T) {
	back := pmBack(pmOut("h", 1))
	call := func(item *dbo4wallet.WalletItem, tx *countingTx, product string) error {
		_, run := pmWorld(t, item)
		return run(tx, func(ctx facade.ContextWithUser, t dal.ReadwriteTransaction) error {
			_, err := ApplyProductProviderOutflowTx(ctx, t, product, ProviderOutflowBack, back)
			return err
		})
	}
	for name, tc := range map[string]struct {
		item    dbo4wallet.WalletItem
		tx      *countingTx
		product string
		want    string
	}{
		"out insert":     {dbo4wallet.WalletItem{}, &countingTx{failInsertOnCall: 1}, "sneat", "injected insert failure"},
		"back insert":    {dbo4wallet.WalletItem{}, &countingTx{failInsertOnCall: 2}, "sneat", "injected insert failure"},
		"absent wallet":  {dbo4wallet.WalletItem{}, &countingTx{}, "askstage", "no askstage:EUR wallet"},
		"cash in limit":  {dbo4wallet.WalletItem{CashIn: math.MaxInt}, &countingTx{}, "sneat", "cannot give back provider outflow"},
		"cash out limit": {dbo4wallet.WalletItem{CashOut: math.MaxInt}, &countingTx{}, "sneat", "cannot give back provider outflow"},
	} {
		item := tc.item
		require.ErrorContains(t, call(&item, tc.tx, tc.product), tc.want, name)
		if tc.tx.failInsertOnCall == 0 {
			require.Zero(t, tc.tx.writes, name)
		}
	}
}

// A back receipt without its out cannot be produced by core (the pair is
// written together); a hand-made one is refused rather than replayed.
func TestApplyProductProviderOutflowTx_BackReceiptWithoutOut(t *testing.T) {
	db, run := pmWorld(t, &dbo4wallet.WalletItem{Balance: 100})
	out := pmOut("h", 1)
	marker := &walletMoveIdempotencyDbo{Kind: providerOutflowBackKind, Operation: out.Operation, Currency: out.Currency, Product: "sneat", Amount: 1}
	marker.CreatedAt = time.Now()
	require.NoError(t, db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey("pm", "back:h"), marker))
	}))
	tx := &countingTx{}
	err := run(tx, func(ctx facade.ContextWithUser, t dal.ReadwriteTransaction) error {
		_, err := ApplyProductProviderOutflowTx(ctx, t, "sneat", ProviderOutflowBack, pmBack(out))
		return err
	})
	require.ErrorIs(t, err, ErrProviderOutflowNotBooked)
	require.Zero(t, tx.writes)
}
