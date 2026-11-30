// Package channels4notificator introduces the channel abstraction from the
// notifications-convergence design (§2.1): a ChannelSender interface plus the
// value types (RecipientAddress, RenderedMessage, Receipt) that let the
// notificator engine deliver one rendered notification over any channel
// (Telegram today; email in Phase 2; in-app/push/SMS later) without the engine
// knowing channel specifics.
//
// It also owns the permanent-vs-transient error classification (design §2.4):
// a PERMANENT per-channel error advances the FallbackChain, while a TRANSIENT
// error is left for Cloud Tasks task-level retry to handle.
package channels4notificator

import (
	"context"
	"errors"

	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// RecipientAddress is a resolved, channel-specific destination for one recipient.
//
// The resolver (see facade4notificator) fills the fields relevant to the channel:
// Telegram uses BotID+ChatID (the bot is the recipient's OWN linked bot, never a
// constant — design §2.3); email/SMS use Address; Locale drives i18n rendering.
type RecipientAddress struct {
	Channel const4notificator.ChannelID

	// Telegram
	BotID  string
	ChatID int64

	// Email / SMS
	Address string

	// In-app inbox (design §2.4/§2.6). The in-app channel writes an inbox
	// document rather than sending to an external transport, so its "address" is
	// the recipient scope plus the source notification identity:
	//   - UserID: the recipient user (user-level path /users/{userID}/notifications).
	//   - SpaceID: when set, routes to the space path /spaces/{spaceID}/notifications
	//     instead — exactly one of UserID/SpaceID is meaningful for in-app.
	//   - Extension/SubjectKind/SubjectID/EventID: the dedup identity used as the
	//     inbox doc id, so a re-delivery updates the same item.
	// These fields are unused by the Telegram/email/SMS channels.
	UserID      string
	SpaceID     string
	Extension   string
	SubjectKind string
	SubjectID   string
	EventID     string

	// WhatsApp. WhatsAppChatID is the wa_id (E.164 phone number) of the recipient,
	// as written to userus.UserDbo.Accounts at ENT-010.
	// TODO(wa-channel): wired once ENT-010 writes wa_id to userus on first WA message.
	WhatsAppChatID string

	// Shared
	Locale string
}

// RenderedMessage is a channel-agnostic, already-rendered message. A given
// channel reads only the fields it needs (Telegram: Text/TelegramMessage; email:
// Subject/Text/HTML).
type RenderedMessage struct {
	// Text is the plain/HTML text body used by Telegram, in-app and SMS, and the
	// text part of an email.
	Text string

	// Subject is the email subject (unused by other channels).
	Subject string

	// HTML is the email HTML body (unused by other channels).
	HTML string

	// DisableWebPagePreview mirrors the existing Telegram behaviour.
	DisableWebPagePreview bool

	// TelegramMessage, when set, carries the fully-built bot message (keyboard,
	// parse mode, etc.) so the Telegram adapter can send it verbatim. This keeps
	// zero behaviour change for the existing togethered path, whose renderer
	// already produces a botmsg.MessageFromBot.
	TelegramMessage *botmsg.MessageFromBot

	// WhatsAppTemplate, when set, carries the pre-built template send config for
	// out-of-window WA delivery (SYS-TPL-020). The WA sender uses this when the
	// recipient's 24h window is closed. Non-nil implies ChannelWhatsApp.
	// TODO(wa-channel): populated by the WA renderer once the botplan WA renderer
	// is wired through the notificator's render path.
	WhatsAppTemplate *waTemplateConfig
}

// waTemplateConfig carries the minimal fields the WhatsAppSender needs to build
// a wabotapi.SendTemplateConfig. It is defined here (not in wabotapi) so the
// channel_sender value types remain independent of the WA API client package,
// matching the pattern used by TelegramMessage (botmsg.MessageFromBot).
type waTemplateConfig struct {
	// TemplateName is the approved template name, e.g. "togd_intent_notice".
	TemplateName string
	// LanguageCode is the locale, e.g. "en".
	LanguageCode string
	// BodyParams are the body component placeholder values, in declaration order.
	BodyParams []string
	// QuickReplyLabels are the pre-approved button labels.
	QuickReplyLabels []string
	// URLButtonSuffix is the variable part appended to the URL button's base URL
	// (the base is fixed at approval time; the suffix is the one dynamic variable
	// Meta allows on template URL buttons).
	URLButtonSuffix string
}

// Receipt is a provider-side delivery receipt (e.g. Telegram/SES message ID).
type Receipt struct {
	MessageID string
}

// ChannelSender delivers one already-rendered message to one resolved address.
//
// Send returns a Receipt on success, or an error the engine classifies as
// permanent (advance the fallback chain) vs. transient (let Cloud Tasks retry)
// via IsPermanent. Wrap a permanent error with Permanent(...).
type ChannelSender interface {
	Channel() const4notificator.ChannelID
	Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error)
}

// --- permanent vs transient error classification (design §2.4) ---

type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

// Permanent marks err as a permanent per-channel delivery failure (e.g. chat
// forbidden, bounced address, invalid token) so the engine advances to the next
// channel in the FallbackChain instead of retrying the same channel. Returns nil
// for a nil err.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return &permanentError{err: err}
}

// IsPermanent reports whether err (or anything it wraps) was marked Permanent.
func IsPermanent(err error) bool {
	var pe *permanentError
	return errors.As(err, &pe)
}

// --- sender registry ---

var senders = make(map[const4notificator.ChannelID]ChannelSender)

// RegisterSender registers a ChannelSender for its channel, replacing any
// previously registered sender for that channel. Call at application startup.
func RegisterSender(s ChannelSender) {
	if s == nil {
		panic("channels4notificator.RegisterSender: sender is nil")
	}
	senders[s.Channel()] = s
}

// GetSender returns the registered sender for a channel, if any.
func GetSender(ch const4notificator.ChannelID) (ChannelSender, bool) {
	s, ok := senders[ch]
	return s, ok
}
