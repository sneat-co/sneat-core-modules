package extensions4notificator

import (
	"context"
	"fmt"
	"strings"

	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/strongo/logus"
	"github.com/strongo/validation"
)

type UserNotificationArgs struct {
	ExtID    string `json:"extID"`
	SubjType string `json:"subjectType"`
	SubjID   string `json:"subjectID"`
	EventID  string `json:"eventID"`
}

func (v UserNotificationArgs) String() string {
	return fmt.Sprintf("%s.%s.%s.%s", v.ExtID, v.SubjType, v.SubjID, v.EventID)
}

func (v UserNotificationArgs) path() []string {
	path := make([]string, 0, 6)
	return append(path, "extensions", v.ExtID, v.SubjType, v.SubjID, v.EventID)
}

func (v UserNotificationArgs) Validate() error {
	if v.ExtID == "" {
		return validation.NewErrRequestIsMissingRequiredField("extID")
	}
	if v.SubjType == "" {
		return validation.NewErrRequestIsMissingRequiredField("subjType")
	}
	if v.SubjID == "" {
		return validation.NewErrRequestIsMissingRequiredField("subjectID")
	}
	if v.EventID == "" {
		return validation.NewErrRequestIsMissingRequiredField("eventID")
	}
	return nil
}

func (v UserNotificationArgs) StatusFieldPath() []string {
	return append(v.path(), "status")
}

func (v UserNotificationArgs) ErrorFieldPath() []string {
	return append(v.path(), "error")
}

func (v UserNotificationArgs) AttemptFieldPath() []string {
	return append(v.path(), "attempt")
}

// DeliveriesFieldPath is the Firestore field path of the per-channel Deliveries
// map for this event (design §2.4).
func (v UserNotificationArgs) DeliveriesFieldPath() []string {
	return append(v.path(), "deliveries")
}

type messageFromBotCreator func(ctx context.Context, botID, userID string, args UserNotificationArgs) (m botmsg.MessageFromBot, err error)

var extensions = make(map[string]messageFromBotCreator)

// RegisterCreateMessageFromBot is the legacy, Telegram-only registration hook.
// It is kept working verbatim for existing callers (today only togethered), but
// is now ALSO adapter-wrapped onto the converged RegisterNotificationType: it
// registers a Telegram-only NotificationTypeSpec whose Render delegates to the
// supplied creator. This is Phase 1 of the notifications-convergence design —
// the old hook keeps working with zero caller change, while the engine drives it
// through the channel abstraction.
func RegisterCreateMessageFromBot(extension coretypes.ExtID, f messageFromBotCreator) {
	if strings.TrimSpace(string(extension)) == "" {
		panic("parameter `extension` is required and can not be empty string")
	}
	if f == nil {
		panic("parameter `f` is required and can not be nil")
	}
	if _, ok := extensions[string(extension)]; ok {
		logus.Errorf(context.Background(), "messageFromBotCreator already registered for extension %s", extension)
	}
	extensions[string(extension)] = f

	// Adapter-wrap onto the converged spec (Telegram-only chain).
	RegisterNotificationType(extension, NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		FallbackChain:   []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		Render: func(ctx context.Context, rc RenderContext) (channels4notificator.RenderedMessage, error) {
			if rc.Channel != const4notificator.ChannelTelegram {
				return channels4notificator.RenderedMessage{}, fmt.Errorf("legacy registration for %q supports only the telegram channel, got %q", extension, rc.Channel)
			}
			m, err := f(ctx, rc.BotID, rc.UserID, rc.Args)
			if err != nil {
				return channels4notificator.RenderedMessage{}, err
			}
			return channels4notificator.RenderedMessage{Text: m.Text, TelegramMessage: &m}, nil
		},
	})
}

func CreateMessageFromBot(ctx context.Context, botID, userID string, args UserNotificationArgs) (m botmsg.MessageFromBot, err error) {
	var createMessageFromBot = extensions[args.ExtID]
	if createMessageFromBot == nil {
		err = fmt.Errorf("no create message from bot function registered for extension %s ", args.ExtID)
		return
	}
	return createMessageFromBot(ctx, botID, userID, args)
}
