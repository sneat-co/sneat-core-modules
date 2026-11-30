package notificator

import (
	"context"

	"github.com/sneat-co/sneat-core-modules/emailing"
	"github.com/sneat-co/sneat-core-modules/notificator/api4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator/twilio4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/delayed4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/strongo/logus"
)

func Extension() extension.Config {
	// Register the default channel adapters (design Phase 1/2). The Telegram
	// send path is bound per-call inside facade4notificator (to keep its
	// existing bot-context/bot-API seams), so only the Email adapter needs to be
	// registered in the global sender registry here. It is inert until an
	// extension actually declares the email channel in its NotificationTypeSpec.
	channels4notificator.RegisterSender(channels4notificator.NewEmailSender(""))

	// Register the in-app inbox adapter (Phase 5c). In-app needs no external
	// credentials — it "delivers" by writing an inbox document to our own
	// Firestore — so it registers UNCONDITIONALLY (unlike SMS). Registration only
	// makes the channel AVAILABLE: the engine still delivers to it solely when an
	// extension lists ChannelInApp in its FallbackChain, so no existing extension's
	// delivery behaviour changes by merely registering this sender (design §2.4:
	// "in-app is always a channel, not a fallback of last resort" — extensions opt
	// in in a follow-up).
	channels4notificator.RegisterSender(channels4notificator.NewInAppSender(inbox4notificator.DefaultWriter{}))

	// Register the SMS adapter (Phase 5a), provider-agnostic with Twilio as the
	// single first provider. It is registered ONLY when Twilio credentials are
	// present in the environment (TWILIO_ACCOUNT_SID / TWILIO_AUTH_TOKEN /
	// TWILIO_FROM_NUMBER). When absent we leave the SMS channel UNREGISTERED, so
	// GetSender(ChannelSMS) returns false and the FallbackChain simply skips SMS —
	// matching the POSTHOG_API_KEY "only when configured" convention. Building the
	// provider never makes a network call, so this cannot block startup.
	if provider, ok := twilio4notificator.ProviderFromEnv(); ok {
		channels4notificator.RegisterSender(channels4notificator.NewSmsSender(provider.FromNumber(), provider))
		logus.Infof(context.Background(), "notificator: SMS channel enabled (Twilio provider configured)")
	} else {
		logus.Infof(context.Background(), "notificator: SMS channel disabled (no TWILIO_ACCOUNT_SID/TWILIO_AUTH_TOKEN/TWILIO_FROM_NUMBER)")
	}

	return extension.NewExtension(const4notificator.ExtensionID,
		extension.RegisterDelays(emailing.InitDelaying),
		extension.RegisterDelays(delayed4notificator.InitDelaying),
		extension.RegisterRoutes(api4notificator.RegisterHttpRoutes),
	)
}
