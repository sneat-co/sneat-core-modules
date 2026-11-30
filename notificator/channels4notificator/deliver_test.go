package channels4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// mockSender is a test double ChannelSender.
type mockSender struct {
	ch      const4notificator.ChannelID
	receipt Receipt
	err     error
	calls   int
}

func (m *mockSender) Channel() const4notificator.ChannelID { return m.ch }
func (m *mockSender) Send(_ context.Context, _ RecipientAddress, _ RenderedMessage) (Receipt, error) {
	m.calls++
	return m.receipt, m.err
}

func resolveAll(ch const4notificator.ChannelID) (RecipientAddress, bool, error) {
	return RecipientAddress{Channel: ch, Address: "addr"}, true, nil
}

func renderAll(ch const4notificator.ChannelID, _ RecipientAddress) (RenderedMessage, error) {
	return RenderedMessage{Text: "hi " + string(ch)}, nil
}

func TestDeliver_FirstChannelSucceeds(t *testing.T) {
	tg := &mockSender{ch: const4notificator.ChannelTelegram, receipt: Receipt{MessageID: "42"}}
	em := &mockSender{ch: const4notificator.ChannelEmail}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		switch ch {
		case const4notificator.ChannelTelegram:
			return tg, true
		case const4notificator.ChannelEmail:
			return em, true
		}
		return nil, false
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	outcomes, delivered, err := Deliver(context.Background(), chain, resolveAll, renderAll, getSender)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !delivered {
		t.Fatal("expected delivered=true")
	}
	if tg.calls != 1 || em.calls != 0 {
		t.Fatalf("expected only telegram called; tg=%d em=%d", tg.calls, em.calls)
	}
	if len(outcomes) != 1 || outcomes[0].Channel != const4notificator.ChannelTelegram || outcomes[0].Receipt.MessageID != "42" {
		t.Fatalf("unexpected outcomes: %+v", outcomes)
	}
}

// TestDeliver_RegisteredButUnlistedChannelIsNeverInvoked pins the additive
// guarantee for Phase 5c: registering the in-app sender (so GetSender returns it)
// must NOT change delivery for an extension whose chain does not list in-app. The
// engine iterates the chain only, so an unlisted-but-registered channel is never
// resolved, rendered, or sent.
func TestDeliver_RegisteredButUnlistedChannelIsNeverInvoked(t *testing.T) {
	tg := &mockSender{ch: const4notificator.ChannelTelegram, receipt: Receipt{MessageID: "42"}}
	inApp := &mockSender{ch: const4notificator.ChannelInApp, receipt: Receipt{MessageID: "inbox:1"}}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		switch ch {
		case const4notificator.ChannelTelegram:
			return tg, true
		case const4notificator.ChannelInApp:
			return inApp, true // registered/available, but NOT in the chain below
		}
		return nil, false
	}
	// Existing extension behaviour: Telegram-only chain (as today's togethered).
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram}
	_, delivered, err := Deliver(context.Background(), chain, resolveAll, renderAll, getSender)
	if err != nil || !delivered {
		t.Fatalf("expected unchanged telegram delivery: delivered=%v err=%v", delivered, err)
	}
	if tg.calls != 1 {
		t.Fatalf("telegram should still be called once, got %d", tg.calls)
	}
	if inApp.calls != 0 {
		t.Fatalf("registered-but-unlisted in-app channel must never be invoked, got %d calls", inApp.calls)
	}
}

func TestDeliver_PermanentErrorAdvancesFallback(t *testing.T) {
	permErr := Permanent(errors.New("bot was blocked"))
	tg := &mockSender{ch: const4notificator.ChannelTelegram, err: permErr}
	em := &mockSender{ch: const4notificator.ChannelEmail, receipt: Receipt{MessageID: "email:7"}}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		if ch == const4notificator.ChannelTelegram {
			return tg, true
		}
		return em, true
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	outcomes, delivered, err := Deliver(context.Background(), chain, resolveAll, renderAll, getSender)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !delivered {
		t.Fatal("expected delivered=true via fallback")
	}
	if tg.calls != 1 || em.calls != 1 {
		t.Fatalf("expected both called; tg=%d em=%d", tg.calls, em.calls)
	}
	if len(outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %+v", outcomes)
	}
	if !outcomes[0].Permanent || outcomes[0].Err == nil {
		t.Fatalf("expected first outcome permanent error, got %+v", outcomes[0])
	}
	if outcomes[1].Receipt.MessageID != "email:7" {
		t.Fatalf("expected email receipt, got %+v", outcomes[1])
	}
}

func TestDeliver_TransientErrorStopsForRetry(t *testing.T) {
	transient := errors.New("network timeout")
	tg := &mockSender{ch: const4notificator.ChannelTelegram, err: transient}
	em := &mockSender{ch: const4notificator.ChannelEmail, receipt: Receipt{MessageID: "email:7"}}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		if ch == const4notificator.ChannelTelegram {
			return tg, true
		}
		return em, true
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	outcomes, delivered, err := Deliver(context.Background(), chain, resolveAll, renderAll, getSender)
	if !errors.Is(err, transient) {
		t.Fatalf("expected transient err returned, got %v", err)
	}
	if delivered {
		t.Fatal("expected delivered=false")
	}
	// Fallback must NOT advance on a transient error — Cloud Tasks retries.
	if em.calls != 0 {
		t.Fatalf("expected email NOT called on transient error; em=%d", em.calls)
	}
	if len(outcomes) != 1 || outcomes[0].Permanent {
		t.Fatalf("unexpected outcomes: %+v", outcomes)
	}
}

func TestDeliver_SkipsChannelWithNoAddress(t *testing.T) {
	em := &mockSender{ch: const4notificator.ChannelEmail, receipt: Receipt{MessageID: "email:7"}}
	resolve := func(ch const4notificator.ChannelID) (RecipientAddress, bool, error) {
		if ch == const4notificator.ChannelTelegram {
			return RecipientAddress{}, false, nil // no telegram address
		}
		return RecipientAddress{Channel: ch, Address: "a@b.c"}, true, nil
	}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		if ch == const4notificator.ChannelEmail {
			return em, true
		}
		return nil, false
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	outcomes, delivered, err := Deliver(context.Background(), chain, resolve, renderAll, getSender)
	if err != nil || !delivered {
		t.Fatalf("expected delivered via email, got delivered=%v err=%v", delivered, err)
	}
	if len(outcomes) != 2 || !outcomes[0].Skipped {
		t.Fatalf("expected first channel skipped, got %+v", outcomes)
	}
}

func TestDeliver_ResolveErrorIsHardFailure(t *testing.T) {
	hardErr := errors.New("malformed account")
	resolve := func(_ const4notificator.ChannelID) (RecipientAddress, bool, error) {
		return RecipientAddress{}, false, hardErr
	}
	getSender := func(_ const4notificator.ChannelID) (ChannelSender, bool) { return nil, false }
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram}
	_, delivered, err := Deliver(context.Background(), chain, resolve, renderAll, getSender)
	if !errors.Is(err, hardErr) || delivered {
		t.Fatalf("expected hard failure, got delivered=%v err=%v", delivered, err)
	}
}

func TestDeliver_RenderErrorIsHardFailure(t *testing.T) {
	renderErr := errors.New("no renderer")
	render := func(_ const4notificator.ChannelID, _ RecipientAddress) (RenderedMessage, error) {
		return RenderedMessage{}, renderErr
	}
	getSender := func(_ const4notificator.ChannelID) (ChannelSender, bool) { return nil, false }
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram}
	_, delivered, err := Deliver(context.Background(), chain, resolveAll, render, getSender)
	if !errors.Is(err, renderErr) || delivered {
		t.Fatalf("expected hard failure, got delivered=%v err=%v", delivered, err)
	}
}

func TestDeliver_NoSenderTreatedAsPermanent(t *testing.T) {
	em := &mockSender{ch: const4notificator.ChannelEmail, receipt: Receipt{MessageID: "email:7"}}
	getSender := func(ch const4notificator.ChannelID) (ChannelSender, bool) {
		if ch == const4notificator.ChannelEmail {
			return em, true
		}
		return nil, false // telegram has no sender
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	outcomes, delivered, err := Deliver(context.Background(), chain, resolveAll, renderAll, getSender)
	if err != nil || !delivered {
		t.Fatalf("expected delivery via email fallback, got delivered=%v err=%v", delivered, err)
	}
	if len(outcomes) != 2 || !outcomes[0].Permanent {
		t.Fatalf("expected missing sender treated as permanent, got %+v", outcomes)
	}
}

func TestPermanentClassification(t *testing.T) {
	if IsPermanent(nil) {
		t.Fatal("nil should not be permanent")
	}
	if Permanent(nil) != nil {
		t.Fatal("Permanent(nil) should be nil")
	}
	base := errors.New("boom")
	if IsPermanent(base) {
		t.Fatal("plain error should not be permanent")
	}
	p := Permanent(base)
	if !IsPermanent(p) {
		t.Fatal("wrapped error should be permanent")
	}
	if !errors.Is(p, base) {
		t.Fatal("Permanent should preserve Is() to the wrapped error")
	}
}
