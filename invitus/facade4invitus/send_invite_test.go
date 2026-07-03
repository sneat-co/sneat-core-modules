package facade4invitus

import (
	"context"
	"strings"
	"testing"

	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
)

func newTestInviteToSend() InviteEntry {
	return NewInviteEntryWithDbo("inv123", &dbo4invitus.InviteDbo{
		Pin: "4242",
		InviteBase: dbo4invitus.InviteBase{
			From: dbo4invitus.InviteFrom{InviteContact: dbo4invitus.InviteContact{
				Title:   "Alice",
				Address: "alice@example.com",
			}},
			To: &dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
				Channel: "email",
				Address: "bob@example.com",
				Title:   "Bob",
			}},
		},
		Space: &dbo4invitus.InviteSpace{Type: "team", Title: "Acme"},
	})
}

// TestSendInviteEmail_RoutesThroughPort asserts sendInviteEmail delegates to the
// injectable SendInviteEmail port with an InviteToSend correctly projected from
// the InviteEntry (the seam sneat-go overrides to use the converged EmailSender).
func TestSendInviteEmail_RoutesThroughPort(t *testing.T) {
	orig := SendInviteEmail
	t.Cleanup(func() { SendInviteEmail = orig })

	var got InviteToSend
	SendInviteEmail = func(_ context.Context, invite InviteToSend) (string, error) {
		got = invite
		return "queued:99", nil
	}

	messageID, err := sendInviteEmail(context.Background(), newTestInviteToSend())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if messageID != "queued:99" {
		t.Errorf("messageID = %q, want %q", messageID, "queued:99")
	}
	if got.InviteID != "inv123" {
		t.Errorf("InviteID = %q, want inv123", got.InviteID)
	}
	if got.ToAddress != "bob@example.com" {
		t.Errorf("ToAddress = %q, want bob@example.com", got.ToAddress)
	}
	if got.FromTitle != "Alice" {
		t.Errorf("FromTitle = %q, want Alice", got.FromTitle)
	}
	if got.FromAddress != "alice@example.com" {
		t.Errorf("FromAddress = %q, want alice@example.com", got.FromAddress)
	}
	if got.SpaceTitle != "Acme" {
		t.Errorf("SpaceTitle = %q, want Acme", got.SpaceTitle)
	}
	if got.SpaceType != "team" {
		t.Errorf("SpaceType = %q, want team", got.SpaceType)
	}
	if got.Pin != "4242" {
		t.Errorf("Pin = %q, want 4242", got.Pin)
	}
}

// TestRenderInviteEmail_Content asserts the shared renderer (used by BOTH the
// legacy default sender and the converged sneat-go adopter) produces the invite
// join link, PIN and space title, so content never diverges between paths.
func TestRenderInviteEmail_Content(t *testing.T) {
	ctx := context.Background()
	invite := inviteToSendFromEntry(newTestInviteToSend())
	html, err := RenderInviteEmail(ctx, invite)
	if err != nil {
		t.Fatalf("RenderInviteEmail error: %v", err)
	}
	for _, want := range []string{
		"/join/team?id=inv123#pin=4242",
		"4242",
		"Acme",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("rendered HTML missing %q; got:\n%s", want, html)
		}
	}

	// Empty Locale falls back to en-UK, preserving the prior English copy.
	subject := InviteEmailSubject(ctx, invite)
	if subject != "You are invited by Alice to join Acme" {
		t.Errorf("subject = %q", subject)
	}
}

// TestRenderInviteEmail_Localized asserts the shared renderer localises the invite
// subject + body per the recipient's locale while carrying EVERY dynamic value
// (inviter, space title, PIN, and the /join/{type} link with id + pin) intact.
func TestRenderInviteEmail_Localized(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		locale        string
		wantSubject   string
		wantBodyParts []string
	}{
		{
			locale:      "en-UK",
			wantSubject: "You are invited by Alice to join Acme",
			wantBodyParts: []string{
				"To join <b>Acme</b>",
				"/join/team?id=inv123#pin=4242",
				"<b><code>4242</code></b>",
			},
		},
		{
			locale:      "ru-RU",
			wantSubject: "Alice приглашает вас присоединиться к Acme",
			wantBodyParts: []string{
				"присоединиться к <b>Acme</b>",
				"/join/team?id=inv123#pin=4242",
				"<b><code>4242</code></b>",
			},
		},
		{
			locale:      "fr-FR",
			wantSubject: "Alice vous invite à rejoindre Acme",
			wantBodyParts: []string{
				"rejoindre <b>Acme</b>",
				"/join/team?id=inv123#pin=4242",
				"<b><code>4242</code></b>",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.locale, func(t *testing.T) {
			invite := inviteToSendFromEntry(newTestInviteToSend())
			invite.Locale = tc.locale

			if subject := InviteEmailSubject(ctx, invite); subject != tc.wantSubject {
				t.Errorf("subject = %q, want %q", subject, tc.wantSubject)
			}

			html, err := RenderInviteEmail(ctx, invite)
			if err != nil {
				t.Fatalf("RenderInviteEmail error: %v", err)
			}
			for _, want := range tc.wantBodyParts {
				if !strings.Contains(html, want) {
					t.Errorf("[%s] rendered HTML missing %q; got:\n%s", tc.locale, want, html)
				}
			}
		})
	}
}
