package channels4notificator

import (
	"context"
	"fmt"

	wabotapi "github.com/bots-go-framework/bots-api-whatsapp/wabotapi"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// WhatsAppSender is the WhatsApp channel adapter for the notificator.
//
// It delivers a proactive notification message via the WhatsApp Cloud API using
// a pre-approved template (SYS-TPL-020). The Client is injected at construction
// — the sender itself is stateless and safe for concurrent use.
//
// TODO(wa-channel): This is the WA leg of the notificator convergence work.
// The join point with the full channel-selection path is in
// facade4notificator.sendUserNotification — the resolve() switch must be extended
// with a case for ChannelWhatsApp that reads the recipient's linked WA account
// from userus.UserDbo (wa_id, the phone number Meta delivers webhook messages from).
// That account is written at ENT-010 when the user first messages the WA bot.
// Until that join point lands, this sender is registered but unreachable via the
// normal notification fan-out (ChannelWhatsApp is not yet listed in any
// extension's channel chain).
type WhatsAppSender struct {
	// Client is the WhatsApp Cloud API client bound to the sending phone number.
	// It owns the access token and phone-number-id — treat as a secret container.
	Client *wabotapi.Client
}

var _ ChannelSender = (*WhatsAppSender)(nil)

func (s *WhatsAppSender) Channel() const4notificator.ChannelID {
	return const4notificator.ChannelWhatsApp
}

// Send delivers a template-based notification to the recipient's WhatsApp account.
//
// When RenderedMessage.WhatsAppTemplate is set, a template send is performed —
// this is the correct path for out-of-window (>24h) proactive notifications.
// When WhatsAppTemplate is nil a free-form text send is attempted using
// RenderedMessage.Text; this only succeeds while the 24h customer-service window
// is open (the Cloud API rejects free-form sends outside the window with
// ErrCodeReEngagementRequired). The caller or the notificator's SendGate is
// responsible for ensuring the correct path is chosen.
func (s *WhatsAppSender) Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error) {
	if msg.WhatsAppTemplate == nil {
		// Free-form text send: only valid inside the 24h customer-service window.
		if msg.Text == "" {
			return Receipt{}, fmt.Errorf(
				"channels4notificator/WhatsAppSender: both WhatsAppTemplate and Text are empty"+
					" (addr.WhatsAppChatID=%s): %w",
				addr.WhatsAppChatID, ErrWhatsAppTemplateRequired,
			)
		}
		resp, err := s.Client.SendText(ctx, addr.WhatsAppChatID, msg.Text)
		if err != nil {
			return Receipt{}, fmt.Errorf(
				"channels4notificator/WhatsAppSender.Send text to %s: %w",
				addr.WhatsAppChatID, err,
			)
		}
		return Receipt{MessageID: resp.MessageID()}, nil
	}

	// Template send: build the config from the waTemplateConfig and dispatch.
	tmpl := msg.WhatsAppTemplate
	cfg := wabotapi.NewSendTemplate(addr.WhatsAppChatID, tmpl.TemplateName, tmpl.LanguageCode)
	if len(tmpl.BodyParams) > 0 {
		cfg = cfg.WithBodyParams(tmpl.BodyParams...)
	}
	resp, err := s.Client.SendMessage(ctx, cfg)
	if err != nil {
		return Receipt{}, fmt.Errorf(
			"channels4notificator/WhatsAppSender.Send template %q to %s: %w",
			tmpl.TemplateName, addr.WhatsAppChatID, err,
		)
	}
	return Receipt{MessageID: resp.MessageID()}, nil
}

// ErrWhatsAppTemplateRequired is returned when a WA send is attempted without
// a template and without a text body.
var ErrWhatsAppTemplateRequired = fmt.Errorf("WhatsApp template required for out-of-window send")
