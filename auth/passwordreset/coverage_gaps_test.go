package passwordreset

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

type perKeySetFailureDB struct{ dal.DB }

func (db perKeySetFailureDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(ctx, perKeySetFailureTx{tx})
	}, opts...)
}

type perKeySetFailureTx struct{ dal.ReadwriteTransaction }

func (tx perKeySetFailureTx) Set(ctx context.Context, r record.Record) error {
	if r.Key().ID != "global" {
		return errors.New("injected per-key write failure")
	}
	return tx.ReadwriteTransaction.Set(ctx, r)
}

func TestDALLimiterPerKeyWriteFailureDeniesWithoutLeakingDetail(t *testing.T) {
	limiter, err := NewDALLimiter(perKeySetFailureDB{protectedLimiterDB(t)}, DALLimiterConfig{})
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := limiter.Allow(context.Background(), "ip:203.0.113.9")
	if allowed || err == nil {
		t.Fatalf("allowed=%v err=%v, want denial with error", allowed, err)
	}
	if strings.Contains(err.Error(), "injected") {
		t.Fatalf("limiter leaked store detail: %v", err)
	}
}

func TestNewServiceDefaultsToBoundedMemoryLimiter(t *testing.T) {
	var outcomes []Outcome
	sender := new(recordingSender)
	service, err := NewService(Config{
		Products:      []Product{{Origin: "https://datatug.app", Brand: "DataTug", ActionURL: "https://datatug.app/__/auth/action"}},
		LinkGenerator: new(testLinkGenerator), Sender: sender,
		Observer: ObserverFunc(func(_ context.Context, o Outcome) { outcomes = append(outcomes, o) }),
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := registerTestHandler(t, service)
	for i := 0; i < 6; i++ {
		if r := postReset(t, handler, "https://datatug.app", `{"email":"person@example.com"}`); r.Code != http.StatusAccepted {
			t.Fatalf("request %d status=%d", i, r.Code)
		}
	}
	if len(outcomes) != 6 || outcomes[4] != OutcomeAccepted || outcomes[5] != OutcomeRateLimited || len(sender.emails) != 5 {
		t.Fatalf("outcomes=%v sent=%d, want five accepted then rate limited", outcomes, len(sender.emails))
	}
}

func TestLimitOutcomeMapsEveryInput(t *testing.T) {
	if got := limitOutcome(true, nil); got != OutcomeAccepted {
		t.Errorf("allowed: %q", got)
	}
	if got := limitOutcome(false, nil); got != OutcomeRateLimited {
		t.Errorf("denied: %q", got)
	}
	if got := limitOutcome(true, errors.New("x")); got != OutcomeRateLimitError {
		t.Errorf("error: %q", got)
	}
}

func TestMemoryLimiterCountsRequestsInsideWindow(t *testing.T) {
	limiter := NewMemoryLimiter(2, time.Hour, 10)
	for i, want := range []bool{true, true, false} {
		if got, err := limiter.Allow(context.Background(), "k"); err != nil || got != want {
			t.Fatalf("request %d allowed=%v err=%v, want %v", i, got, err, want)
		}
	}
	if limiter.entries["k"].count != 2 {
		t.Fatalf("count=%d, want 2", limiter.entries["k"].count)
	}
}

func TestValidateContinueURLRejectsEmptyOversizedAndMultilineValues(t *testing.T) {
	for _, raw := range []string{"", strings.Repeat("a", maxReturnURLBytes+1), "/ok\r\nSet-Cookie: x=y", "/ok\nx"} {
		if got, err := validateContinueURL(raw, "https://datatug.app"); err == nil || got != "" {
			t.Errorf("validateContinueURL(%q) = %q, %v", raw, got, err)
		}
	}
}

func TestValidateContinueURLAcceptsAbsoluteSameOriginURLs(t *testing.T) {
	for raw, want := range map[string]string{
		"https://datatug.app":         "https://datatug.app/",
		"https://datatug.app/a/b?c=d": "https://datatug.app/a/b?c=d",
		"/account/login?from=reset":   "https://datatug.app/account/login?from=reset",
	} {
		if got, err := validateContinueURL(raw, "https://datatug.app"); err != nil || got != want {
			t.Errorf("validateContinueURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestRewriteActionLinkRejectsUnparsableGeneratedLink(t *testing.T) {
	action, err := parseActionURL("https://datatug.app/__/auth/action")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := rewriteActionLink("://missing-scheme", action, "https://datatug.app/login"); err == nil || got != "" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFirebaseLinkGeneratorConstructorsReportInitializationFailures(t *testing.T) {
	t.Run("app", func(t *testing.T) {
		t.Setenv("FIREBASE_CONFIG", "{not json")
		generator, err := NewFirebaseLinkGeneratorWithProject(context.Background(), "")
		if err == nil || generator != nil || !strings.Contains(err.Error(), "initialize Firebase Admin") {
			t.Fatalf("generator=%v err=%v", generator, err)
		}
	})
	t.Run("auth", func(t *testing.T) {
		t.Setenv("FIREBASE_AUTH_EMULATOR_HOST", "")
		t.Setenv("FIREBASE_CONFIG", "")
		t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", t.TempDir()+"/missing-credentials.json")
		generator, err := NewFirebaseLinkGeneratorWithProject(context.Background(), "demo-project")
		if err == nil || generator != nil || !strings.Contains(err.Error(), "initialize Firebase Auth") {
			t.Fatalf("generator=%v err=%v", generator, err)
		}
	})
}
