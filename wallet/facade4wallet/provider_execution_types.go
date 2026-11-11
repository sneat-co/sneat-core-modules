package facade4wallet

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
)

var ErrProviderWalletConflict = errors.New("provider wallet evidence conflict")
var ErrProviderWalletEvidence = errors.New("complete native provider wallet evidence required")
var ErrProviderWalletOutflowMissing = errors.New("booked native outflow required")
var ErrProviderWalletExecutionRequired = errors.New("provider wallet owning execution required")

// ProviderWalletRequest is a closed financial-event execution request. Bank
// tranches require a booked native original; only the source's single canonical
// full return can be durably deferred before it. Provider admission is acquired
// by the trusted participant in this transaction, never by a verified boolean.
type ProviderWalletRequest struct {
	Source                dbo4wallet.ProviderWalletSource
	Action                string
	EventKey              string
	TargetReturned        int
	OriginalAbsorptionKey string // Optional exact historical native credit key, acquired by Paymentus.
	ExpectedSeq           *int
}

// ProviderWalletMove is detached historical data, without a DAL record/capability.
type ProviderWalletMove struct {
	TransactionID  string
	IdempotencyKey string
	Data           dbo4wallet.WalletTransactionDbo
}

// ProviderWalletFacts are freshly loaded on every owning transaction attempt.
// Wallet is the native item before any staged money move; Outflow may be a
// transaction-local proposed original on the outflow-booking path.
type ProviderWalletFacts struct {
	Request       ProviderWalletRequest
	Wallet        dbo4wallet.WalletItem
	State         dbo4wallet.ProviderWalletState
	Outflow       *ProviderWalletMove
	Absorption    *ProviderWalletMove
	StoredEvent   *dbo4wallet.ProviderWalletEvent
	DeferredEvent *dbo4wallet.ProviderWalletEvent
	StoredMoves   []ProviderWalletMove
	At            time.Time
}

// ProviderWalletPlan contains only the closed native amounts and canonical
// per-event projection evidence. Paymentus derives delta/tranche/clawback/loss
// and all VAT/postings from fresh source facts. Native checks conservation,
// exact source/key bindings and available/sequence bounds independently.
type ProviderWalletPlan struct {
	ReturnAmount   int
	ClawbackAmount int
	Evidence       []byte
	Commit         func(context.Context, dal.WriteSession, ProviderWalletOutcome) error
}

// ProviderWalletParticipant reads Paymentus lifecycle/ledger/projection facts and
// plans in the READ stage. Commit receives writes only after all native and
// participant preflight reads finish. These process-local capabilities belong
// to trusted server composition; they are not delivery/serialized APIs.
type ProviderWalletParticipant interface {
	Prepare(context.Context, dal.ReadSession, ProviderWalletFacts) (ProviderWalletPlan, error)
}

type ProviderWalletOutcome struct {
	Event    dbo4wallet.ProviderWalletEvent
	State    dbo4wallet.ProviderWalletState
	Moves    []ProviderWalletMove
	Replayed bool
	Deferred bool
}

func providerWalletIdentity(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/ \t\r\n")
}

func (r ProviderWalletRequest) validate() error {
	s := r.Source
	if r.OriginalAbsorptionKey != "" && !providerWalletIdentity(r.OriginalAbsorptionKey) {
		return ErrProviderWalletConflict
	}
	if !providerWalletIdentity(s.CustomerID) || !providerWalletIdentity(s.OutflowKey) || !providerWalletIdentity(s.OutflowRef) || !providerWalletIdentity(s.FullReturnKey) || !providerWalletIdentity(s.CorrectionKey) || !providerWalletIdentity(r.EventKey) || s.Amount <= 0 {
		return ErrProviderWalletConflict
	}
	if s.OutflowKey == s.FullReturnKey || s.OutflowKey == s.CorrectionKey || s.FullReturnKey == s.CorrectionKey {
		return ErrProviderWalletConflict
	}
	if dbo4wallet.IsGameCurrency(s.Currency) {
		return dbo4wallet.ErrGameCurrencyNotAllowed
	}
	if err := (dbo4wallet.WithWallet{Wallet: map[string]dbo4wallet.WalletItem{s.Currency: {}}}).Validate(); err != nil {
		return err
	}
	if !isRequestedWithdrawalOperation(s.OutflowOperation) && !isProviderOutflowOperation(s.OutflowOperation) {
		return ErrProviderWalletConflict
	}
	switch r.Action {
	case dbo4wallet.ProviderWalletOutflow:
		if r.EventKey != s.OutflowKey || r.TargetReturned != 0 {
			return ErrProviderWalletConflict
		}
	case dbo4wallet.ProviderWalletFullReturn:
		if r.EventKey != s.FullReturnKey || r.TargetReturned != s.Amount {
			return ErrProviderWalletConflict
		}
	case dbo4wallet.ProviderWalletBankTranche:
		if r.TargetReturned <= 0 || r.TargetReturned > s.Amount || r.EventKey != s.FullReturnKey+":returned:"+strconv.Itoa(r.TargetReturned) {
			return ErrProviderWalletConflict
		}
	case dbo4wallet.ProviderWalletAbsorption:
		prefix := "cm:wallet_withdrawal_absorbed:" + s.OutflowRef
		suffix, ok := strings.CutPrefix(r.EventKey, prefix)
		if !ok || r.TargetReturned != 0 || !dbo4wallet.IsScopedCurrency(s.Currency) {
			return ErrProviderWalletConflict
		}
		if suffix != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(suffix, "#a"))
			if err != nil || n < 2 || suffix != "#a"+strconv.Itoa(n) {
				return ErrProviderWalletConflict
			}
		}
	default:
		return ErrProviderWalletConflict
	}
	return nil
}

// Wrappers expose only the allowed phase's method set, even if the underlying
// native transaction implements both read and write capabilities.
type providerWalletReadSession struct{ dal.ReadSession }
type providerWalletWriteSession struct{ dal.WriteSession }
