package channels4notificator

import (
	"context"
	"strconv"
	"strings"

	"github.com/bots-go-framework/bots-api-telegram/tgbotapi"
	"github.com/bots-go-framework/bots-fw-telegram/telegram"
	"github.com/sneat-co/sneat-bots/platform/botsettings"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// TelegramAPI abstracts tgbotapi.BotAPI.Send for testing. It matches the
// signature the notificator already used inline, so existing test doubles work.
type TelegramAPI interface {
	Send(c tgbotapi.Sendable) (tgbotapi.Message, error)
}

// TelegramSender is the Telegram channel adapter — a thin wrapper around the
// EXISTING tgbotapi send path (design Phase 1, "zero behaviour change"). The bot
// to send from comes from the resolved RecipientAddress.BotID (the recipient's
// own linked bot), never a constant.
//
// The two function fields are seams for tests; both default to the real
// implementations when left nil.
type TelegramSender struct {
	// ResolveBotToken returns the bot API token for a bot ID. Defaults to
	// resolving via sneat-bots botsettings.GetBotContext.
	ResolveBotToken func(ctx context.Context, botID string) (token string, err error)

	// NewAPI builds a TelegramAPI from a token. Defaults to tgbotapi.NewBotAPI.
	NewAPI func(token string) TelegramAPI
}

// NewTelegramSender returns a TelegramSender wired to the real bot-settings and
// tgbotapi implementations.
func NewTelegramSender() *TelegramSender {
	return &TelegramSender{}
}

func (s *TelegramSender) Channel() const4notificator.ChannelID {
	return const4notificator.ChannelTelegram
}

var (
	getBotContext = botsettings.GetBotContext
	newBotAPI     = func(token string) TelegramAPI { return tgbotapi.NewBotAPI(token) }
)

func (s *TelegramSender) resolveBotToken(ctx context.Context, botID string) (string, error) {
	if s.ResolveBotToken != nil {
		return s.ResolveBotToken(ctx, botID)
	}
	botContext, err := getBotContext(ctx, telegram.PlatformID, botID)
	if err != nil {
		return "", err
	}
	return botContext.BotSettings.Token, nil
}

func (s *TelegramSender) newAPI(token string) TelegramAPI {
	if s.NewAPI != nil {
		return s.NewAPI(token)
	}
	return newBotAPI(token)
}

// Send delivers msg to the recipient's Telegram chat, preserving the exact
// message-building behaviour of the previous inline implementation.
func (s *TelegramSender) Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error) {
	token, err := s.resolveBotToken(ctx, addr.BotID)
	if err != nil {
		return Receipt{}, err
	}
	api := s.newAPI(token)

	text := msg.Text
	var keyboard any
	disablePreview := msg.DisableWebPagePreview
	if msg.TelegramMessage != nil {
		text = msg.TelegramMessage.Text
		keyboard = msg.TelegramMessage.Keyboard
		disablePreview = msg.TelegramMessage.DisableWebPagePreview
	}

	tgMessage := tgbotapi.NewMessage(addr.ChatID, text)
	tgMessage.ReplyMarkup = keyboard
	tgMessage.ParseMode = tgbotapi.ModeHTML
	tgMessage.DisableWebPagePreview = disablePreview

	sent, err := api.Send(tgMessage)
	if err != nil {
		if isPermanentTelegramError(err) {
			return Receipt{}, Permanent(err)
		}
		return Receipt{}, err
	}
	return Receipt{MessageID: strconv.Itoa(sent.MessageID)}, nil
}

// isPermanentTelegramError classifies Telegram API errors that will never
// succeed on retry (blocked/forbidden/deactivated chat) as permanent, so the
// engine advances the fallback chain instead of retrying. This generalizes
// debtus receipts' forbidden-chat handling (design §1.6/§2.4).
func isPermanentTelegramError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{
		"forbidden",
		"bot was blocked",
		"user is deactivated",
		"chat not found",
		"bot can't initiate conversation",
		"bot was kicked",
	} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}
