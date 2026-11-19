package referral4invitus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
)

// networkAttempts counts any HTTP request or DNS lookup made by the tests.
// The referral mechanism is pure computation over a transaction: the tests
// must not reach any network, and TestMain fails the run if they try.
var networkAttempts atomic.Int32

var errNetworkGuard = errors.New("network access is not allowed in referral4invitus tests")

type guardTransport struct{}

func (guardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	networkAttempts.Add(1)
	return nil, fmt.Errorf("%w: %s", errNetworkGuard, r.URL.Host)
}

func TestMain(m *testing.M) {
	http.DefaultTransport = guardTransport{}
	http.DefaultClient = &http.Client{Transport: guardTransport{}}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		networkAttempts.Add(1)
		return nil, errNetworkGuard
	}}
	code := m.Run()
	if n := networkAttempts.Load(); n > 0 {
		fmt.Fprintf(os.Stderr, "network guard: %d network attempt(s) during tests\n", n)
		code = 1
	}
	os.Exit(code)
}

func TestNetworkGuardIsActive(t *testing.T) {
	before := networkAttempts.Load()
	if _, err := http.Get("http://example.invalid/"); !errors.Is(err, errNetworkGuard) {
		t.Fatalf("the guard did not stop an HTTP request: %v", err)
	}
	networkAttempts.Store(before) // this deliberate attempt is not a test failure
}
