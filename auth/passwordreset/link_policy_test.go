package passwordreset

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"firebase.google.com/go/v4/auth"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/emails"
)

type linkSource struct{ err error }

func (g linkSource) GeneratePasswordResetLink(context.Context, string, *auth.ActionCodeSettings) (string, error) {
	return "", g.err
}
func (g linkSource) GenerateEmailSignInLink(_ context.Context, _ string, s *auth.ActionCodeSettings) (string, error) {
	return "https://example.firebaseapp.com/__/auth/action?mode=signIn&oobCode=code&continueUrl=" +
		strings.NewReplacer(":", "%3A", "/", "%2F").Replace(s.URL), g.err
}

// askLinks returns a visitor of a service with small limits. It asks for a link
// and gives the status, and counts the emails.
func askLinks(t *testing.T, db dal.DB, linkErr, sendErr error) (ask func(network, email string) int, sent *atomic.Int32) {
	t.Helper()
	sent = new(atomic.Int32)
	service, err := NewService(Config{
		Products: []Product{{Origin: "https://hextlers.com", Links: &LinkPolicy{
			ClientIP: func(r *http.Request) string { return r.RemoteAddr }, DB: db,
			Requests: LinkLimit{8, 10 * time.Minute}, Network: LinkLimit{3, 10 * time.Minute},
			Product: LinkLimit{5, time.Hour}, Email: LinkLimit{2, 15 * time.Minute},
		}}},
		LinkGenerator: linkSource{linkErr}, Limiter: allowLimiter{},
		Sender: SenderFunc(func(context.Context, emails.Email) error { sent.Add(1); return sendErr }),
	})
	if err != nil {
		t.Fatal(err)
	}
	return func(network, email string) int {
		r := httptest.NewRequest(http.MethodPost, RequestEmailSignInLinkPath, strings.NewReader(`{"email":"`+email+`@example.com"}`))
		r.Header.Set("Origin", "https://hextlers.com")
		r.RemoteAddr = network
		w := httptest.NewRecorder()
		service.handleEmailSignInLinkRequest(w, r)
		return w.Code
	}, sent
}

func TestLinkLimits(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	linkClock = func() time.Time { return now }
	defer func() { linkClock = time.Now }()
	db := protectedLimiterDB(t)
	ask, sent := askLinks(t, db, nil, nil)
	const school, home, office = "203.0.113.1", "203.0.113.2", "203.0.113.3"
	step := func(network, email string, status, emails int) {
		t.Helper()
		if got := ask(network, email); got != status || int(sent.Load()) != emails {
			t.Fatalf("%s from %s: status %d, %d emails; want %d, %d", email, network, got, sent.Load(), status, emails)
		}
	}
	step(school, "a", 202, 1)
	step(school, "a", 202, 2)
	step(school, "a", 202, 2) // Nothing is sent, and nothing says so.
	step(school, "b", 202, 3) // The refused one cost the school no email.
	step(school, "c", 429, 3)
	step(home, "c", 202, 4) // Nor did it cost c or the product.
	for range 4 {
		step(home, "a", 202, 4)
	}
	now = now.Add(15 * time.Minute)
	step(home, "a", 202, 5)
	step(office, "d", 503, 5)
	now = now.Add(time.Hour)
	step(office, "d", 202, 6)

	// One address cannot be repeated without end.
	step(office, "d", 202, 7)
	for range 6 {
		step(office, "d", 202, 7)
	}
	step(office, "d", 429, 7)
	step(office, "f", 429, 7)

	// Password resets and other products have their own budget.
	shared, err := NewDALLimiter(db, DALLimiterConfig{MaxRequestsPerKey: 1, MaxRequestsPerWindow: 1})
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := shared.Allow(t.Context(), "email:a"); err != nil || !allowed {
		t.Fatalf("links stop password resets: %v %v", allowed, err)
	}
}

func TestLinkLimitsHoldForRequestsAtTheSameTime(t *testing.T) {
	ask, sent := askLinks(t, protectedLimiterDB(t), nil, nil)
	var all sync.WaitGroup
	for i := range 20 {
		all.Go(func() { ask(fmt.Sprintf("203.0.113.%d", i), fmt.Sprintf("player%d", i)) })
	}
	all.Wait()
	if sent.Load() != 5 {
		t.Fatalf("%d emails, want the 5 of the product", sent.Load())
	}
}

func TestLinkQueueDoesNotHoldRequestsForever(t *testing.T) {
	linkCountTimeout = 20 * time.Millisecond
	linkQueue <- struct{}{}
	defer func() { linkCountTimeout = 10 * time.Second; <-linkQueue }()
	ask, sent := askLinks(t, protectedLimiterDB(t), nil, nil)
	if got := ask("203.0.113.1", "a"); got != 503 || sent.Load() != 0 {
		t.Fatalf("status %d, %d emails", got, sent.Load())
	}
}

func TestLinkAnswerSaysThatNothingWasSent(t *testing.T) {
	down := errors.New("down")
	shared := hashLimiterKey("links https://hextlers.com product")
	for _, tc := range []struct {
		name, network string
		db            dal.DB
		link, send    error
		want          int
	}{
		{"address not proven", "", nil, nil, nil, 503},
		{"own counter not read", "203.0.113.1", linkReadFailure{protectedLimiterDB(t)}, nil, nil, 503},
		{"shared counter not read", "203.0.113.1", &limiterOrderDB{DB: protectedLimiterDB(t), failRead: shared}, nil, nil, 503},
		{"shared counter damaged", "203.0.113.1", &limiterOrderDB{DB: protectedLimiterDB(t), decodeRead: shared}, nil, nil, 503},
		{"counter not writable", "203.0.113.1", linkWriteFailure{protectedLimiterDB(t)}, nil, nil, 503},
		{"links switched off", "203.0.113.1", nil, errors.New("OPERATION_NOT_ALLOWED"), nil, 503},
		{"email service down", "203.0.113.1", nil, nil, down, 503},
		{"disabled account", "203.0.113.1", nil, errors.New("USER_DISABLED"), nil, 202},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.db == nil {
				tc.db = protectedLimiterDB(t)
			}
			ask, _ := askLinks(t, tc.db, tc.link, tc.send)
			if got := ask(tc.network, "a"); got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

type linkReadFailure struct{ dal.DB }

func (linkReadFailure) Get(context.Context, record.Record) error { return errors.New("down") }

type linkWriteFailure struct{ dal.DB }

func (db linkWriteFailure) RunReadwriteTransaction(ctx context.Context, work dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return db.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return work(ctx, linkWriteFailureTx{tx})
	}, opts...)
}

type linkWriteFailureTx struct{ dal.ReadwriteTransaction }

func (linkWriteFailureTx) Set(context.Context, record.Record) error { return errors.New("down") }

func TestLinkPolicyNeedsDatabaseAndAddress(t *testing.T) {
	_, err := NewService(Config{LinkGenerator: linkSource{}, Sender: new(recordingSender), Products: []Product{{Origin: "https://hextlers.com", Links: &LinkPolicy{}}}})
	if err == nil {
		t.Fatal("links without limits accepted")
	}
}

func TestNetworkOf(t *testing.T) {
	for address, want := range map[string]string{
		"": "", "unknown": "", "203.0.113.9": "203.0.113.9", "::ffff:203.0.113.9": "203.0.113.9",
		"2001:db8:1:2ff::1": "2001:db8:1:200::/56", "2001:db8:1:201:ffff::9": "2001:db8:1:200::/56",
	} {
		if got := networkOf(address); got != want {
			t.Errorf("%q: %q, want %q", address, got, want)
		}
	}
}
