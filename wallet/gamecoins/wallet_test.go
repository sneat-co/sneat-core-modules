package gamecoins

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestWallet_DelegatesToThePackageFunctions(t *testing.T) {
	origNow := now
	now = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = origNow })
	spendErr := errors.New("insufficient")
	credits, spends := withStubbedWallet(t, nil, func(_ facade4wallet.WalletMoveRequest) error { return spendErr })
	ctx := context.Background()
	wallet := Wallet{}

	if err := wallet.EnsureDailyAllowance(ctx, "u1"); err != nil {
		t.Fatalf("EnsureDailyAllowance: %v", err)
	}
	if len(*credits) != 2 {
		t.Fatalf("EnsureDailyAllowance credited %d times, want 2 (starter + daily)", len(*credits))
	}
	if err := wallet.Award(ctx, "u1", 7, "win-1"); err != nil {
		t.Fatalf("Award: %v", err)
	}
	if last := (*credits)[len(*credits)-1].req; last.Amount != 7 || last.IdempotencyKey != "win-1" {
		t.Errorf("Award credited %+v", last)
	}
	if err := wallet.Stake(ctx, "u1", 5, "bet-1"); !errors.Is(err, spendErr) {
		t.Errorf("Stake err = %v, want %v", err, spendErr)
	}
	if len(*spends) != 1 || (*spends)[0].req.Amount != 5 || (*spends)[0].req.IdempotencyKey != "bet-1" {
		t.Errorf("Stake spent %+v", *spends)
	}

	if err := dbo4wallet.RegisterCoreScopes(); err != nil {
		t.Fatal(err)
	}
	origGetUser := dal4userus.GetUserByID
	t.Cleanup(func() { dal4userus.GetUserByID = origGetUser })
	dal4userus.GetUserByID = func(_ context.Context, _ dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		user := dbo4userus.NewUserEntry(userID)
		user.Data.Wallet = map[string]dbo4wallet.WalletItem{Product + ":" + Currency: {Balance: 42}}
		return user, nil
	}
	balanceCtx := facade.WithSneatDB(ctx, sneatcoretesting.NewInMemoryTestDB())
	if balance, err := wallet.Balance(balanceCtx, "u1"); err != nil || balance != 42 {
		t.Errorf("Balance = %d, %v; want 42, nil", balance, err)
	}
}
