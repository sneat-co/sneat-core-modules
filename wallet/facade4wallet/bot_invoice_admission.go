package facade4wallet

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

const botWalletInvoicePrefix = "wallet-invoice-v1:"
const BotWalletInvoiceAdmissionsCollection = "invoiceAdmissions"

var ErrBotWalletInvoiceUnavailable = errors.New("wallet invoice unavailable or mismatched")

// BotWalletInvoiceBinding is server-owned invoice identity. AppUserID is the
// authenticated native wallet owner; MessengerUserID is the provider's payer.
// Neither identity may be inferred from a historical receipt's current mapping.
type BotWalletInvoiceBinding struct {
	AppUserID       string
	MessengerUserID string
	BotPlatform     string
	BotCode         string
	PaymentMode     string
	Currency        string
	Amount          int
}

type botWalletInvoiceAdmission struct {
	Version                 int
	Binding                 BotWalletInvoiceBinding
	CreatedAtUTC            time.Time
	ContinuationPayload     string
	MessengerChargeID       string
	PaymentProviderChargeID string
	TransactionID           string
	Balance                 int
}

type BotWalletInvoiceSettlement struct {
	// Product names the product wallet the settled top-up credits (mandatory;
	// dbo4wallet.ProductSneat for SneatBot Stars). It is a trusted host input and is not part of the stored
	// admission binding.
	Product                 string
	Binding                 BotWalletInvoiceBinding
	InvoicePayload          string
	MessengerChargeID       string
	PaymentProviderChargeID string
}

type BotWalletInvoiceResult struct {
	TransactionID       string
	Balance             int
	ContinuationPayload string
	AlreadyProcessed    bool
}

func (b BotWalletInvoiceBinding) valid(userID string) bool {
	if b.AppUserID != userID || b.Amount <= 0 || (b.PaymentMode != PaymentModeTest && b.PaymentMode != PaymentModeLive) {
		return false
	}
	for _, v := range []string{b.AppUserID, b.MessengerUserID, b.BotPlatform, b.BotCode} {
		if v == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "/%\\") || v == "." || v == ".." {
			return false
		}
	}
	switch b.Currency {
	case "XTR", "EUR", "USD":
		return true
	default:
		return false
	}
}

// IsBotWalletInvoicePayload identifies only the opaque server-issued wallet
// protocol. It conveys no authority without an exact admission under ctx.User.
func IsBotWalletInvoicePayload(payload string) bool {
	return strings.HasPrefix(payload, botWalletInvoicePrefix)
}

func botWalletInvoiceAdmissionKey(userID, payload string) *record.Key {
	if !IsBotWalletInvoicePayload(payload) {
		return nil
	}
	id := strings.TrimPrefix(payload, botWalletInvoicePrefix)
	if len(id) < 26 || len(id) > 64 {
		return nil
	}
	for _, c := range id {
		if c < 'A' || c > 'Z' {
			if c < '2' || c > '7' {
				return nil
			}
		}
	}
	return record.NewKeyWithParentAndID(dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID), BotWalletInvoiceAdmissionsCollection, id)
}

// IssueBotWalletInvoice persists immutable payer proof before the caller may
// send an invoice. Nonempty continuations are unsupported until a durable,
// independently idempotent continuation authority exists; issuance rejects them
// before any provider payment. Issuance does not contact any provider.
func IssueBotWalletInvoice(ctx facade.ContextWithUser, binding BotWalletInvoiceBinding, continuationPayload string) (string, error) {
	if !binding.valid(ctx.User().GetUserID()) || continuationPayload != "" {
		return "", ErrBotWalletInvoiceUnavailable
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return "", err
	}
	payload := botWalletInvoicePrefix + rand.Text()
	admission := botWalletInvoiceAdmission{Version: 1, Binding: binding, CreatedAtUTC: time.Now().UTC(), ContinuationPayload: continuationPayload}
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, record.NewRecordWithData(botWalletInvoiceAdmissionKey(binding.AppUserID, payload), &admission))
	})
	if err != nil {
		return "", err
	}
	return payload, nil
}

func readBotWalletInvoice(ctx context.Context, tx dal.Getter, userID, payload string, binding BotWalletInvoiceBinding) (botWalletInvoiceAdmission, *record.Key, error) {
	var a botWalletInvoiceAdmission
	key := botWalletInvoiceAdmissionKey(userID, payload)
	if !binding.valid(userID) || key == nil {
		return a, nil, ErrBotWalletInvoiceUnavailable
	}
	r := record.NewRecordWithData(key, &a)
	if err := tx.Get(ctx, r); err != nil {
		return a, key, err
	}
	if !r.Exists() || a.Version != 1 || a.Binding != binding || a.CreatedAtUTC.IsZero() || a.ContinuationPayload != "" {
		return a, key, ErrBotWalletInvoiceUnavailable
	}
	return a, key, nil
}

// ValidateBotWalletInvoice must run before approving provider precheckout. A
// consumed invoice cannot be charged again, even when it has the same amount.
func ValidateBotWalletInvoice(ctx facade.ContextWithUser, binding BotWalletInvoiceBinding, payload string) error {
	if !binding.valid(ctx.User().GetUserID()) || botWalletInvoiceAdmissionKey(binding.AppUserID, payload) == nil {
		return ErrBotWalletInvoiceUnavailable
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return err
	}
	return db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		a, _, err := readBotWalletInvoice(ctx, tx, binding.AppUserID, payload, binding)
		if err != nil {
			return err
		}
		if a.TransactionID != "" || a.MessengerChargeID != "" || a.PaymentProviderChargeID != "" {
			return ErrBotWalletInvoiceUnavailable
		}
		return nil
	})
}

// SettleBotWalletInvoice atomically binds the one invoice to the exact charge
// and existing per-user charge dedup in the same transaction as wallet credit.
// Generic TopupUserWallet remains available for separately trusted non-bot rails.
func SettleBotWalletInvoice(ctx facade.ContextWithUser, request BotWalletInvoiceSettlement) (out BotWalletInvoiceResult, err error) {
	if !request.Binding.valid(ctx.User().GetUserID()) || request.MessengerChargeID == "" {
		return out, ErrBotWalletInvoiceUnavailable
	}
	err = dal4userus.RunUserWorker(ctx, true, func(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, p *dal4userus.UserWorkerParams) error {
		out = BotWalletInvoiceResult{}
		a, key, err := readBotWalletInvoice(ctx, tx, p.User.ID, request.InvoicePayload, request.Binding)
		if err != nil {
			return err
		}
		if _, err = dbo4wallet.TopUpWalletKey(request.Product, request.Binding.Currency); err != nil {
			return errBadProduct(err)
		}
		if a.TransactionID != "" {
			if a.MessengerChargeID != request.MessengerChargeID || a.PaymentProviderChargeID != request.PaymentProviderChargeID {
				return ErrBotWalletInvoiceUnavailable
			}
			// The product is not bound at issue (no approved field): the host
			// must derive it from the bot identity. On replay it must match the
			// product the charge was credited to.
			chargeID := a.PaymentProviderChargeID
			if chargeID == "" {
				chargeID = a.MessengerChargeID
			}
			charge := new(topupChargeDbo)
			if err = tx.Get(ctx, record.NewRecordWithData(newTopupChargeKey(p.User.ID, chargeID), charge)); err != nil {
				return fmt.Errorf("failed to read settled topup charge: %w", err)
			}
			if charge.Product != request.Product {
				return fmt.Errorf("%w: invoice settled into a different product wallet", ErrIdempotencyConflict)
			}
			out = BotWalletInvoiceResult{TransactionID: a.TransactionID, Balance: a.Balance, ContinuationPayload: a.ContinuationPayload, AlreadyProcessed: true}
			return nil
		}
		if a.MessengerChargeID != "" || a.PaymentProviderChargeID != "" {
			return ErrBotWalletInvoiceUnavailable
		}
		b := request.Binding
		id, balance, err := topupUserWalletTxWorker(ctx, tx, p, TopupUserWalletRequest{Product: request.Product, Currency: b.Currency, Amount: b.Amount, InvoicePayload: request.InvoicePayload, MessengerChargeID: request.MessengerChargeID, PaymentProviderChargeID: request.PaymentProviderChargeID, BotPlatform: b.BotPlatform, BotCode: b.BotCode, MessengerUserID: b.MessengerUserID, PaymentMode: b.PaymentMode})
		if err != nil {
			return err
		}
		a.MessengerChargeID = request.MessengerChargeID
		a.PaymentProviderChargeID = request.PaymentProviderChargeID
		a.TransactionID = id
		a.Balance = balance
		if err := tx.Set(ctx, record.NewRecordWithData(key, &a)); err != nil {
			return err
		}
		out = BotWalletInvoiceResult{TransactionID: id, Balance: balance, ContinuationPayload: a.ContinuationPayload}
		return nil
	})
	if err != nil {
		return BotWalletInvoiceResult{}, err
	}
	return out, nil
}
