package gamecoins

import (
	"context"
	"errors"
	"sync"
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

func TestClaimDailyAllowance_FirstVisitReportsBothAdditiveGrants(t *testing.T) {
	credits, _ := withStubbedWallet(t, nil, nil)
	claim, err := claimDailyAllowanceAt(
		context.Background(),
		"u1",
		time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}
	if !claim.StarterGranted || !claim.DailyGranted {
		t.Fatalf("claim = %+v, want both grants reported", claim)
	}
	if got := claim.GrantedCoins(); got != StarterGrant+DailyGrant {
		t.Fatalf("GrantedCoins() = %d, want %d", got, StarterGrant+DailyGrant)
	}
	if got := len(*credits); got != 2 {
		t.Fatalf("credit calls = %d, want 2", got)
	}
	if daily := (*credits)[1].req; daily.Amount != 100 || daily.IdempotencyKey != "coin:daily:u1:2026-07-24" {
		t.Fatalf("daily credit = %+v", daily)
	}
}

type idempotentCreditLedger struct {
	mu      sync.Mutex
	applied map[string]moveCall
	balance int
}

func (l *idempotentCreditLedger) credit(_ context.Context, userID string, req facade4wallet.WalletMoveRequest) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.applied[req.IdempotencyKey]; exists {
		return facade4wallet.ErrAlreadyProcessed
	}
	l.applied[req.IdempotencyKey] = moveCall{userID: userID, req: req}
	l.balance += req.Amount
	return nil
}

func withIdempotentCreditLedger(t *testing.T) *idempotentCreditLedger {
	t.Helper()
	ledger := &idempotentCreditLedger{applied: make(map[string]moveCall)}
	origCredit := creditFn
	creditFn = ledger.credit
	t.Cleanup(func() { creditFn = origCredit })
	return ledger
}

func TestClaimDailyAllowance_SameDayRetryReportsAlreadyClaimed(t *testing.T) {
	ledger := withIdempotentCreditLedger(t)
	at := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)

	first, err := claimDailyAllowanceAt(context.Background(), "u1", at)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := claimDailyAllowanceAt(context.Background(), "u1", at.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !first.StarterGranted || !first.DailyGranted {
		t.Fatalf("first claim = %+v", first)
	}
	if retry.StarterGranted || retry.DailyGranted || retry.GrantedCoins() != 0 {
		t.Fatalf("same-day retry = %+v / %d coins, want already claimed", retry, retry.GrantedCoins())
	}
	if ledger.balance != StarterGrant+DailyGrant {
		t.Fatalf("balance = %d, want %d", ledger.balance, StarterGrant+DailyGrant)
	}
}

func TestClaimDailyAllowance_NextUTCDayAddsExactlyDailyGrant(t *testing.T) {
	ledger := withIdempotentCreditLedger(t)
	firstDay := time.Date(2026, 7, 24, 23, 59, 0, 0, time.UTC)

	if _, err := claimDailyAllowanceAt(context.Background(), "u1", firstDay); err != nil {
		t.Fatal(err)
	}
	nextDay, err := claimDailyAllowanceAt(context.Background(), "u1", firstDay.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if nextDay.StarterGranted || !nextDay.DailyGranted {
		t.Fatalf("next-day claim = %+v, want daily only", nextDay)
	}
	if got := nextDay.GrantedCoins(); got != DailyGrant {
		t.Fatalf("next-day GrantedCoins() = %d, want %d", got, DailyGrant)
	}
	if ledger.balance != StarterGrant+2*DailyGrant {
		t.Fatalf("balance = %d, want %d", ledger.balance, StarterGrant+2*DailyGrant)
	}
}

func TestClaimDailyAllowance_ConcurrentRetriesCreditEachGrantOnce(t *testing.T) {
	ledger := withIdempotentCreditLedger(t)
	at := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	const callers = 32

	results := make(chan AllowanceClaim, callers)
	errors := make(chan error, callers)
	var wg sync.WaitGroup
	wg.Add(callers)
	for range callers {
		go func() {
			defer wg.Done()
			claim, err := claimDailyAllowanceAt(context.Background(), "u1", at)
			results <- claim
			errors <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errors)

	for err := range errors {
		if err != nil {
			t.Errorf("concurrent claim: %v", err)
		}
	}
	var starterWinners, dailyWinners int
	for claim := range results {
		if claim.StarterGranted {
			starterWinners++
		}
		if claim.DailyGranted {
			dailyWinners++
		}
	}
	if starterWinners != 1 || dailyWinners != 1 {
		t.Fatalf("grant winners = starter:%d daily:%d, want 1/1", starterWinners, dailyWinners)
	}
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.balance != StarterGrant+DailyGrant || len(ledger.applied) != 2 {
		t.Fatalf("ledger = balance:%d keys:%d, want %d/2", ledger.balance, len(ledger.applied), StarterGrant+DailyGrant)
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
	if got := dayAt(time.Date(2027, 1, 1, 0, 30, 0, 0, time.FixedZone("UTC+1", 3600))); got != "2026-12-31" {
		t.Errorf("dayAt() = %q, want 2026-12-31 (UTC)", got)
	}
}

func TestDefaultCreditAndSpendFn(t *testing.T) {
	_ = creditFn(context.Background(), "u1", facade4wallet.WalletMoveRequest{})
	_ = spendFn(context.Background(), "u1", facade4wallet.WalletMoveRequest{})
}

func TestBalance(t *testing.T) {
	// 1. GetSneatDB error
	errCtx := facade.WithSneatDBProvider(context.Background(), func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("provider error")
	})
	if _, err := Balance(errCtx, "u1"); err == nil {
		t.Fatal("expected error when DB provider fails")
	}

	// 2. GetUserByID error
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)

	origGetUser := dal4userus.GetUserByID
	defer func() { dal4userus.GetUserByID = origGetUser }()

	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		return dbo4userus.UserEntry{}, errors.New("user not found")
	}
	if _, err := Balance(ctx, "u1"); err == nil {
		t.Fatal("expected error when GetUserByID fails")
	}

	// 3. Success
	dal4userus.GetUserByID = func(ctx context.Context, tx dal.ReadSession, userID string) (dbo4userus.UserEntry, error) {
		user := dbo4userus.NewUserEntry(userID)
		user.Data.Wallet = map[string]dbo4wallet.WalletItem{
			Product + ":" + Currency: {Balance: 420},
		}
		return user, nil
	}
	if err := dbo4wallet.RegisterCoreScopes(); err != nil {
		t.Fatal(err)
	}
	bal, err := Balance(ctx, "u1")
	if err != nil || bal != 420 {
		t.Fatalf("Balance = (%d, %v), want (420, nil)", bal, err)
	}
}
