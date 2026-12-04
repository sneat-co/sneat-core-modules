package facade4wallet

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
)

func bonusLeg(kind WalletMoveKind, amount int, key string) UserWalletLeg {
	return UserWalletLeg{Kind: kind, WalletMoveRequest: WalletMoveRequest{Product: bonusProduct, Currency: dbo4wallet.BonusCurrency, Amount: amount, IdempotencyKey: key, Operation: "op"}}
}

// countingTx counts writes, fails the Nth Insert, every Update, or Gets of one
// collection, and can corrupt a loaded user record.
type countingTx struct {
	dal.ReadwriteTransaction
	writes           int
	failInsertOnCall int
	inserts          int
	failUpdate       bool
	failGetOf        string // collection whose Get fails
	failGetID        string // document ID whose Get fails
	corruptUser      bool
	corruptOutDebit  int // when > 0, a loaded service-out receipt reports this balanceDebitMinor
}

func (t *countingTx) Get(ctx context.Context, r dalrecord.Record) error {
	if (t.failGetOf != "" && r.Key().Collection() == t.failGetOf) || (t.failGetID != "" && r.Key().ID == t.failGetID) {
		return errors.New("injected get failure")
	}
	if err := t.ReadwriteTransaction.Get(ctx, r); err != nil {
		return err
	}
	if u, ok := r.Data().(*dbo4userus.UserDbo); ok && t.corruptUser {
		u.Wallet = map[string]dbo4wallet.WalletItem{"unregistered:EUR": {}}
	}
	if m, ok := r.Data().(*walletMoveIdempotencyDbo); ok && t.corruptOutDebit > 0 && m.Kind == providerOutflowOutKind {
		m.BalanceDebitMinor = t.corruptOutDebit
	}
	return nil
}

func (t *countingTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	t.inserts++
	if t.inserts == t.failInsertOnCall {
		return errors.New("injected insert failure")
	}
	t.writes++
	return t.ReadwriteTransaction.Insert(ctx, r, opts...)
}

func (t *countingTx) Update(ctx context.Context, key *dalrecord.Key, u []update.Update, opts ...dal.Precondition) error {
	if t.failUpdate {
		return errors.New("injected update failure")
	}
	t.writes++
	return t.ReadwriteTransaction.Update(ctx, key, u, opts...)
}

func runCountingMoves(t *testing.T, db dal.DB, tx *countingTx, moves []UserWalletMove) error {
	t.Helper()
	var err error
	_ = db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, inner dal.ReadwriteTransaction) error {
		tx.ReadwriteTransaction = inner
		err = MoveUserWalletsTx(ctx, tx, moves)
		return err
	})
	return err
}

func seedBonusUser(t *testing.T, bonus int) dal.DB {
	t.Helper()
	registerBonusProduct(t)
	db := sneatcoretesting.NewMemoryDB()
	seedInvoiceUser(t, db, "u1")
	if bonus > 0 {
		require.NoError(t, runCountingMoves(t, db, &countingTx{}, []UserWalletMove{{UserID: "u1", Legs: []UserWalletLeg{bonusLeg(WalletMoveCredit, bonus, "seed")}}}))
	}
	return db
}

func TestMoveUserWalletsTx_RefusesBadRequestsBeforeAnyRead(t *testing.T) {
	registerBonusProduct(t)
	ok := func() []UserWalletMove {
		return []UserWalletMove{{UserID: "u1", Legs: []UserWalletLeg{bonusLeg(WalletMoveCredit, 5, "k1")}}}
	}
	type refusal struct {
		mutate func([]UserWalletMove) []UserWalletMove
		want   string // the refused field or cause
	}
	cases := map[string]refusal{
		"no moves":      {func([]UserWalletMove) []UserWalletMove { return nil }, "moves"},
		"no user":       {func(m []UserWalletMove) []UserWalletMove { m[0].UserID = ""; return m }, "userID"},
		"no legs":       {func(m []UserWalletMove) []UserWalletMove { m[0].Legs = nil; return m }, "legs"},
		"same user":     {func(m []UserWalletMove) []UserWalletMove { return append(m, ok()[0]) }, "appears in more than one move"},
		"zero kind":     {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].Kind = 0; return m }, "kind"},
		"unknown kind":  {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].Kind = WalletMoveForfeit + 1; return m }, "kind"},
		"no currency":   {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].Currency = ""; return m }, "currency"},
		"no amount":     {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].Amount = 0; return m }, "positive magnitude"},
		"no key":        {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].IdempotencyKey = ""; return m }, "idempotencyKey"},
		"unregistered":  {func(m []UserWalletMove) []UserWalletMove { m[0].Legs[0].Product = "nope"; return m }, "not registered"},
		"duplicate key": {func(m []UserWalletMove) []UserWalletMove { m[0].Legs = append(m[0].Legs, m[0].Legs[0]); return m }, "used twice"},
	}
	for name, tc := range cases {
		// Any read would be a bug: validation precedes every read.
		err := MoveUserWalletsTx(context.Background(), &faultyTx{failGet: errors.New("read before validation")}, tc.mutate(ok()))
		require.ErrorContains(t, err, tc.want, name)
		require.NotContains(t, err.Error(), "read before validation", name)
	}
	require.ErrorContains(t, MoveUserWalletsTx(context.Background(), nil, ok()), "require a transaction")
}

func TestMoveUserWalletsTx_ReadFailuresWriteNothing(t *testing.T) {
	db := seedBonusUser(t, 10)
	for name, tx := range map[string]*countingTx{
		"user read":    {failGetOf: dbo4userus.UsersCollection},
		"marker read":  {failGetOf: IdempotencyKeysCollection},
		"invalid user": {corruptUser: true},
	} {
		err := runCountingMoves(t, db, tx, []UserWalletMove{{UserID: "u1", Legs: []UserWalletLeg{bonusLeg(WalletMoveSpend, 1, "k-"+name)}}})
		require.Error(t, err, name)
		require.Zero(t, tx.writes, name)
	}
}

func TestMoveUserWalletsTx_CreditOverflowWritesNothing(t *testing.T) {
	db := seedBonusUser(t, 10)
	tx := &countingTx{}
	err := runCountingMoves(t, db, tx, []UserWalletMove{{UserID: "u1", Legs: []UserWalletLeg{bonusLeg(WalletMoveCredit, int(^uint(0)>>1), "big")}}})
	require.ErrorContains(t, err, "exceeds maximum balance")
	require.Zero(t, tx.writes)
}

func TestMoveUserWalletsTx_WriteFailuresAreReturned(t *testing.T) {
	db := seedBonusUser(t, 10)
	for name, tx := range map[string]*countingTx{
		"journal insert": {failInsertOnCall: 1},
		"marker insert":  {failInsertOnCall: 2},
		"user update":    {failUpdate: true},
	} {
		err := runCountingMoves(t, db, tx, []UserWalletMove{{UserID: "u1", Legs: []UserWalletLeg{bonusLeg(WalletMoveSpend, 1, "w-"+name)}}})
		require.Error(t, err, name)
	}
}

func TestUserWalletMoveApplied(t *testing.T) {
	db := seedBonusUser(t, 10)
	check := func(tx *countingTx, userID, key string) (ok bool, err error) {
		_ = db.RunReadwriteTransaction(t.Context(), func(ctx context.Context, inner dal.ReadwriteTransaction) error {
			tx.ReadwriteTransaction = inner
			ok, err = UserWalletMoveApplied(ctx, tx, userID, key)
			return err
		})
		return ok, err
	}
	ok, err := check(&countingTx{}, "u1", "seed")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = check(&countingTx{}, "u1", "never")
	require.NoError(t, err)
	require.False(t, ok)
	_, err = check(&countingTx{failGetOf: IdempotencyKeysCollection}, "u1", "seed")
	require.Error(t, err)
	_, err = check(&countingTx{}, "", "seed")
	require.Error(t, err)
	_, err = check(&countingTx{}, "u1", "")
	require.Error(t, err)
	_, err = UserWalletMoveApplied(context.Background(), nil, "u1", "seed")
	require.Error(t, err)
}
