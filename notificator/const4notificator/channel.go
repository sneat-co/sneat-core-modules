package const4notificator

// ChannelID identifies a delivery channel for a notification.
//
// This is part of the notifications-convergence design (§2.1): channels become
// a first-class enum with a pluggable adapter (channels4notificator.ChannelSender)
// behind one interface, so a single notification can be delivered over Telegram,
// email, in-app, etc. Today only Telegram is wired to a real sender; the rest are
// declared so extensions and the fallback-chain engine can reference them.
type ChannelID string

const (
	// ChannelInApp writes/updates a Firestore inbox document (future).
	ChannelInApp ChannelID = "in-app"

	// ChannelEmail delivers via the queued emailing pipeline (Phase 2).
	ChannelEmail ChannelID = "email"

	// ChannelTelegram delivers via a Telegram bot (the one channel wired today).
	ChannelTelegram ChannelID = "telegram"

	// ChannelPush delivers via FCM/web-push (future, no sender yet).
	ChannelPush ChannelID = "push"

	// ChannelSMS delivers via SMS (future, no sender yet).
	ChannelSMS ChannelID = "sms"

	// ChannelWhatsApp delivers via a WhatsApp Business account.
	// The WA sender is wired in channels4notificator/whatsapp_sender.go and
	// activated when TOGETHEREDBOT_WA_TOKEN is set at startup (SYS-TPL-010).
	ChannelWhatsApp ChannelID = "whatsapp"
)
