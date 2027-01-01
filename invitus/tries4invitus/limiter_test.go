package tries4invitus

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

type clock struct{ at time.Time }

func (c *clock) now() time.Time          { return c.at }
func (c *clock) advance(d time.Duration) { c.at = c.at.Add(d) }

func newLimiter() (*Limiter, *clock) {
	c := &clock{time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	return New(c.now), c
}

func user(id any) context.Context {
	return facade.NewContextWithUserID(context.Background(), fmt.Sprint(id))
}

func tryCode(t *testing.T, l *Limiter, ctx context.Context, code any, pin string, outcome Outcome) {
	t.Helper()
	try, err := l.Begin(ctx, fmt.Sprint(code), pin)
	if err != nil {
		t.Fatalf("%v refused: %v", code, err)
	}
	try.End(outcome)
}

func refused(t *testing.T, l *Limiter, ctx context.Context, code, pin string, wait time.Duration) *LimitedError {
	t.Helper()
	try, err := l.Begin(ctx, code, pin)
	var limited *LimitedError
	if try != nil || !errors.As(err, &limited) || limited.Wait != wait {
		t.Fatalf("%s: want a wait of %v, got %v, %v", code, wait, try, err)
	}
	return limited
}

func TestACallerWaitsAfterTenWrongCodes(t *testing.T) {
	l, c := newLimiter()
	ann, bob := user("ann"), user("bob")
	for i := range WrongPerCaller {
		tryCode(t, l, ann, "right", "", Right)
		tryCode(t, l, ann, i, "", NoSuchCode)
		if i < WrongPerCaller-1 {
			tryCode(t, l, ann, 0, "", NoSuchCode) // the same dead link again
		}
	}
	c.advance(time.Minute)
	if limited := refused(t, l, ann, "right", "", 9*time.Minute); limited.scope != byCaller || limited.InviteWait() != 9*time.Minute {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, bob, "right", "", Right) // also behind the same address
	c.advance(9 * time.Minute)
	tryCode(t, l, ann, "wrong", "", NoSuchCode)
}

func TestEverybodyWaitsAfterTooManyWrongCodes(t *testing.T) {
	l, c := newLimiter()
	for i := range 100 {
		tryCode(t, l, user(i), "the dead link of a big group", "", NoSuchCode)
	}
	for i := range WrongOverall - 1 {
		tryCode(t, l, user(i), i, "", NoSuchCode)
	}
	c.advance(20 * time.Second)
	if limited := refused(t, l, user("new"), "right", "", 40*time.Second); limited.scope != overall {
		t.Errorf("%+v", limited)
	}
	c.advance(40 * time.Second)
	tryCode(t, l, user("new"), "right", "", Right)
}

func TestAnInviteWaitsAfterTenWrongPINs(t *testing.T) {
	l, c := newLimiter()
	for i := range WrongPINs {
		tryCode(t, l, user(i), "invite", fmt.Sprint(i), WrongPIN)
	}
	c.advance(10 * time.Minute)
	if limited := refused(t, l, user("guest"), "invite", "1234", 50*time.Minute); limited.scope != byCode {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, user("guest"), "other", "1234", Right)
	c.advance(50 * time.Minute)
	tryCode(t, l, user("guest"), "invite", "1234", Right)
}

func TestSimultaneousTriesCannotPassTheLimit(t *testing.T) {
	l, c := newLimiter()
	var open []*Try
	for i := range WrongPerCaller {
		try, err := l.Begin(user("ann"), fmt.Sprint(i), "")
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, try)
	}
	if limited := refused(t, l, user("ann"), "right", "", busyWait); limited.scope != byCaller {
		t.Errorf("%+v", limited)
	}
	open[0].End(Right)
	open[0].End(NoSuchCode) // changes nothing
	tryCode(t, l, user("ann"), "right", "", Right)

	// A slow lookup does not count in a later window.
	c.advance(CallerWindow)
	tryCode(t, l, user("ann"), "wrong", "", NoSuchCode)
	for _, try := range open[1:] {
		try.End(NoSuchCode)
	}
	for i := range WrongPerCaller - 1 {
		tryCode(t, l, user("ann"), i, "", NoSuchCode)
	}
	if limited := refused(t, l, user("ann"), "right", "", CallerWindow); limited.scope != byCaller {
		t.Errorf("%+v", limited)
	}
}

func TestTheMemoryIsGivenBack(t *testing.T) {
	l, c := newLimiter()
	for i := range 1000 {
		tryCode(t, l, user(i), i, "1234", Right)
	}
	if len(l.counts) != 0 {
		t.Errorf("right codes left %d windows", len(l.counts))
	}
	tryCode(t, l, user("ann"), "invite", "0000", WrongPIN)
	c.advance(PINWindow)
	tryCode(t, l, user("bob"), "code", "", Right)
	if len(l.counts) != 0 {
		t.Errorf("%d windows are left after an hour", len(l.counts))
	}
}

func TestLongIDsHaveNoLimit(t *testing.T) {
	l, _ := newLimiter()
	for range 2 * WrongPerCaller {
		tryCode(t, l, user("ann"), "mi_"+strings.Repeat("a", 32), "pin", NoSuchCode)
	}
	if len(l.counts) != 0 {
		t.Error("a long ID was counted")
	}
}

func TestConcurrentCallers(t *testing.T) {
	l := New(nil)
	var wait sync.WaitGroup
	for i := range 200 {
		wait.Go(func() {
			if try, err := l.Begin(user(i%5), fmt.Sprint(i), ""); err == nil {
				try.End(NoSuchCode)
			}
		})
	}
	wait.Wait()
	if wrong := len(l.counts[countKey{}].wrong); wrong == 0 || wrong > 5*WrongPerCaller {
		t.Errorf("%d wrong codes", wrong)
	}
}

func TestCallers(t *testing.T) {
	t.Cleanup(func() { SetClientAddress(nil) })
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	if caller := networkOf(r); caller != "" {
		t.Errorf("no address is known, got %q", caller)
	}
	for address, want := range map[string]string{
		"203.0.113.7":           "network 203.0.113.7",
		"::ffff:203.0.113.7":    "network 203.0.113.7",
		"2001:db8:1:22ff::1":    "network 2001:db8:1:2200::/56",
		"":                      "",
		"203.0.113.7, 10.0.0.1": "",
	} {
		SetClientAddress(func(*http.Request) string { return address })
		if caller := networkOf(r); caller != want {
			t.Errorf("%q: %q, want %q", address, caller, want)
		}
	}
	bot := WithCaller(context.Background(), "telegram 7")
	for want, ctx := range map[caller]context.Context{
		{}:                       context.Background(),
		{byCaller, "telegram 7"}: bot,
		{byCaller, "user ann"}:   facade.NewContextWithUserID(bot, "ann"),
	} {
		if got := callerOf(ctx); got != want {
			t.Errorf("%v, want %v", got, want)
		}
	}
	SetClientAddress(func(*http.Request) string { return "203.0.113.7" })
	signedIn := sneatauth.NewContextWithAuthToken(context.Background(), &sneatauth.Token{UID: "ann"})
	if got := callerOf(WithVisitor(signedIn, r)); got != (caller{byCaller, "user ann"}) {
		t.Errorf("a signed-in visitor is %v", got)
	}
	if got := callerOf(WithVisitor(context.Background(), r)); got != (caller{byNetwork, "network 203.0.113.7"}) {
		t.Errorf("a visitor is %v", got)
	}
	// Without a caller only the limit for everybody applies.
	l, _ := newLimiter()
	for i := range WrongOverall {
		tryCode(t, l, context.Background(), i, "", NoSuchCode)
	}
	if limited := refused(t, l, context.Background(), "right", "", OverallWindow); limited.scope != overall {
		t.Errorf("%+v", limited)
	}
}

func TestWhatAPersonSees(t *testing.T) {
	const wrong, later = "There were too many wrong invite links or PINs. Please try again in ", ". A valid invite will work then."
	for want, err := range map[string]*LimitedError{
		wrong + "10 minutes" + later: {Wait: 9*time.Minute + time.Second, scope: byCaller},
		wrong + "a minute" + later:   {Wait: 30 * time.Second, scope: byCode},
		"We can not open invites right now. Please try again in a moment" + later: {Wait: busyWait, scope: byCaller},
		"We can not open invites right now. Please try again in a minute" + later: {Wait: time.Minute, scope: overall},
	} {
		if err.Error() != want || !errors.Is(err, facade.ErrForbidden) {
			t.Errorf("%q, want %q", err, want)
		}
	}
	w := httptest.NewRecorder()
	if Refuse(w, errors.New("another")) || Refuse(w, nil) || w.Body.Len() != 0 {
		t.Error("another error was answered")
	}
	if !Refuse(w, fmt.Errorf("wrapped: %w", &LimitedError{Wait: 90*time.Second + 1, scope: byCaller})) {
		t.Error("not answered")
	}
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "91" ||
		!strings.Contains(w.Body.String(), `"type":"too_many_tries"`) || !strings.Contains(w.Body.String(), "in 2 minutes") {
		t.Errorf("%d %v %s", w.Code, w.Header(), w.Body)
	}
}

// People who are not signed in share an address, so they get more tries.
func TestANetworkWaitsAfterThirtyWrongCodes(t *testing.T) {
	t.Cleanup(func() { SetClientAddress(nil) })
	SetClientAddress(func(r *http.Request) string { return r.Header.Get("Address") })
	visitor := func(address string) context.Context {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("Address", address)
		return WithVisitor(context.Background(), r)
	}
	l, _ := newLimiter()
	for i := range WrongPerNetwork {
		tryCode(t, l, visitor("203.0.113.7"), i, "", NoSuchCode)
	}
	if limited := refused(t, l, visitor("203.0.113.7"), "right", "", CallerWindow); limited.scope != byNetwork {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, visitor("203.0.113.8"), "right", "", Right)
	tryCode(t, l, user("ann"), "right", "", Right)
}

// Wrong PINs stop further PINs and not the preview, which asks for none.
func TestAPreviewWorksAfterTenWrongPINs(t *testing.T) {
	l, _ := newLimiter()
	for i := range 2 * WrongPINs {
		tryCode(t, l, user(i), "invite", "", WrongPIN) // no PIN is no guess
	}
	for i := range WrongPINs {
		tryCode(t, l, user(i), "invite", fmt.Sprint(i), WrongPIN)
	}
	if limited := refused(t, l, user("guest"), "invite", "1234", PINWindow); limited.scope != byCode {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, user("guest"), "invite", "", Right)
}

func TestManyPeopleOpenOneLinkAtTheSameMoment(t *testing.T) {
	l, _ := newLimiter()
	for _, code := range []string{"right", "dead"} {
		var open []*Try
		for i := range 2 * WrongOverall {
			try, err := l.Begin(user(i%2), code, "1234")
			if err != nil {
				t.Fatalf("%s, %d: %v", code, i, err)
			}
			open = append(open, try)
		}
		for _, try := range open {
			try.End(map[string]Outcome{"right": Right, "dead": NoSuchCode}[code])
		}
	}
	// The same dead link again needs no place, also when all are used.
	for i := range WrongPerCaller - 1 {
		tryCode(t, l, user(0), i, "", NoSuchCode)
	}
	tryCode(t, l, user(0), "dead", "1234", NoSuchCode)
	if limited := refused(t, l, user(0), "right", "", CallerWindow); limited.scope != byCaller {
		t.Errorf("%+v", limited)
	}
}

func TestLongIDsWorkWhileEverybodyWaits(t *testing.T) {
	l, _ := newLimiter()
	for i := range WrongOverall {
		tryCode(t, l, user(i), i, "", NoSuchCode)
	}
	if limited := refused(t, l, user("ann"), "right", "", OverallWindow); limited.scope != overall {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, user("ann"), "mi_"+strings.Repeat("a", 32), "pin", Right)
}

// A dead link that the whole world opens takes a bounded place.
func TestCallersAreBounded(t *testing.T) {
	l, c := newLimiter()
	for i := range maxCallers + 50 {
		tryCode(t, l, user(i), "dead", "", NoSuchCode)
	}
	if l.callers != maxCallers || len(l.counts) != maxCallers+1 {
		t.Fatalf("%d callers, %d windows", l.callers, len(l.counts))
	}
	// Who came later has only the limit for everybody.
	for i := range WrongOverall - 1 {
		tryCode(t, l, user("late"), i, "", NoSuchCode)
	}
	if limited := refused(t, l, user("late"), "right", "", OverallWindow); limited.scope != overall {
		t.Errorf("%+v", limited)
	}
	c.advance(CallerWindow)
	tryCode(t, l, user("late"), "wrong", "", NoSuchCode)
	if l.callers != 1 || len(l.counts) != 2 {
		t.Errorf("%d callers, %d windows are left", l.callers, len(l.counts))
	}
	// A window that is over and not yet forgotten makes room for the next one.
	c.advance(CallerWindow)
	l.swept = c.now()
	tryCode(t, l, user("late"), "wrong", "", NoSuchCode)
	if l.callers != 1 {
		t.Errorf("%d callers", l.callers)
	}
}

// Each window that fills has one line in the log, whoever is refused after that.
func TestTheLogNamesEveryFullLimitOnce(t *testing.T) {
	l, c := newLimiter()
	var lines []scope
	l.full = func(ctx context.Context, reached scope) {
		if ctx == nil {
			t.Error("no context")
		}
		lines = append(lines, reached)
		logFull(ctx, reached)
	}
	// Ann waits longer than everybody, and nobody else comes after that.
	for i := range WrongOverall {
		tryCode(t, l, user(map[bool]string{true: "ann", false: fmt.Sprint(i)}[i < WrongPerCaller]), i, "", NoSuchCode)
	}
	if limited := refused(t, l, user("ann"), "right", "", CallerWindow); limited.scope != byCaller {
		t.Errorf("%+v", limited)
	}
	tryCode(t, l, user("ann"), 0, "", NoSuchCode) // the same dead link
	c.advance(OverallWindow)
	for i := range WrongPINs {
		tryCode(t, l, user(i), "invite", fmt.Sprint(i), WrongPIN)
	}
	if want := []scope{byCaller, overall, byCode}; !slices.Equal(lines, want) {
		t.Errorf("%v, want %v", lines, want)
	}
}

// A lookup that tells nothing neither waits for other people nor makes them wait.
func TestALookupOfTheCallerOnly(t *testing.T) {
	l, _ := newLimiter()
	begin := func(name string, code any) error {
		try, err := l.BeginOfCaller(user(name), fmt.Sprint(code))
		try.End(NoSuchCode)
		return err
	}
	for i := range WrongOverall {
		tryCode(t, l, user(i), i, "", NoSuchCode)
	}
	for i := range WrongPerCaller {
		if err := begin("ann", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := begin("ann", "right"); err == nil {
		t.Error("no limit")
	}
	if err := begin("ann", "mi_"+strings.Repeat("a", 32)); err != nil {
		t.Error(err)
	}
	if err := begin("bob", "right"); err != nil {
		t.Error(err)
	}
}
