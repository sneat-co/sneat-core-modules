package extensions4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-go-core/coretypes"
)

func resetSpecs() { specs = make(map[string]NotificationTypeSpec) }

func TestRegisterNotificationType_AndChannelsFor(t *testing.T) {
	resetSpecs()
	RegisterNotificationType("extA", NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelInApp},
		FallbackChain:   []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail},
		Render: func(_ context.Context, _ RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{}, nil
		},
	})
	got := ChannelsFor("extA")
	want := []const4notificator.ChannelID{
		const4notificator.ChannelTelegram, const4notificator.ChannelInApp, const4notificator.ChannelEmail,
	}
	if len(got) != len(want) {
		t.Fatalf("ChannelsFor len=%d want %d (%v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ChannelsFor[%d]=%s want %s (full: %v)", i, got[i], want[i], got)
		}
	}
}

func TestChannelsFor_UnregisteredDefaultsToTelegram(t *testing.T) {
	resetSpecs()
	got := ChannelsFor("unknown")
	if len(got) != 1 || got[0] != const4notificator.ChannelTelegram {
		t.Fatalf("expected [telegram], got %v", got)
	}
}

func TestRegisterNotificationType_PanicsOnNilRender(t *testing.T) {
	resetSpecs()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic for nil Render")
		}
	}()
	RegisterNotificationType("extB", NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
	})
}

func TestRegisterNotificationType_PanicsOnNoChannels(t *testing.T) {
	resetSpecs()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic for no channels")
		}
	}()
	RegisterNotificationType("extC", NotificationTypeSpec{
		Render: func(_ context.Context, _ RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{}, nil
		},
	})
}

// TestLegacyRegistration_AdapterWrapsToSpec proves RegisterCreateMessageFromBot
// (the only API togethered uses) transparently registers a Telegram-only spec
// whose Render delegates to the legacy creator — zero change required in
// togethered.
func TestLegacyRegistration_AdapterWrapsToSpec(t *testing.T) {
	resetSpecs()
	extensions = make(map[string]messageFromBotCreator)

	const extID = coretypes.ExtID("legacyExt")
	var gotBotID string
	RegisterCreateMessageFromBot(extID, func(_ context.Context, botID, _ string, _ UserNotificationArgs) (botmsg.MessageFromBot, error) {
		gotBotID = botID
		return botmsg.MessageFromBot{TextMessageFromBot: botmsg.TextMessageFromBot{Text: "legacy-text"}}, nil
	})

	// A Telegram-only spec must now exist for the extension.
	chain := ChannelsFor(string(extID))
	if len(chain) != 1 || chain[0] != const4notificator.ChannelTelegram {
		t.Fatalf("expected telegram-only chain, got %v", chain)
	}

	// Render via the converged dispatcher must route to the legacy creator.
	rm, err := Render(context.Background(), const4notificator.ChannelTelegram, RenderContext{
		BotID:  "bot-xyz",
		UserID: "u1",
		Args:   UserNotificationArgs{ExtID: string(extID), SubjType: "t", SubjID: "s", EventID: "e"},
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotBotID != "bot-xyz" {
		t.Fatalf("expected creator called with resolved botID, got %q", gotBotID)
	}
	if rm.Text != "legacy-text" || rm.TelegramMessage == nil || rm.TelegramMessage.Text != "legacy-text" {
		t.Fatalf("unexpected rendered message: %+v", rm)
	}
}

func TestRender_UnregisteredNonTelegramChannelErrors(t *testing.T) {
	resetSpecs()
	extensions = make(map[string]messageFromBotCreator)
	_, err := Render(context.Background(), const4notificator.ChannelEmail, RenderContext{
		Args: UserNotificationArgs{ExtID: "nope", SubjType: "t", SubjID: "s", EventID: "e"},
	})
	if err == nil {
		t.Fatal("expected error for unregistered non-telegram channel")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
}

func TestDeliveriesFieldPath(t *testing.T) {
	args := UserNotificationArgs{ExtID: "e", SubjType: "t", SubjID: "s", EventID: "ev"}
	p := args.DeliveriesFieldPath()
	if len(p) == 0 || p[len(p)-1] != "deliveries" {
		t.Fatalf("unexpected deliveries path: %v", p)
	}
}

func TestRegisterNotificationType_PanicOnEmptyExtension(t *testing.T) {
	resetSpecs()
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on empty extension")
		}
	}()
	RegisterNotificationType("", NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		Render: func(_ context.Context, _ RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{}, nil
		},
	})
}

func TestRegisterNotificationType_DuplicateLogs(t *testing.T) {
	resetSpecs()
	spec := NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		Render: func(_ context.Context, _ RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{}, nil
		},
	}
	RegisterNotificationType("dup", spec)
	RegisterNotificationType("dup", spec)
}

func TestGetNotificationType(t *testing.T) {
	resetSpecs()
	spec := NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		Render: func(_ context.Context, _ RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{}, nil
		},
	}
	RegisterNotificationType("found", spec)
	got, ok := GetNotificationType("found")
	if !ok || got.Render == nil {
		t.Fatal("expected spec to be found")
	}
	_, ok = GetNotificationType("notfound")
	if ok {
		t.Fatal("expected spec to not be found")
	}
}

func TestRender_TelegramFallback(t *testing.T) {
	resetSpecs()
	extensions = make(map[string]messageFromBotCreator)

	// Unregistered creator in extensions -> error
	_, err := Render(context.Background(), const4notificator.ChannelTelegram, RenderContext{
		Args: UserNotificationArgs{ExtID: "unregistered", SubjType: "t", SubjID: "s", EventID: "e"},
	})
	if err == nil {
		t.Fatal("expected error when no creator registered in extensions")
	}

	// Registered creator in extensions -> success
	extensions["unregistered"] = func(ctx context.Context, botID, userID string, args UserNotificationArgs) (botmsg.MessageFromBot, error) {
		return botmsg.MessageFromBot{TextMessageFromBot: botmsg.TextMessageFromBot{Text: "msg-text"}}, nil
	}
	msg, err := Render(context.Background(), const4notificator.ChannelTelegram, RenderContext{
		Args: UserNotificationArgs{ExtID: "unregistered", SubjType: "t", SubjID: "s", EventID: "e"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if msg.Text != "msg-text" {
		t.Fatalf("expected msg-text, got %s", msg.Text)
	}
}

func TestLegacyRegistration_RenderErrors(t *testing.T) {
	resetSpecs()
	extensions = make(map[string]messageFromBotCreator)

	const extID = coretypes.ExtID("legacyExtErr")
	RegisterCreateMessageFromBot(extID, func(_ context.Context, _, _ string, _ UserNotificationArgs) (botmsg.MessageFromBot, error) {
		return botmsg.MessageFromBot{}, errors.New("creator failed")
	})

	spec, ok := GetNotificationType(string(extID))
	if !ok {
		t.Fatal("expected spec")
	}

	// Non-telegram channel error
	_, err := spec.Render(context.Background(), RenderContext{
		Channel: const4notificator.ChannelEmail,
		Args:    UserNotificationArgs{ExtID: string(extID)},
	})
	if err == nil {
		t.Fatal("expected error on non-telegram channel")
	}

	// Creator error
	_, err = spec.Render(context.Background(), RenderContext{
		Channel: const4notificator.ChannelTelegram,
		Args:    UserNotificationArgs{ExtID: string(extID)},
	})
	if err == nil {
		t.Fatal("expected error from creator")
	}
}
