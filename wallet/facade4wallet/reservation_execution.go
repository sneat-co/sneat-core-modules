package facade4wallet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

type walletReservationsReceipt struct {
	AccountContinuityID string
	Commands            []WalletReservationCommand
	Outcome             WalletReservationsOutcome
}

func reservationReceiptKey(r WalletReservationsRequest) *record.Key {
	h := sha256.Sum256([]byte(r.Mode + "\x00" + r.Scope + "\x00" + r.RequestID))
	return record.NewKeyWithParentAndID(dal4userus.NewUserExtKey(r.CustomerID, const4wallet.ExtensionID), "reservationRequests", hex.EncodeToString(h[:]))
}

func validReservationRequest(ctx facade.ContextWithUser, r WalletReservationsRequest, p WalletReservationsParticipant) bool {
	return (r.Mode == "test" || r.Mode == "live") && p != nil && ctx.User() != nil && ctx.User().GetUserID() == r.CustomerID && providerWalletIdentity(r.CustomerID) && providerWalletIdentity(r.RequestID) && dbo4wallet.IsScopedCurrency(r.Currency) && dbo4wallet.ScopeProduct(r.Currency) == r.Scope
}

// ExecuteWalletReservations owns wallet, exact holds, native rows, immutable
// request receipt and participant writes in one transaction. No ordinary wallet
// facade may be called from the participant.
// Mode binds the immutable request and native rows; it does not partition the
// user's currency balance. Composition MUST bind TEST to an isolated database
// client shared by product and wallet; never bind TEST to a production database.
func ExecuteWalletReservations(ctx facade.ContextWithUser, r WalletReservationsRequest, p WalletReservationsParticipant) (WalletReservationsOutcome, error) {
	if !validReservationRequest(ctx, r, p) {
		return WalletReservationsOutcome{}, ErrWalletReservationConflict
	}
	var out WalletReservationsOutcome
	err := facade.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		out, err = ExecuteWalletReservationsTx(facade.NewContextWithUser(c, ctx.User()), tx, r, p)
		return err
	})
	if err != nil {
		return WalletReservationsOutcome{}, err
	}
	return out, nil
}

// ExecuteWalletReservationsTx uses one fresh user worker and one final native
// user update. It must be the owning worker, never nested in another user worker.
func ExecuteWalletReservationsTx(ctx facade.ContextWithUser, tx dal.ReadwriteTransaction, r WalletReservationsRequest, p WalletReservationsParticipant) (WalletReservationsOutcome, error) {
	if !validReservationRequest(ctx, r, p) {
		return WalletReservationsOutcome{}, ErrWalletReservationConflict
	}
	var out WalletReservationsOutcome
	err := dal4userus.RunUserWorkerTx(ctx, tx, ctx.User(), true, func(c facade.ContextWithUser, t dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
		if err := dbo4userus.ValidateAccountContinuityID(params.User.Data.AccountContinuityID); err != nil {
			return err
		}
		params.Started = params.Started.UTC().Truncate(time.Microsecond)
		at := params.Started
		// Registration is current on replay too. A disabled currency cannot be
		// resurrected from a historical receipt.
		spec, err := dbo4wallet.ValidateScopeMove(r.Currency, dbo4wallet.OpCmHold)
		if err != nil {
			return err
		}
		old := new(walletReservationsReceipt)
		receipt := record.NewRecordWithData(reservationReceiptKey(r), old)
		exists, err := providerGet(c, t, receipt)
		if err != nil {
			return err
		}
		intent, err := p.PrepareWalletReservations(c, reservationReadTransaction{t}, r, at)
		if err != nil {
			return err
		}
		commands := append([]WalletReservationCommand(nil), intent.Commands...)
		if intent.Commit == nil {
			return ErrWalletReservationConflict
		}
		if exists {
			if old.AccountContinuityID != params.User.Data.AccountContinuityID || old.Outcome.Request != r || old.Outcome.At.IsZero() || !reflect.DeepEqual(old.Commands, commands) {
				return ErrWalletReservationConflict
			}
			out = cloneReservationsOutcome(old.Outcome)
			out.Replayed = true
			return nil
		}
		if intent.Plan == nil {
			return ErrWalletReservationConflict
		}
		before := params.User.Data.Wallet[r.Currency]
		facts := WalletReservationsFacts{Wallet: before, Scope: spec}
		holds := make(map[string]dal4wallet.HoldEntry, len(commands))
		seen := make(map[string]bool, len(commands))
		for _, cmd := range commands {
			if !providerWalletIdentity(cmd.HoldKey) || seen[cmd.HoldKey] {
				return ErrWalletReservationConflict
			}
			seen[cmd.HoldKey] = true
			h := dal4wallet.NewHoldEntry(r.CustomerID, cmd.HoldKey, new(dbo4wallet.WalletHoldDbo))
			found, err := providerGet(c, t, h.Record)
			if err != nil {
				return err
			}
			if found {
				if err := h.Data.Validate(); err != nil {
					return err
				}
				if h.Data.AccountContinuityID != params.User.Data.AccountContinuityID || h.Data.PaymentMode != r.Mode || h.Data.Scope != r.Scope || h.Data.Currency != r.Currency || h.Data.State != dbo4wallet.HoldStateHeld {
					return dbo4wallet.ErrHoldNotFound
				}
				facts.Holds = append(facts.Holds, WalletReservationHold{cmd.HoldKey, h.Data.Amount, h.Data.State})
			}
			holds[cmd.HoldKey] = h
		}
		expected, err := nativeReservationsPlan(r, facts, commands)
		if err != nil {
			return err
		}
		// Detached facts prevent a planner from changing the expected native input.
		facts.Holds = append([]WalletReservationHold(nil), facts.Holds...)
		plan, err := intent.Plan(facts)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(plan, expected) {
			return ErrWalletReservationConflict
		}
		out = WalletReservationsOutcome{Request: r, At: at, Plan: expected}
		// Read every native row/key collision before the first write.
		rows := make([]dal4wallet.TransactionEntry, len(expected.Moves))
		markers := make([]record.Record, len(rows))
		for i, m := range expected.Moves {
			key := fmt.Sprintf("reservation:%s:%d", receipt.Key().ID, i)
			markerKey := newWalletIdempotencyKey(r.CustomerID, key)
			if found, err := t.Exists(c, markerKey); err != nil {
				return err
			} else if found {
				return ErrWalletReservationConflict
			}
			kind, amount, typ := "hold", -m.Amount, dbo4wallet.TransactionTypeDebit
			if m.Operation == dbo4wallet.OpCmCharge {
				kind = "consume"
			}
			if m.Operation == dbo4wallet.OpCmHoldRelease {
				kind, amount, typ = "release", m.Amount, dbo4wallet.TransactionTypeCredit
			}
			d := &dbo4wallet.WalletTransactionDbo{Type: typ, Operation: m.Operation, Currency: r.Currency, Amount: amount, Balance: m.Result.Balance, Scope: r.Scope, HoldKey: m.HoldKey, Seq: m.Result.Seq, Overdrawn: m.Overdrawn}
			d.CreatedAt, d.Result = at, dbo4wallet.NewWalletMoveResult(m.Result, m.Overdrawn, 0)
			d.PaymentMode = r.Mode
			// Every field is derived from the validated closed native plan.
			// Insert enforces transaction-ID uniqueness inside this transaction.
			rows[i] = dal4wallet.NewTransactionEntry(r.CustomerID, dal4wallet.NewTransactionID(at), d)
			mark := &walletMoveIdempotencyDbo{Kind: kind, Operation: m.Operation, Currency: r.Currency, Amount: m.Amount, TransactionID: rows[i].ID}
			mark.CreatedAt = at
			markers[i] = record.NewRecordWithData(markerKey, mark)
		}
		for _, h := range expected.Holds {
			entry := holds[h.HoldKey]
			fresh := !entry.Record.Exists()
			entry.Data.Scope, entry.Data.Currency, entry.Data.Amount, entry.Data.State = r.Scope, r.Currency, h.Amount, h.State
			entry.Data.AccountContinuityID, entry.Data.PaymentMode = params.User.Data.AccountContinuityID, r.Mode
			if fresh {
				entry.Data.CreatedAt = at
			} else {
				entry.Data.UpdatedAt = &at
			}
			if fresh {
				err = t.Insert(c, entry.Record)
			} else {
				err = t.Set(c, entry.Record)
			}
			if err != nil {
				return err
			}
		}
		for i, row := range rows {
			if err := t.Insert(c, row.Record); err != nil {
				return err
			}
			if err := t.Insert(c, markers[i]); err != nil {
				return err
			}
		}
		if len(expected.Moves) > 0 {
			// A funded reserve or an existing held aggregate requires this
			// native currency item; zero/absent balances cannot create debt.
			params.User.Data.Wallet[r.Currency] = expected.Wallet
			params.UserUpdates = append(params.UserUpdates, update.ByFieldPath([]string{"wallet", r.Currency}, expected.Wallet))
			params.User.Record.MarkAsChanged()
		}
		stored := &walletReservationsReceipt{AccountContinuityID: params.User.Data.AccountContinuityID, Commands: commands, Outcome: cloneReservationsOutcome(out)}
		if err := t.Insert(c, record.NewRecordWithData(receipt.Key(), stored)); err != nil {
			return err
		}
		return intent.Commit(c, providerWalletWriteSession{t}, cloneReservationsOutcome(out))
	})
	if err != nil {
		return WalletReservationsOutcome{}, err
	}
	return out, nil
}

func cloneReservationsOutcome(out WalletReservationsOutcome) WalletReservationsOutcome {
	out.Plan.Holds = append([]WalletReservationHold(nil), out.Plan.Holds...)
	out.Plan.Moves = append([]WalletReservationMove(nil), out.Plan.Moves...)
	return out
}

// This is native validation of a closed plan, not a product chargeability or
// pricing policy. Bounds/sequence use the same owning helpers as wallet holds.
func nativeReservationsPlan(r WalletReservationsRequest, f WalletReservationsFacts, commands []WalletReservationCommand) (WalletReservationsPlan, error) {
	p := WalletReservationsPlan{Wallet: f.Wallet}
	if p.Wallet.Balance == math.MinInt {
		return WalletReservationsPlan{}, ErrWalletReservationConflict
	}
	if err := p.Wallet.Validate(); err != nil {
		return WalletReservationsPlan{}, err
	}
	byKey, remaining := make(map[string]WalletReservationHold), p.Wallet.Held
	for _, h := range f.Holds {
		if h.Amount <= 0 || h.Amount > remaining {
			return WalletReservationsPlan{}, dbo4wallet.ErrHoldNotFound
		}
		byKey[h.HoldKey], remaining = h, remaining-h.Amount
	}
	move := func(key, op string, amount int) error {
		if _, err := dbo4wallet.ValidateScopeMove(r.Currency, op); err != nil {
			return err
		}
		next, err := checkNextSeq(p.Wallet.Seq)
		if err != nil {
			return err
		}
		overdrawn := 0
		switch op {
		case dbo4wallet.OpCmHold:
			if p.Wallet.Available() < amount || p.Wallet.Held > math.MaxInt-amount {
				return dbo4wallet.ErrInsufficientAvailable
			}
			p.Wallet.Held += amount
		case dbo4wallet.OpCmCharge:
			if p.Wallet.Held < amount || p.Wallet.Balance < -math.MaxInt+amount {
				return dbo4wallet.ErrHoldNotFound
			}
			overdrawn = amount - min(amount, max(0, p.Wallet.Balance))
			p.Wallet.Balance -= amount
			p.Wallet.Held -= amount
		case dbo4wallet.OpCmHoldRelease:
			// Exact source holds were bounded by the original aggregate;
			// charge+release exhaust each distinct source at most once.
			p.Wallet.Held -= amount
		}
		applyWalletItemBounds(&p.Wallet, r.Currency, f.Scope.MaxOverdraft, next)
		p.Moves = append(p.Moves, WalletReservationMove{key, op, amount, overdrawn, p.Wallet})
		return nil
	}
	for _, c := range commands {
		h, exists := byKey[c.HoldKey]
		var err error
		switch c.Action {
		case "reserve":
			if exists || c.TargetAmount <= 0 || c.ChargeAmount != 0 {
				return WalletReservationsPlan{}, ErrWalletReservationConflict
			}
			err = move(c.HoldKey, dbo4wallet.OpCmHold, c.TargetAmount)
			h = WalletReservationHold{c.HoldKey, c.TargetAmount, dbo4wallet.HoldStateHeld}
		case "increase":
			if !exists || c.TargetAmount < h.Amount || c.ChargeAmount != 0 {
				return WalletReservationsPlan{}, ErrWalletReservationConflict
			}
			if c.TargetAmount > h.Amount {
				err = move(c.HoldKey, dbo4wallet.OpCmHold, c.TargetAmount-h.Amount)
			}
			h.Amount = c.TargetAmount
		case "settle", "release":
			if !exists || c.TargetAmount != 0 || c.ChargeAmount < 0 || c.ChargeAmount > h.Amount || (c.Action == "release" && c.ChargeAmount != 0) {
				return WalletReservationsPlan{}, ErrWalletReservationConflict
			}
			if c.ChargeAmount > 0 {
				err = move(c.HoldKey, dbo4wallet.OpCmCharge, c.ChargeAmount)
			}
			if err == nil && h.Amount > c.ChargeAmount {
				err = move(c.HoldKey, dbo4wallet.OpCmHoldRelease, h.Amount-c.ChargeAmount)
			}
			h.State = dbo4wallet.HoldStateReleased
			if c.ChargeAmount > 0 {
				h.State = dbo4wallet.HoldStateConsumed
			}
		default:
			return WalletReservationsPlan{}, ErrWalletReservationConflict
		}
		if err != nil {
			return WalletReservationsPlan{}, err
		}
		p.Holds = append(p.Holds, h)
	}
	return p, nil
}
