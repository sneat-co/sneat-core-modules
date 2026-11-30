package channels4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

func TestEmailSender_Channel(t *testing.T) {
	if NewEmailSender("").Channel() != const4notificator.ChannelEmail {
		t.Fatal("wrong channel")
	}
}

func TestEmailSender_QueuesEmail(t *testing.T) {
	var got *models4auth.EmailData
	s := &EmailSender{
		From: "sender@sneat.app",
		queueEmail: func(_ context.Context, e *models4auth.EmailData) (string, error) {
			got = e
			return "generated-id", nil
		},
	}
	addr := RecipientAddress{Channel: const4notificator.ChannelEmail, Address: "to@example.com"}
	msg := RenderedMessage{Subject: "Subj", Text: "text body", HTML: "<p>html</p>"}
	receipt, err := s.Send(context.Background(), addr, msg)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got == nil || got.To != "to@example.com" || got.From != "sender@sneat.app" ||
		got.Subject != "Subj" || got.BodyText != "text body" || got.BodyHtml != "<p>html</p>" {
		t.Fatalf("unexpected EmailData: %+v", got)
	}
	if receipt.MessageID != "email:generated-id" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
}

func TestEmailSender_DefaultFromAndSubjectFallback(t *testing.T) {
	var got *models4auth.EmailData
	s := &EmailSender{
		queueEmail: func(_ context.Context, e *models4auth.EmailData) (string, error) {
			got = e
			return "generated-id", nil
		},
	}
	// No Subject → falls back to Text (EmailData.Validate requires a subject).
	_, err := s.Send(context.Background(),
		RecipientAddress{Address: "to@example.com"},
		RenderedMessage{Text: "only text"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if got.From != DefaultEmailFrom {
		t.Fatalf("expected default From, got %q", got.From)
	}
	if got.Subject != "only text" {
		t.Fatalf("expected subject fallback to text, got %q", got.Subject)
	}
}

func TestEmailSender_EmptyAddressIsPermanent(t *testing.T) {
	s := &EmailSender{queueEmail: func(_ context.Context, _ *models4auth.EmailData) (string, error) {
		t.Fatal("queueEmail must not be called for an empty address")
		return "", nil
	}}
	_, err := s.Send(context.Background(), RecipientAddress{}, RenderedMessage{Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("expected permanent error for empty address, got %v", err)
	}
}

func TestEmailSender_QueueErrorIsTransient(t *testing.T) {
	queueErr := errors.New("db unavailable")
	s := &EmailSender{queueEmail: func(_ context.Context, _ *models4auth.EmailData) (string, error) {
		return "", queueErr
	}}
	_, err := s.Send(context.Background(),
		RecipientAddress{Address: "to@example.com"},
		RenderedMessage{Subject: "s", Text: "x"})
	if err == nil {
		t.Fatal("expected error")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if !errors.Is(err, queueErr) {
		t.Fatalf("expected wrapped queue err, got %v", err)
	}
	if IsPermanent(err) {
		t.Fatal("queue/DB error should be transient")
	}
}
