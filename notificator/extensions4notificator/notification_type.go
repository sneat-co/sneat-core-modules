package extensions4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/i18n"
	"github.com/strongo/logus"
)

// RenderContext carries everything a NotificationTypeSpec.Render needs to build
// the message for one channel. It bridges the legacy per-extension registration
// (which only had botID/userID/args) and the design's richer render signature
// (channel + translator + structured params, design §2.2/§2.5).
type RenderContext struct {
	Channel    const4notificator.ChannelID
	BotID      string // resolved bot for Telegram (empty for other channels)
	UserID     string
	Args       UserNotificationArgs
	Translator i18n.SingleLocaleTranslator // may be nil for the legacy Telegram path
	Params     map[string]any              // structured render params (nil for legacy AddNotification)
}

// RenderFunc renders a notification's message for a single channel. A registrant
// must cover every channel it lists in DefaultChannels/FallbackChain.
type RenderFunc func(ctx context.Context, rc RenderContext) (channels4notificator.RenderedMessage, error)

// NotificationTypeSpec is the converged registration shape from the design
// (§2.2): the channels a notification type prefers, its fallback order, and a
// single Render function that owns all of that type's per-channel copy.
type NotificationTypeSpec struct {
	// DefaultChannels are the channels to deliver on by default.
	DefaultChannels []const4notificator.ChannelID
	// FallbackChain is tried (in order) when the preferred channel has no
	// address or fails permanently. May overlap DefaultChannels.
	FallbackChain []const4notificator.ChannelID
	// PreferredTelegramBotIDs selects a recipient's linked Telegram account for
	// this extension. The first linked preferred bot wins; without a match the
	// notifier keeps its established most-recently-linked fallback. This keeps
	// extension-specific entry-door policy out of the shared account resolver.
	PreferredTelegramBotIDs []string
	// Render builds the message for a given channel.
	Render RenderFunc
}

// specs is keyed by extension ID. Registration granularity is per-extension
// (matching the existing RegisterCreateMessageFromBot model); the Render func
// switches on rc.Args.SubjType/EventID exactly as the legacy creator did.
var specs = make(map[string]NotificationTypeSpec)

// RegisterNotificationType registers the converged spec for an extension. Called
// at extension-init time (design §2.7 rule 2). Re-registration logs (does not
// panic) to match the legacy RegisterCreateMessageFromBot behaviour.
func RegisterNotificationType(extension coretypes.ExtID, spec NotificationTypeSpec) {
	extID := string(extension)
	if extID == "" {
		panic("parameter `extension` is required and can not be empty string")
	}
	if spec.Render == nil {
		panic("NotificationTypeSpec.Render is required and can not be nil")
	}
	if len(spec.DefaultChannels) == 0 && len(spec.FallbackChain) == 0 {
		panic("NotificationTypeSpec must declare at least one channel")
	}
	if _, ok := specs[extID]; ok {
		logus.Errorf(context.Background(), "NotificationTypeSpec already registered for extension %s", extID)
	}
	specs[extID] = spec
}

// GetNotificationType returns the registered spec for an extension, if any.
func GetNotificationType(extID string) (NotificationTypeSpec, bool) {
	spec, ok := specs[extID]
	return spec, ok
}

// ChannelsFor returns the ordered, de-duplicated delivery chain for an
// extension: its DefaultChannels first, then any FallbackChain channels not
// already present. Extensions with no registered spec default to Telegram-only,
// preserving today's single-channel behaviour.
func ChannelsFor(extID string) []const4notificator.ChannelID {
	spec, ok := specs[extID]
	if !ok {
		return []const4notificator.ChannelID{const4notificator.ChannelTelegram}
	}
	return dedupChannels(spec.DefaultChannels, spec.FallbackChain)
}

func dedupChannels(lists ...[]const4notificator.ChannelID) []const4notificator.ChannelID {
	seen := make(map[const4notificator.ChannelID]bool)
	var out []const4notificator.ChannelID
	for _, list := range lists {
		for _, ch := range list {
			if !seen[ch] {
				seen[ch] = true
				out = append(out, ch)
			}
		}
	}
	return out
}

// Render builds the message for a channel by dispatching to the registered spec.
// For extensions still using only the legacy RegisterCreateMessageFromBot hook
// (which also registers a Telegram-only spec), this renders via that creator, so
// the behaviour is unchanged. Extensions with no registration at all fall back
// to the legacy CreateMessageFromBot for Telegram, which errors if unregistered
// (preserving the previous "no creator registered" behaviour).
func Render(ctx context.Context, ch const4notificator.ChannelID, rc RenderContext) (channels4notificator.RenderedMessage, error) {
	rc.Channel = ch
	if spec, ok := specs[rc.Args.ExtID]; ok {
		return spec.Render(ctx, rc)
	}
	if ch == const4notificator.ChannelTelegram {
		m, err := CreateMessageFromBot(ctx, rc.BotID, rc.UserID, rc.Args)
		if err != nil {
			return channels4notificator.RenderedMessage{}, err
		}
		return channels4notificator.RenderedMessage{Text: m.Text, TelegramMessage: &m}, nil
	}
	return channels4notificator.RenderedMessage{}, fmt.Errorf("no notification type registered for extension %q (channel %q)", rc.Args.ExtID, ch)
}
