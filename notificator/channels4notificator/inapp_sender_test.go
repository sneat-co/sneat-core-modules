package channels4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/strongo/validation"
)

// fakeInboxWriter is a test double for InboxWriter — no live Firestore.
type fakeInboxWriter struct {
	got    inbox4notificator.InboxItem
	retID  string
	retErr error
	called bool
}

func (f *fakeInboxWriter) Save(_ context.Context, item inbox4notificator.InboxItem) (string, error) {
	f.called = true
	f.got = item
	if f.retID == "" {
		f.retID = item.DocID()
	}
	return f.retID, f.retErr
}

func inAppAddr() RecipientAddress {
	return RecipientAddress{
		Channel:     const4notificator.ChannelInApp,
		UserID:      "user1",
		Extension:   "debtus",
		SubjectKind: "transfer",
		SubjectID:   "tr1",
		EventID:     "received",
	}
}

func TestInAppSender_Channel(t *testing.T) {
	if NewInAppSender(&fakeInboxWriter{}).Channel() != const4notificator.ChannelInApp {
		t.Fatal("wrong channel")
	}
}

func TestInAppSender_WritesItemAndReturnsDocIDReceipt(t *testing.T) {
	w := &fakeInboxWriter{}
	s := NewInAppSender(w)
	receipt, err := s.Send(context.Background(), inAppAddr(), RenderedMessage{Subject: "Transfer received", Text: "You received $10"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !w.called {
		t.Fatal("writer must be called")
	}
	if w.got.UserID != "user1" || w.got.SpaceID != "" {
		t.Fatalf("wrong scope on item: %+v", w.got)
	}
	if w.got.Title != "Transfer received" || w.got.Body != "You received $10" {
		t.Fatalf("rendered content not mapped: %+v", w.got)
	}
	if w.got.Extension != "debtus" || w.got.EventID != "received" {
		t.Fatalf("source identity not mapped: %+v", w.got)
	}
	if receipt.MessageID != "debtus.transfer.tr1.received" {
		t.Fatalf("expected doc id in receipt, got %+v", receipt)
	}
}

func TestInAppSender_SpaceScopedRoutesToSpace(t *testing.T) {
	w := &fakeInboxWriter{}
	s := NewInAppSender(w)
	addr := inAppAddr()
	addr.UserID = "" // space-scoped: only SpaceID set
	addr.SpaceID = "space1"
	if _, err := s.Send(context.Background(), addr, RenderedMessage{Text: "x"}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if w.got.SpaceID != "space1" || w.got.UserID != "" {
		t.Fatalf("expected space scope on item, got %+v", w.got)
	}
}

// When the resolver carries BOTH the recipient userID and a routing SpaceID (the
// production in-app resolver does), the item must be scoped to the SPACE only
// (design §2.6 shared space inbox) — never both, which would fail InboxItem.Validate.
func TestInAppSender_BothScopesResolveToSpaceOnly(t *testing.T) {
	w := &fakeInboxWriter{}
	s := NewInAppSender(w)
	addr := inAppAddr()
	addr.UserID = "user1"
	addr.SpaceID = "space1"
	if _, err := s.Send(context.Background(), addr, RenderedMessage{Text: "x"}); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if w.got.SpaceID != "space1" || w.got.UserID != "" {
		t.Fatalf("both-scope address must map to space-only item, got %+v", w.got)
	}
}

func TestInAppSender_EmptyScopeIsPermanent(t *testing.T) {
	w := &fakeInboxWriter{}
	s := NewInAppSender(w)
	addr := inAppAddr()
	addr.UserID = ""
	addr.SpaceID = ""
	_, err := s.Send(context.Background(), addr, RenderedMessage{Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("empty scope must be permanent, got %v", err)
	}
	if w.called {
		t.Fatal("writer must not be called for empty scope")
	}
}

func TestInAppSender_EmptyBodyIsPermanent(t *testing.T) {
	w := &fakeInboxWriter{}
	s := NewInAppSender(w)
	_, err := s.Send(context.Background(), inAppAddr(), RenderedMessage{})
	if !IsPermanent(err) {
		t.Fatalf("empty body+subject must be permanent, got %v", err)
	}
	if w.called {
		t.Fatal("writer must not be called with nothing to persist")
	}
}

func TestInAppSender_NilWriterIsTransient(t *testing.T) {
	s := &InAppSender{} // Writer nil = not configured
	_, err := s.Send(context.Background(), inAppAddr(), RenderedMessage{Text: "x"})
	if err == nil {
		t.Fatal("expected error for nil writer")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if IsPermanent(err) {
		t.Fatal("nil-writer (not configured) error must be transient")
	}
}

func TestInAppSender_ValidationErrorIsPermanent(t *testing.T) {
	w := &fakeInboxWriter{retErr: validation.NewErrBadRecordFieldValue("body", "bad")}
	s := NewInAppSender(w)
	_, err := s.Send(context.Background(), inAppAddr(), RenderedMessage{Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("store validation error must be permanent, got %v", err)
	}
}

func TestInAppSender_OtherWriteErrorIsTransient(t *testing.T) {
	writeErr := errors.New("firestore unavailable")
	w := &fakeInboxWriter{retErr: writeErr}
	s := NewInAppSender(w)
	_, err := s.Send(context.Background(), inAppAddr(), RenderedMessage{Text: "x"})
	if err == nil {
		t.Fatal("expected error")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if IsPermanent(err) {
		t.Fatal("a generic write error must be transient (let Cloud Tasks retry)")
	}
	if !errors.Is(err, writeErr) {
		t.Fatalf("expected wrapped write err, got %v", err)
	}
}
