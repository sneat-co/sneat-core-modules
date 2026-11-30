package twilio4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-go-core/twiliosms"
	"github.com/strongo/gotwilio"
)

// fakeTwilioClient records calls and returns scripted results — no live calls.
type fakeTwilioClient struct {
	calls   []string // "to" of each call, to assert the +8→+7 retry
	resp    []*gotwilio.SmsResponse
	exc     []*gotwilio.Exception
	err     []error
	callIdx int
}

func (f *fakeTwilioClient) SendSMS(_, to, _, _, _ string) (*gotwilio.SmsResponse, *gotwilio.Exception, error) {
	f.calls = append(f.calls, to)
	i := f.callIdx
	f.callIdx++
	var (
		r *gotwilio.SmsResponse
		e *gotwilio.Exception
		x error
	)
	if i < len(f.resp) {
		r = f.resp[i]
	}
	if i < len(f.exc) {
		e = f.exc[i]
	}
	if i < len(f.err) {
		x = f.err[i]
	}
	return r, e, x
}

func newTestProvider(fc *fakeTwilioClient) *Provider {
	p := NewProvider(Config{AccountSID: "AC", AuthToken: "tok", FromNumber: "+15550000000"})
	p.newClient = func() twiliosms.Client { return fc }
	return p
}

func TestProvider_SendSMS_Success(t *testing.T) {
	fc := &fakeTwilioClient{resp: []*gotwilio.SmsResponse{{Sid: "SMok"}}}
	id, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1from", "+15551234567", "hello")
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if permanent {
		t.Fatal("success must not be permanent")
	}
	if id != "SMok" {
		t.Fatalf("expected provider msg id SMok, got %q", id)
	}
}

func TestProvider_SendSMS_TransportErrorIsTransient(t *testing.T) {
	netErr := errors.New("dial tcp: timeout")
	fc := &fakeTwilioClient{err: []error{netErr}}
	_, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1", "+1555", "x")
	if err == nil {
		t.Fatal("expected error")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if permanent {
		t.Fatal("transport/network error must be transient")
	}
}

// Table-test the permanent-vs-transient classification of Twilio error codes.
func TestProvider_SendSMS_ExceptionClassification(t *testing.T) {
	cases := []struct {
		name      string
		code      int
		status    int
		permanent bool
	}{
		{"invalid number 21211", 21211, 400, true},
		{"not mobile 21614", 21614, 400, true},
		{"unreachable from-number 21612", 21612, 400, true},
		{"region not enabled 21408", 21408, 400, true},
		{"blacklisted 21610", 21610, 400, true},
		{"generic 4xx client error", 20001, 400, true},
		{"auth-ish 401", 20003, 401, true},
		{"rate limit 429 is transient", 20429, 429, false},
		{"server 5xx is transient", 20500, 500, false},
		{"unknown low code no status is transient", 12345, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fc := &fakeTwilioClient{exc: []*gotwilio.Exception{{Code: c.code, Status: c.status, Message: c.name}}}
			_, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1", "+15551234567", "x")
			if err == nil {
				t.Fatal("expected error for an exception result")
				return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
			}
			if permanent != c.permanent {
				t.Fatalf("code %d status %d: permanent=%v want %v", c.code, c.status, permanent, c.permanent)
			}
		})
	}
}

func TestProvider_SendSMS_Plus8ToPlus7Fixup(t *testing.T) {
	// First call: invalid-number 21211 for a 12-char +8 number; retry with +7 succeeds.
	fc := &fakeTwilioClient{
		exc:  []*gotwilio.Exception{{Code: 21211, Status: 400}, nil},
		resp: []*gotwilio.SmsResponse{nil, {Sid: "SMretry"}},
	}
	id, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1", "+89161234567", "x")
	if err != nil {
		t.Fatalf("unexpected err after fixup: %v", err)
	}
	if permanent {
		t.Fatal("successful retry must not be permanent")
	}
	if id != "SMretry" {
		t.Fatalf("expected retry msg id, got %q", id)
	}
	if len(fc.calls) != 2 || fc.calls[0] != "+89161234567" || fc.calls[1] != "+79161234567" {
		t.Fatalf("expected +8→+7 retry, got calls=%v", fc.calls)
	}
}

func TestProvider_SendSMS_Plus8FixupNotAppliedToWrongLength(t *testing.T) {
	// A +8 number that is NOT 12 chars must NOT be retried; 21211 stays permanent.
	fc := &fakeTwilioClient{exc: []*gotwilio.Exception{{Code: 21211, Status: 400}}}
	_, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1", "+8555", "x")
	if err == nil || !permanent {
		t.Fatalf("expected permanent error, got permanent=%v err=%v", permanent, err)
	}
	if len(fc.calls) != 1 {
		t.Fatalf("expected no retry, got calls=%v", fc.calls)
	}
}

func TestProviderFromEnv(t *testing.T) {
	t.Run("absent creds -> not ok", func(t *testing.T) {
		t.Setenv(EnvAccountSID, "")
		t.Setenv(EnvAuthToken, "")
		t.Setenv(EnvFromNumber, "")
		if p, ok := ProviderFromEnv(); ok || p != nil {
			t.Fatalf("expected not-ok with absent creds, got ok=%v p=%v", ok, p)
		}
	})
	t.Run("partial creds -> not ok", func(t *testing.T) {
		t.Setenv(EnvAccountSID, "AC")
		t.Setenv(EnvAuthToken, "")
		t.Setenv(EnvFromNumber, "+1")
		if _, ok := ProviderFromEnv(); ok {
			t.Fatal("expected not-ok with missing auth token")
		}
	})
	t.Run("full creds -> ok", func(t *testing.T) {
		t.Setenv(EnvAccountSID, "AC")
		t.Setenv(EnvAuthToken, "tok")
		t.Setenv(EnvFromNumber, "+15550000000")
		p, ok := ProviderFromEnv()
		if !ok || p == nil {
			t.Fatal("expected ok provider with full creds")
		}
		if p.FromNumber() != "+15550000000" {
			t.Fatalf("unexpected from number: %q", p.FromNumber())
		}
	})
}

func TestProvider_DefaultNewClient(t *testing.T) {
	p := NewProvider(Config{AccountSID: "AC", AuthToken: "tok", FromNumber: "+15550000000"})
	if client := p.newClient(); client == nil {
		t.Fatal("expected non-nil default client")
	}
}

func TestProvider_SendSMS_NilResponse(t *testing.T) {
	fc := &fakeTwilioClient{}
	_, permanent, err := newTestProvider(fc).SendSMS(context.Background(), "+1", "+15551234567", "x")
	if err == nil {
		t.Fatal("expected error when twilio returns neither response nor exception")
	}
	if permanent {
		t.Fatal("nil response error should be transient")
	}
}
