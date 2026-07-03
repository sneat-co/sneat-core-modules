package facade4invitus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

// newTestSmsInviteToSend builds an InviteEntry for a channel="sms" recipient,
// mirroring newTestInviteToSend but with a phone target and a space locale.
func newTestSmsInviteToSend() InviteEntry {
	return NewInviteEntryWithDbo("inv123", &dbo4invitus.InviteDbo{
		Pin: "4242",
		InviteBase: dbo4invitus.InviteBase{
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
				Title:   "Alice",
				Address: "alice@example.com",
			}},
			To: &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
				Channel: "sms",
				Phone:   "+15551234567",
				Title:   "Bob",
			}},
		},
		Space: &dbo4invitus.InviteSpace{Type: "team", Title: "Acme", Locale: "ru-RU"},
	})
}

// TestSendInviteSms_RoutesThroughPort asserts sendInviteSms delegates to the
// injectable SendInviteSms port with an InviteToSend correctly projected from the
// InviteEntry — including the recipient PHONE and the space LOCALE (the seam
// sneat-go overrides to use the converged SMS ChannelSender).
func TestSendInviteSms_RoutesThroughPort(t *testing.T) {
	orig := SendInviteSms
	t.Cleanup(func() { SendInviteSms = orig })

	var got InviteToSend
	SendInviteSms = func(_ context.Context, invite InviteToSend) (string, error) {
		got = invite
		return "sms:99", nil
	}

	messageID, err := sendInviteSms(context.Background(), newTestSmsInviteToSend())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if messageID != "sms:99" {
		t.Errorf("messageID = %q, want sms:99", messageID)
	}
	if got.InviteID != "inv123" {
		t.Errorf("InviteID = %q, want inv123", got.InviteID)
	}
	if got.ToPhone != "+15551234567" {
		t.Errorf("ToPhone = %q, want +15551234567", got.ToPhone)
	}
	if got.Locale != "ru-RU" {
		t.Errorf("Locale = %q, want ru-RU (threaded from the space's preferred locale)", got.Locale)
	}
	if got.Pin != "4242" {
		t.Errorf("Pin = %q, want 4242", got.Pin)
	}
	if got.SpaceType != "team" {
		t.Errorf("SpaceType = %q, want team", got.SpaceType)
	}
}

// TestDefaultSendInviteSms_GracefulNoOp asserts the standalone default port is a
// graceful no-op (no message id, no error) so a missing SMS transport never fails
// invite creation.
func TestDefaultSendInviteSms_GracefulNoOp(t *testing.T) {
	messageID, err := defaultSendInviteSms(context.Background(), InviteToSend{ToPhone: "+15551234567"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if messageID != "" {
		t.Errorf("messageID = %q, want empty (no-op)", messageID)
	}
}

// TestInviteSmsText_LocalizedLeadAndDeepLink asserts the SMS text carries the
// localised lead sentence (per the space locale) plus the join deep-link and PIN.
func TestInviteSmsText_LocalizedLeadAndDeepLink(t *testing.T) {
	ctx := context.Background()

	// en-UK (default) lead.
	en := inviteToSendFromEntry(newTestInviteToSend()) // email fixture, empty locale
	enText := InviteSmsText(ctx, en)
	for _, want := range []string{
		"You are invited by Alice to join Acme",
		"/join/team?id=inv123#pin=4242",
		"PIN: 4242",
	} {
		if !strings.Contains(enText, want) {
			t.Errorf("en SMS text missing %q; got: %s", want, enText)
		}
	}

	// ru-RU lead (threaded from the space's preferred locale via the SMS fixture).
	ru := inviteToSendFromEntry(newTestSmsInviteToSend())
	ruText := InviteSmsText(ctx, ru)
	if !strings.Contains(ruText, "Alice приглашает вас присоединиться к Acme") {
		t.Errorf("ru SMS text missing localised lead; got: %s", ruText)
	}
	if !strings.Contains(ruText, "/join/team?id=inv123#pin=4242") {
		t.Errorf("ru SMS text missing deep-link; got: %s", ruText)
	}
}

// TestInviteToSendFromEntry_ThreadsPhoneAndLocale asserts the projection carries
// the recipient phone and the space's preferred locale onto InviteToSend.
func TestInviteToSendFromEntry_ThreadsPhoneAndLocale(t *testing.T) {
	got := inviteToSendFromEntry(newTestSmsInviteToSend())
	if got.ToPhone != "+15551234567" {
		t.Errorf("ToPhone = %q, want +15551234567", got.ToPhone)
	}
	if got.Locale != "ru-RU" {
		t.Errorf("Locale = %q, want ru-RU", got.Locale)
	}
}

// TestInviteTo_Validate_SmsRequiresPhone asserts a channel="sms" recipient must
// carry a phone number, while an email recipient is unaffected.
func TestInviteTo_Validate_SmsRequiresPhone(t *testing.T) {
	noPhone := &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "sms"}}
	if err := noPhone.Validate(); err == nil {
		t.Error("expected error for sms recipient without phone, got nil")
	}
	withPhone := &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{Channel: "sms", Phone: "+15551234567"}}
	if err := withPhone.Validate(); err != nil {
		t.Errorf("unexpected error for sms recipient with phone: %v", err)
	}
}

// TestSendInviteSms_PortErrorPropagates asserts a port failure propagates to the
// caller rather than being swallowed.
func TestSendInviteSms_PortErrorPropagates(t *testing.T) {
	orig := SendInviteSms
	t.Cleanup(func() { SendInviteSms = orig })
	SendInviteSms = func(context.Context, InviteToSend) (string, error) {
		return "", errors.New("sms transport down")
	}
	if _, err := sendInviteSms(context.Background(), newTestSmsInviteToSend()); err == nil {
		t.Fatal("expected port error to propagate")
	}
}
