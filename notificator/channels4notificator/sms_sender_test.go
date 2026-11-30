package channels4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// fakeSmsProvider is a test double for SmsProvider — no live Twilio calls.
type fakeSmsProvider struct {
	gotFrom, gotTo, gotText string
	retID                   string
	retPermanent            bool
	retErr                  error
	called                  bool
}

func (f *fakeSmsProvider) SendSMS(_ context.Context, from, to, text string) (string, bool, error) {
	f.called = true
	f.gotFrom, f.gotTo, f.gotText = from, to, text
	return f.retID, f.retPermanent, f.retErr
}

func TestSmsSender_Channel(t *testing.T) {
	if NewSmsSender("+1", &fakeSmsProvider{}).Channel() != const4notificator.ChannelSMS {
		t.Fatal("wrong channel")
	}
}

func TestSmsSender_RoutesToProviderAndPropagatesReceipt(t *testing.T) {
	fp := &fakeSmsProvider{retID: "SMxyz"}
	s := NewSmsSender("+15550001111", fp)
	addr := RecipientAddress{Channel: const4notificator.ChannelSMS, Address: "+15559998888"}
	receipt, err := s.Send(context.Background(), addr, RenderedMessage{Text: "hi there"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !fp.called || fp.gotFrom != "+15550001111" || fp.gotTo != "+15559998888" || fp.gotText != "hi there" {
		t.Fatalf("provider got unexpected args: %+v", fp)
	}
	if receipt.MessageID != "SMxyz" {
		t.Fatalf("expected provider msg id in receipt, got %+v", receipt)
	}
}

func TestSmsSender_TrimsAddressWhitespace(t *testing.T) {
	fp := &fakeSmsProvider{retID: "SM1"}
	s := NewSmsSender("+1", fp)
	_, err := s.Send(context.Background(), RecipientAddress{Address: "  +15559998888 "}, RenderedMessage{Text: "x"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if fp.gotTo != "+15559998888" {
		t.Fatalf("expected trimmed address, got %q", fp.gotTo)
	}
}

func TestSmsSender_EmptyAddressIsPermanent(t *testing.T) {
	fp := &fakeSmsProvider{}
	s := NewSmsSender("+1", fp)
	for _, addr := range []string{"", "   "} {
		_, err := s.Send(context.Background(), RecipientAddress{Address: addr}, RenderedMessage{Text: "x"})
		if !IsPermanent(err) {
			t.Fatalf("expected permanent error for address %q, got %v", addr, err)
		}
		if fp.called {
			t.Fatalf("provider must not be called for empty/blank address %q", addr)
		}
	}
}

func TestSmsSender_NilProviderIsTransient(t *testing.T) {
	s := &SmsSender{From: "+1"} // Provider nil = not configured
	_, err := s.Send(context.Background(), RecipientAddress{Address: "+15559998888"}, RenderedMessage{Text: "x"})
	if err == nil {
		t.Fatal("expected error for nil provider")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if IsPermanent(err) {
		t.Fatal("nil-provider (not configured) error must be transient, not permanent")
	}
}

func TestSmsSender_PermanentProviderErrorIsPermanent(t *testing.T) {
	provErr := errors.New("twilio exception 21211: invalid number")
	fp := &fakeSmsProvider{retPermanent: true, retErr: provErr}
	s := NewSmsSender("+1", fp)
	_, err := s.Send(context.Background(), RecipientAddress{Address: "+1555"}, RenderedMessage{Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("expected permanent error, got %v", err)
	}
	if !errors.Is(err, provErr) {
		t.Fatalf("expected wrapped provider err, got %v", err)
	}
}

func TestSmsSender_TransientProviderErrorIsTransient(t *testing.T) {
	provErr := errors.New("connection reset")
	fp := &fakeSmsProvider{retPermanent: false, retErr: provErr}
	s := NewSmsSender("+1", fp)
	_, err := s.Send(context.Background(), RecipientAddress{Address: "+1555"}, RenderedMessage{Text: "x"})
	if err == nil {
		t.Fatal("expected error")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if IsPermanent(err) {
		t.Fatal("provider transient error must not be marked permanent")
	}
	if !errors.Is(err, provErr) {
		t.Fatalf("expected wrapped provider err, got %v", err)
	}
}
