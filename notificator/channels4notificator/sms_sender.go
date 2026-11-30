package channels4notificator

import (
	"context"
	"fmt"
	"strings"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// SmsProvider is the provider-agnostic SMS transport seam (design §2.1 applied to
// the SMS channel). It abstracts "send one text to one phone number" behind a
// single method so the SMS channel is not bound to any one vendor — Twilio is the
// first (and today only) implementation (see channels4notificator/twilio4notificator),
// but a future Vonage/AWS-SNS/MessageBird provider only has to satisfy this
// interface and nothing in the notificator engine changes.
//
// SendSMS returns the provider-side message id on success. On failure it returns
// a non-nil err plus a permanent flag: permanent==true means "this number will
// never accept this message" (invalid/non-mobile/blacklisted/region-blocked — the
// engine should advance the FallbackChain), permanent==false means a transient
// failure (network / 5xx / rate-limit — let Cloud Tasks retry the same channel).
// The permanent flag is only meaningful when err != nil.
type SmsProvider interface {
	SendSMS(ctx context.Context, from, to, text string) (providerMsgID string, permanent bool, err error)
}

// SmsSender is the SMS channel adapter implementing ChannelSender. It is
// provider-agnostic: it holds the configured From number and delegates the actual
// send to an injected SmsProvider, then maps the provider's (permanent, err)
// signal onto the notificator's permanent-vs-transient classification (design
// §2.4). It performs no vendor-specific logic itself.
type SmsSender struct {
	// From is the sender phone number (E.164), passed to the provider per send.
	From string

	// Provider is the SMS transport. When nil the sender is in a
	// clearly-not-configured state and every Send returns a TRANSIENT
	// "not configured" error (never panics) so the app is never blocked and a
	// later config fix + retry can still deliver.
	Provider SmsProvider
}

// NewSmsSender returns an SmsSender wired to the given provider and From number.
func NewSmsSender(from string, provider SmsProvider) *SmsSender {
	return &SmsSender{From: from, Provider: provider}
}

func (s *SmsSender) Channel() const4notificator.ChannelID { return const4notificator.ChannelSMS }

// Send delivers msg.Text as an SMS to the resolved recipient phone number
// (addr.Address). An empty/blank address is a permanent error (nothing to retry,
// let the engine try a fallback channel). A nil provider yields a transient
// "not configured" error. Otherwise the provider's permanent flag decides
// permanent-vs-transient.
func (s *SmsSender) Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error) {
	to := strings.TrimSpace(addr.Address)
	if to == "" {
		// No number should normally reach here (the resolver skips channels
		// without an address), but guard defensively and treat as permanent so a
		// fallback channel is tried rather than retrying forever.
		return Receipt{}, Permanent(fmt.Errorf("sms recipient address is empty"))
	}
	if s.Provider == nil {
		// Not configured: transient so the notification is not lost — a later
		// deploy that supplies Twilio creds + a Cloud Tasks retry can deliver it.
		return Receipt{}, fmt.Errorf("sms provider is not configured")
	}
	id, permanent, err := s.Provider.SendSMS(ctx, s.From, to, msg.Text)
	if err != nil {
		if permanent {
			return Receipt{}, Permanent(err)
		}
		return Receipt{}, err
	}
	return Receipt{MessageID: id}, nil
}
