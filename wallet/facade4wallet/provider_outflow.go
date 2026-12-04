package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

// ProviderOutflowMovement is "out" (money left to the provider) or "back"
// (that outflow was reversed: failed or cancelled refund, won dispute).
type ProviderOutflowMovement string

const (
	ProviderOutflowOut  ProviderOutflowMovement = "out"
	ProviderOutflowBack ProviderOutflowMovement = "back"
)

// Receipt kinds of provider outflows (founder-approved storage, 2026-12-04).
const (
	providerOutflowOutKind  = "service-out"
	providerOutflowBackKind = "service-back"
)

// providerOutflowBackPrefix keys a back's receipt on its out: back:{OutHandle}.
// One out therefore has at most one back.
const providerOutflowBackPrefix = "back:"

// receiptID is the wallet receipt ID of this movement: Handle for an out,
// back:{OutHandle} for a back.
func (o ProviderOutflow) receiptID(movement ProviderOutflowMovement) string {
	if movement == ProviderOutflowBack {
		return providerOutflowBackPrefix + o.OutHandle
	}
	return o.Handle
}

// ProviderOutflow is one provider refund or dispute movement of a
// service-funded payment.
type ProviderOutflow struct {
	// Handle is the wallet receipt ID of an out, e.g.
	// "refund-provider:{b64 mode}.{b64 account}.{b64 re_ID}" or "dispute-out:…".
	// It must not start with "back:". It is ignored for a back: core keys a
	// back's receipt on its out (back:{OutHandle}), so one out has one back.
	Handle string
	// OutHandle is the out receipt a back reverses (required for back, empty for out).
	OutHandle   string
	Operation   string // "refund" | "dispute"
	Currency    string // "EUR" | "USD"
	AmountMinor int64  // > 0, the provider amount A
}

// ProviderOutflowResult reports what a provider outflow moved.
type ProviderOutflowResult struct {
	BalanceDebitMinor int64 // out: T = min(A, Balance) as recorded; back: what was restored
	ShortfallMinor    int64 // out: A − T; back: 0
	Replayed          bool  // the receipt already existed with identical details; nothing moved
	// Reversed reports that the out has a back (receipt back:{Handle}): always
	// true on a successful back (first booking or replay); on an out, true only
	// on a replay of an out that has since been given back. When Reversed is
	// true, ShortfallMinor is the out's recorded shortfall, which the back has
	// already given back: it is not owed.
	Reversed bool
}

// ErrProviderOutflowNotBooked is a back whose back receipt exists while its out
// receipt does not: a state core never writes (it books an absent out together
// with its back). Nothing moves.
var ErrProviderOutflowNotBooked = errors.New("provider outflow back has no booked out receipt")

func (o ProviderOutflow) validate(movement ProviderOutflowMovement) error {
	switch movement {
	case ProviderOutflowOut:
		if o.OutHandle != "" {
			return validation.NewErrBadRequestFieldValue("outHandle", "must be empty for an out movement")
		}
		if err := validateReceiptID("handle", o.Handle); err != nil {
			return err
		}
	case ProviderOutflowBack:
		if err := validateReceiptID("outHandle", o.OutHandle); err != nil {
			return err
		}
	default:
		return validation.NewErrBadRequestFieldValue("movement", "unknown provider outflow movement: "+string(movement))
	}
	if o.Operation != "refund" && o.Operation != "dispute" {
		return validation.NewErrBadRequestFieldValue("operation", "must be refund or dispute")
	}
	if o.Currency != dbo4wallet.EUR && o.Currency != dbo4wallet.USD {
		return validation.NewErrBadRequestFieldValue("currency", "must be EUR or USD")
	}
	if o.AmountMinor <= 0 || o.AmountMinor > math.MaxInt {
		return validation.NewErrBadRequestFieldValue("amount", "must be a positive magnitude")
	}
	return nil
}

// ApplyProductProviderOutflowTx books a provider outflow of a SERVICE-FUNDED
// payment (a hosted pack credited at purchase) on the payer's wallet
// {product}:{currency}, in tx, in one user worker, all reads first.
//
// out: CashOut += A; ServiceNetOutMinor += A; T = min(A, Balance); Balance −= T.
// It writes the receipt walletIdempotencyKeys/{Handle} (kind service-out, with
// balanceDebitMinor T) and, only when T > 0, a debit journal row of −T. It never
// refuses for a low Balance (the shortfall A − T is the caller's to report).
// It refuses if the wallet entry is absent.
//
// back: reads walletIdempotencyKeys/{OutHandle}, which must be a service-out
// with the same product, currency, operation and amount. ServiceNetOutMinor
// −= A; CashIn += A; Balance += the out's balanceDebitMinor. It writes the
// receipt walletIdempotencyKeys/back:{OutHandle} (kind service-back; the
// caller's Handle is ignored) and, only when that amount is > 0, a credit
// journal row.
//
// back before its out (the out receipt {OutHandle} is absent): it books both in
// this one call, the out receipt (kind service-out, amount A,
// balanceDebitMinor 0) and the back receipt (restoring 0). CashOut += A;
// CashIn += A; ServiceNetOutMinor and Balance are unchanged and no journal row
// is written. Balance never dips, so a concurrent outflow sees the real
// balance; a later out on that handle is a replay that debits nothing (and a
// conflict if its details differ). A back receipt without its out is
// ErrProviderOutflowNotBooked.
//
// A replay with identical details returns Replayed=true and the recorded
// amounts, and writes nothing. Reversed is set as documented on
// ProviderOutflowResult. The same handle with different details is
// ErrIdempotencyConflict. Because a back's receipt is keyed on its out, one out
// has at most one back: a second back of the same out is a replay (or a
// conflict when its details differ), whatever Handle the caller passes.
func ApplyProductProviderOutflowTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction,
	product string, movement ProviderOutflowMovement, o ProviderOutflow) (result ProviderOutflowResult, err error) {
	if ctx == nil || ctx.User() == nil || ctx.User().GetUserID() == "" || tx == nil {
		return result, errors.New("provider outflow requires a payer and a transaction")
	}
	if err = o.validate(movement); err != nil {
		return result, err
	}
	walletKey, err := dbo4wallet.WalletKey(product, o.Currency)
	if err != nil {
		return result, err
	}
	kind := providerOutflowOutKind
	if movement == ProviderOutflowBack {
		kind = providerOutflowBackKind
	}
	amount := int(o.AmountMinor)
	err = dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		// Reads: this movement's receipt, and for a back its out receipt.
		receiptID := o.receiptID(movement)
		receipt, err := readProviderOutflowReceipt(ctx, tx, p.User.ID, receiptID)
		if err != nil {
			return err
		}
		if receipt != nil && (receipt.Kind != kind || receipt.Operation != o.Operation || receipt.Product != product || receipt.Currency != o.Currency || receipt.Amount != amount) {
			return fmt.Errorf("%w: receipt=%s", ErrIdempotencyConflict, receiptID)
		}
		debit := 0             // T of the out
		synthesizeOut := false // a back before its out books both receipts
		if movement == ProviderOutflowOut {
			// The out's back slot: a replay reports whether it is taken; a new
			// out needs it free, or the debit could never be restored (a
			// receipt written before back: was reserved).
			backID := providerOutflowBackPrefix + o.Handle
			taken, err := readProviderOutflowReceipt(ctx, tx, p.User.ID, backID)
			if err != nil {
				return err
			}
			if receipt != nil {
				result = ProviderOutflowResult{BalanceDebitMinor: int64(receipt.BalanceDebitMinor), ShortfallMinor: int64(amount - receipt.BalanceDebitMinor), Replayed: true, Reversed: taken != nil}
				return nil
			}
			if taken != nil {
				return fmt.Errorf("%w: receipt %s, where this outflow's back belongs, is already taken", ErrIdempotencyConflict, backID)
			}
		} else {
			out, err := readProviderOutflowReceipt(ctx, tx, p.User.ID, o.OutHandle)
			if err != nil {
				return err
			}
			if out == nil && receipt != nil {
				return fmt.Errorf("%w: outHandle=%s", ErrProviderOutflowNotBooked, o.OutHandle)
			}
			synthesizeOut = out == nil
			if synthesizeOut {
				out = &walletMoveIdempotencyDbo{Kind: providerOutflowOutKind, Operation: o.Operation, Product: product, Currency: o.Currency, Amount: amount}
			}
			if out.Kind != providerOutflowOutKind || out.Operation != o.Operation || out.Product != product || out.Currency != o.Currency || out.Amount != amount {
				return fmt.Errorf("provider outflow back does not match its outflow %s", o.OutHandle)
			}
			if out.BalanceDebitMinor < 0 || out.BalanceDebitMinor > out.Amount {
				return fmt.Errorf("outflow %s has balanceDebitMinor %d outside 0..%d", o.OutHandle, out.BalanceDebitMinor, out.Amount)
			}
			debit = out.BalanceDebitMinor
			if receipt != nil {
				result = ProviderOutflowResult{BalanceDebitMinor: int64(debit), Replayed: true, Reversed: true}
				return nil
			}
		}
		// In memory.
		w, exists := p.User.Data.Wallet[walletKey]
		if !exists {
			return fmt.Errorf("payer has no %s wallet", walletKey)
		}
		var entry *dbo4wallet.WalletTransactionDbo
		if movement == ProviderOutflowOut {
			if w.CashOut > math.MaxInt-amount || w.ServiceNetOutMinor > math.MaxInt-amount {
				return errors.New("cannot book provider outflow")
			}
			debit = min(amount, w.Balance)
			w.CashOut += amount
			w.ServiceNetOutMinor += amount
			w.Balance -= debit
			result = ProviderOutflowResult{BalanceDebitMinor: int64(debit), ShortfallMinor: int64(amount - debit)}
			entry = &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeDebit, Amount: -debit}
		} else if synthesizeOut {
			if w.CashOut > math.MaxInt-amount || w.CashIn > math.MaxInt-amount {
				return errors.New("cannot give back provider outflow")
			}
			w.CashOut += amount
			w.CashIn += amount
			result = ProviderOutflowResult{Reversed: true}
		} else {
			if w.ServiceNetOutMinor < amount || w.CashIn > math.MaxInt-amount || w.Balance > math.MaxInt-debit {
				return errors.New("cannot reverse provider outflow")
			}
			w.ServiceNetOutMinor -= amount
			w.CashIn += amount
			w.Balance += debit
			result = ProviderOutflowResult{BalanceDebitMinor: int64(debit), Reversed: true}
			entry = &dbo4wallet.WalletTransactionDbo{Type: dbo4wallet.TransactionTypeCredit, Amount: debit}
		}
		// Writes.
		if synthesizeOut {
			outMarker := &walletMoveIdempotencyDbo{Kind: providerOutflowOutKind, Operation: o.Operation, Currency: o.Currency, Product: product, Amount: amount}
			outMarker.CreatedAt = p.Started
			if err := tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey(p.User.ID, o.OutHandle), outMarker)); err != nil {
				return fmt.Errorf("failed to record provider outflow receipt: %w", err)
			}
		}
		if debit > 0 {
			entry.Operation, entry.Currency, entry.Product, entry.Balance = o.Operation, o.Currency, product, w.Balance
			entry.CreatedAt = p.Started
			if err := tx.Insert(ctx, dal4wallet.NewTransactionEntry(p.User.ID, dal4wallet.NewTransactionID(p.Started), entry).Record); err != nil {
				return fmt.Errorf("failed to insert wallet transaction: %w", err)
			}
		}
		marker := &walletMoveIdempotencyDbo{Kind: kind, Operation: o.Operation, Currency: o.Currency, Product: product, Amount: amount}
		if movement == ProviderOutflowOut {
			marker.BalanceDebitMinor = debit
		}
		marker.CreatedAt = p.Started
		if err := tx.Insert(ctx, record.NewRecordWithData(newWalletIdempotencyKey(p.User.ID, receiptID), marker)); err != nil {
			return fmt.Errorf("failed to record provider outflow receipt: %w", err)
		}
		stageWalletBalance(p, walletKey, w)
		return nil
	})
	if err != nil {
		return ProviderOutflowResult{}, err
	}
	return result, nil
}

// readProviderOutflowReceipt returns the receipt stored under handle, or nil.
func readProviderOutflowReceipt(ctx context.Context, tx dal.ReadwriteTransaction, userID, handle string) (*walletMoveIdempotencyDbo, error) {
	receipt := new(walletMoveIdempotencyDbo)
	err := tx.Get(ctx, record.NewRecordWithData(newWalletIdempotencyKey(userID, handle), receipt))
	if record.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read provider outflow receipt: %w", err)
	}
	return receipt, nil
}
