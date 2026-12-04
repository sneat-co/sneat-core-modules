package facade4wallet

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/strongo/validation"
)

// WalletMoveKind is the direction of one leg of a UserWalletMove.
type WalletMoveKind int

const (
	// WalletMoveCredit adds the leg's Amount to the balance. Like
	// CreditUserWallet it never raises CashIn: an internal credit is not
	// paid-in cash and is not withdrawable.
	WalletMoveCredit WalletMoveKind = iota + 1
	// WalletMoveSpend subtracts the leg's Amount, like SpendFromUserWallet; the
	// balance never goes below 0. Forfeiting a whole bonus balance (e.g. at
	// withdrawal) is an ordinary spend leg.
	WalletMoveSpend
)

func (k WalletMoveKind) moveKind() (moveKind, error) {
	switch k {
	case WalletMoveCredit:
		return moveCredit, nil
	case WalletMoveSpend:
		return moveSpend, nil
	default:
		return 0, validation.NewErrBadRequestFieldValue("kind", "must be WalletMoveCredit or WalletMoveSpend")
	}
}

// UserWalletLeg is one idempotent credit or spend of one product wallet. Its
// WalletMoveRequest carries the product, currency, positive amount, audit
// operation label and the leg's own idempotency key.
type UserWalletLeg struct {
	Kind WalletMoveKind
	WalletMoveRequest
}

// UserWalletMove is the legs applied to one user's wallets. UserID is explicit:
// the caller (a payment webhook, a scheduled task) has no signed-in user.
type UserWalletMove struct {
	UserID string
	Legs   []UserWalletLeg
}

// userWalletMovePlan is one user's move after validation and the reads.
type userWalletMovePlan struct {
	params    *dal4userus.UserWorkerParams
	legs      []plannedWalletLeg
	walletIDs []string // wallet keys to stage, in first-touch order
}

type plannedWalletLeg struct {
	req       WalletMoveRequest
	kind      moveKind
	walletKey string
	balance   int // closing balance after this leg
	replay    bool
}

// MoveUserWalletsTx applies credit and spend legs to the wallets of one or more
// users inside the caller's transaction, all or nothing. It performs every read
// first (each user record and each leg's idempotency marker), then every write,
// as Firestore requires; the caller must not have written in tx before it.
//
// A user appears in at most one move and an idempotency key at most once per
// user. Legs of one user apply in order, so a credit can fund a later spend.
// A spend that would take a balance below 0 returns ErrInsufficientFunds and
// nothing is written. A leg whose key was already applied with the same kind,
// operation, product, currency and amount is skipped (a replay is a no-op,
// even if the balance has since dropped); the same key with a different leg
// returns ErrIdempotencyConflict and nothing is written. Markers and journal
// entries are those of CreditUserWallet and SpendFromUserWallet, so the two
// APIs replay each other's moves. Journal IDs within one call share a prefix
// and a zero-padded leg index, so they sort in leg order.
//
// Amounts are positive. A caller that derives a leg's amount from a balance
// (e.g. forfeiting the whole bonus balance at withdrawal) must check
// UserWalletMoveApplied for the leg's key first and omit the leg when it was
// already applied or the amount is 0: a recomputed amount is a different leg,
// refused as ErrIdempotencyConflict, and a 0 amount is refused.
func MoveUserWalletsTx(ctx context.Context, tx dal.ReadwriteTransaction, moves []UserWalletMove) error {
	if tx == nil {
		return errors.New("wallet moves require a transaction")
	}
	plans, err := planUserWalletMoves(moves)
	if err != nil {
		return err
	}
	started := time.Now()
	for _, plan := range plans { // reads only
		if err = readUserWalletMove(ctx, tx, plan, started); err != nil {
			return err
		}
	}
	for _, plan := range plans { // in memory only
		if err = stepUserWalletMove(plan); err != nil {
			return err
		}
	}
	for _, plan := range plans { // writes only
		if err = writeUserWalletMove(ctx, tx, plan); err != nil {
			return err
		}
	}
	return nil
}

// planUserWalletMoves validates every move and leg before anything is read.
func planUserWalletMoves(moves []UserWalletMove) ([]*userWalletMovePlan, error) {
	if len(moves) == 0 {
		return nil, validation.NewErrRequestIsMissingRequiredField("moves")
	}
	plans := make([]*userWalletMovePlan, 0, len(moves))
	users := make(map[string]bool, len(moves))
	for _, move := range moves {
		if move.UserID == "" {
			return nil, validation.NewErrRequestIsMissingRequiredField("userID")
		}
		if users[move.UserID] {
			return nil, validation.NewErrBadRequestFieldValue("userID", "appears in more than one move: "+move.UserID)
		}
		users[move.UserID] = true
		if len(move.Legs) == 0 {
			return nil, validation.NewErrRequestIsMissingRequiredField("legs")
		}
		plan := &userWalletMovePlan{params: &dal4userus.UserWorkerParams{User: dbo4userus.NewUserEntry(move.UserID)}}
		keys := make(map[string]bool, len(move.Legs))
		for _, leg := range move.Legs {
			kind, err := leg.Kind.moveKind()
			if err != nil {
				return nil, err
			}
			walletKey, err := leg.resolve()
			if err != nil {
				return nil, err
			}
			if keys[leg.IdempotencyKey] {
				return nil, validation.NewErrBadRequestFieldValue("idempotencyKey", "used twice for user "+move.UserID+": "+leg.IdempotencyKey)
			}
			keys[leg.IdempotencyKey] = true
			plan.legs = append(plan.legs, plannedWalletLeg{req: leg.WalletMoveRequest, kind: kind, walletKey: walletKey})
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// readUserWalletMove loads and validates the user record, then reads each
// leg's marker: unused, a replay, or a conflict.
func readUserWalletMove(ctx context.Context, tx dal.ReadwriteTransaction, plan *userWalletMovePlan, started time.Time) error {
	user := plan.params.User
	plan.params.Started = started
	if err := tx.Get(ctx, user.Record); err != nil {
		return fmt.Errorf("failed to load user record: %w", err)
	}
	if err := user.Data.Validate(); err != nil {
		return dbo4userus.InvalidRecordError("user record loaded from DB is not valid", user.ID, err)
	}
	for i := range plan.legs {
		leg := &plan.legs[i]
		err := refuseMoveReplay(ctx, tx, newWalletIdempotencyKey(user.ID, leg.req.IdempotencyKey), leg.req.IdempotencyKey,
			moveIdempotencyKind(leg.kind), leg.req.Operation, leg.req.Product, leg.req.Currency, leg.req.Amount)
		if errors.Is(err, ErrAlreadyProcessed) {
			leg.replay = true
		} else if err != nil {
			return err
		}
	}
	return nil
}

// stepUserWalletMove applies the user's new legs in order, in memory.
func stepUserWalletMove(plan *userWalletMovePlan) error {
	staged := make(map[string]dbo4wallet.WalletItem)
	for i := range plan.legs {
		leg := &plan.legs[i]
		if leg.replay {
			continue
		}
		item, touched := staged[leg.walletKey]
		if !touched {
			item = plan.params.User.Data.Wallet[leg.walletKey]
			plan.walletIDs = append(plan.walletIDs, leg.walletKey)
		}
		item, err := stepWalletMove(item, leg.req, leg.kind)
		if err != nil {
			return err
		}
		staged[leg.walletKey] = item
		leg.balance = item.Balance
	}
	for _, walletKey := range plan.walletIDs {
		stageWalletBalance(plan.params, walletKey, staged[walletKey])
	}
	return nil
}

// writeUserWalletMove inserts each new leg's journal entry and marker, then
// updates the user's wallet once per touched key.
func writeUserWalletMove(ctx context.Context, tx dal.ReadwriteTransaction, plan *userWalletMovePlan) error {
	if len(plan.walletIDs) == 0 {
		return nil // every leg was a replay
	}
	p := plan.params
	journalID := dal4wallet.NewTransactionID(p.Started)
	for i, leg := range plan.legs {
		if leg.replay {
			continue
		}
		if err := insertWalletMove(ctx, tx, p, leg.req, leg.kind, leg.balance, fmt.Sprintf("%s-%04d", journalID, i)); err != nil {
			return err
		}
	}
	if err := dal4userus.TxUpdateUser(ctx, tx, p.Started, p.User.Key, p.UserUpdates); err != nil {
		return fmt.Errorf("failed to apply updates to user record: %w", err)
	}
	return nil
}

// UserWalletMoveApplied reports whether userID's wallet already holds the
// idempotency marker key, i.e. a move with that key was applied. It is a read:
// call it before any write in tx.
func UserWalletMoveApplied(ctx context.Context, tx dal.ReadwriteTransaction, userID, idempotencyKey string) (bool, error) {
	if tx == nil {
		return false, errors.New("wallet move lookup requires a transaction")
	}
	if userID == "" {
		return false, validation.NewErrRequestIsMissingRequiredField("userID")
	}
	if idempotencyKey == "" {
		return false, validation.NewErrRequestIsMissingRequiredField("idempotencyKey")
	}
	marker := record.NewRecordWithData(newWalletIdempotencyKey(userID, idempotencyKey), new(walletMoveIdempotencyDbo))
	err := tx.Get(ctx, marker)
	if record.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to check wallet idempotency key: %w", err)
	}
	return true, nil
}
