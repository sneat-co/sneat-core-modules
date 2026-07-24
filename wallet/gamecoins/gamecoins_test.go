package gamecoins

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/wallet/facade4wallet"
)

type moveCall struct {
	userID string
	req    facade4wallet.WalletMoveRequest
}

// withStubbedWallet swaps creditFn/spendFn for recorders that return errFn(req),
// restoring the originals on cleanup. Returns pointers to the recorded calls.
func withStubbedWallet(t *testing.T, creditErr, spendErr func(req facade4wallet.WalletMoveRequest) error) (credits, spends *[]moveCall) {
	t.Helper()
	c, s := &[]moveCall{}, &[]moveCall{}
	origC, origS := creditFn, spendFn
	creditFn = func(_ context.Context, userID string, req facade4wallet.WalletMoveRequest) error {
		*c = append(*c, moveCall{userID, req})
		if creditErr != nil {
			return creditErr(req)
		}
		return nil
	}
	spendFn = func(_ context.Context, userID string, req facade4wallet.WalletMoveRequest) error {
		*s = append(*s, moveCall{userID, req})
		if spendErr != nil {
			return spendErr(req)
		}
		return nil
	}
	t.Cleanup(func() { creditFn, spendFn = origC, origS })
	return c, s
}

func TestEnsureDailyAllowance_GrantsStarterAndDaily(t *testing.T) {
	origNow := now
	now = func() time.Time { return time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { now = origNow })

	credits, _ := withStubbedWallet(t, nil, nil)
	if err := EnsureDailyAllowance(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
	if len(*credits) != 2 {
		t.Fatalf("expected 2 credits (starter + daily), got %d", len(*credits))
	}
	starter := (*credits)[0].req
	if starter.Amount != StarterGrant || starter.Currency != Currency || starter.IdempotencyKey != "coin:starter:u1" {
		t.Errorf("starter grant wrong: %+v", starter)
	}
	daily := (*credits)[1].req
	if daily.Amount != DailyGrant || daily.IdempotencyKey != "coin:daily:u1:2026-07-24" {
		t.Errorf("daily grant wrong: %+v", daily)
	}
}

func TestEnsureDailyAllowance_IdempotentReplayIsNoError(t *testing.T) {
	replay := func(facade4wallet.WalletMoveRequest) error { return facade4wallet.ErrAlreadyProcessed }
	withStubbedWallet(t, replay, nil)
	if err := EnsureDailyAllowance(context.Background(), "u1"); err != nil {
		t.Fatalf("idempotent replay should be nil, got %v", err)
	}
}

func TestEnsureDailyAllowance_PropagatesRealError(t *testing.T) {
	boom := errors.New("db down")
	withStubbedWallet(t, func(facade4wallet.WalletMoveRequest) error { return boom }, nil)
	if err := EnsureDailyAllowance(context.Background(), "u1"); !errors.Is(err, boom) {
		t.Fatalf("expected the real error to propagate, got %v", err)
	}
}

func TestStake_DebitsAndMapsErrors(t *testing.T) {
	_, spends := withStubbedWallet(t, nil, nil)
	if err := Stake(context.Background(), "u1", 30, "game7:round2:u1"); err != nil {
		t.Fatal(err)
	}
	if len(*spends) != 1 || (*spends)[0].req.Amount != 30 || (*spends)[0].req.IdempotencyKey != "game7:round2:u1" {
		t.Fatalf("stake spend wrong: %+v", *spends)
	}

	withStubbedWallet(t, nil, func(facade4wallet.WalletMoveRequest) error { return facade4wallet.ErrInsufficientFunds })
	if err := Stake(context.Background(), "u1", 999, "k"); !errors.Is(err, facade4wallet.ErrInsufficientFunds) {
		t.Fatalf("expected ErrInsufficientFunds, got %v", err)
	}

	withStubbedWallet(t, nil, func(facade4wallet.WalletMoveRequest) error { return facade4wallet.ErrAlreadyProcessed })
	if err := Stake(context.Background(), "u1", 10, "k"); err != nil {
		t.Fatalf("replayed stake should be nil, got %v", err)
	}
}

func TestAward_Credits(t *testing.T) {
	credits, _ := withStubbedWallet(t, nil, nil)
	if err := Award(context.Background(), "u2", 60, "game7:payout:u2"); err != nil {
		t.Fatal(err)
	}
	if len(*credits) != 1 || (*credits)[0].req.Amount != 60 || (*credits)[0].req.Operation != "coin_award" {
		t.Fatalf("award credit wrong: %+v", *credits)
	}
}

func TestKeysAndMoveReq(t *testing.T) {
	if starterKey("u1") != "coin:starter:u1" {
		t.Errorf("starterKey = %q", starterKey("u1"))
	}
	if dailyKey("u1", "2026-07-24") != "coin:daily:u1:2026-07-24" {
		t.Errorf("dailyKey = %q", dailyKey("u1", "2026-07-24"))
	}
	req := moveReq(42, "k", "op")
	if req.Currency != Currency || req.Amount != 42 || req.IdempotencyKey != "k" || req.Operation != "op" {
		t.Errorf("moveReq = %+v", req)
	}
}

func TestToday_IsUTCDate(t *testing.T) {
	origNow := now
	now = func() time.Time { return time.Date(2026, 12, 31, 23, 30, 0, 0, time.FixedZone("x", 3600)) }
	t.Cleanup(func() { now = origNow })
	if today() != "2026-12-31" {
		t.Errorf("today() = %q, want 2026-12-31 (UTC)", today())
	}
}
