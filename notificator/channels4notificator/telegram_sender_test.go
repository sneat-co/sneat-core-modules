package channels4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/bots-go-framework/bots-api-telegram/tgbotapi"
	"github.com/bots-go-framework/bots-fw/botmsg"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

type fakeTGAPI struct {
	gotChatID int64
	gotText   string
	sentID    int
	err       error
}

func (f *fakeTGAPI) Send(c tgbotapi.Sendable) (tgbotapi.Message, error) {
	if msg, ok := c.(*tgbotapi.MessageConfig); ok {
		f.gotChatID = msg.ChatID
		f.gotText = msg.Text
	}
	if f.err != nil {
		return tgbotapi.Message{}, f.err
	}
	return tgbotapi.Message{MessageID: f.sentID}, nil
}

func newTestTelegramSender(api *fakeTGAPI, tokenErr error) *TelegramSender {
	return &TelegramSender{
		ResolveBotToken: func(_ context.Context, _ string) (string, error) {
			if tokenErr != nil {
				return "", tokenErr
			}
			return "test-token", nil
		},
		NewAPI: func(_ string) TelegramAPI { return api },
	}
}

func TestTelegramSender_Channel(t *testing.T) {
	if NewTelegramSender().Channel() != const4notificator.ChannelTelegram {
		t.Fatal("wrong channel")
	}
}

func TestTelegramSender_SendPlainText(t *testing.T) {
	api := &fakeTGAPI{sentID: 99}
	s := newTestTelegramSender(api, nil)
	addr := RecipientAddress{Channel: const4notificator.ChannelTelegram, BotID: "bot1", ChatID: 555}
	receipt, err := s.Send(context.Background(), addr, RenderedMessage{Text: "hello"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if api.gotChatID != 555 || api.gotText != "hello" {
		t.Fatalf("unexpected send: chat=%d text=%q", api.gotChatID, api.gotText)
	}
	if receipt.MessageID != "99" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
}

func TestTelegramSender_UsesTelegramMessageVerbatim(t *testing.T) {
	api := &fakeTGAPI{}
	s := newTestTelegramSender(api, nil)
	m := botmsg.MessageFromBot{TextMessageFromBot: botmsg.TextMessageFromBot{Text: "from-bot-msg"}}
	addr := RecipientAddress{Channel: const4notificator.ChannelTelegram, ChatID: 1}
	_, err := s.Send(context.Background(), addr, RenderedMessage{Text: "ignored", TelegramMessage: &m})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if api.gotText != "from-bot-msg" {
		t.Fatalf("expected TelegramMessage text used verbatim, got %q", api.gotText)
	}
}

func TestTelegramSender_TokenErrorIsTransient(t *testing.T) {
	tokenErr := errors.New("bot context error")
	s := newTestTelegramSender(&fakeTGAPI{}, tokenErr)
	_, err := s.Send(context.Background(), RecipientAddress{}, RenderedMessage{Text: "x"})
	if !errors.Is(err, tokenErr) {
		t.Fatalf("expected token err, got %v", err)
	}
	if IsPermanent(err) {
		t.Fatal("token error should be transient")
	}
}

func TestTelegramSender_ForbiddenIsPermanent(t *testing.T) {
	api := &fakeTGAPI{err: errors.New("Forbidden: bot was blocked by the user")}
	s := newTestTelegramSender(api, nil)
	_, err := s.Send(context.Background(), RecipientAddress{ChatID: 1}, RenderedMessage{Text: "x"})
	if !IsPermanent(err) {
		t.Fatalf("expected permanent error for forbidden, got %v", err)
	}
}

func TestTelegramSender_GenericSendErrorIsTransient(t *testing.T) {
	sendErr := errors.New("temporary failure")
	api := &fakeTGAPI{err: sendErr}
	s := newTestTelegramSender(api, nil)
	_, err := s.Send(context.Background(), RecipientAddress{ChatID: 1}, RenderedMessage{Text: "x"})
	if !errors.Is(err, sendErr) {
		t.Fatalf("expected send err, got %v", err)
	}
	if IsPermanent(err) {
		t.Fatal("generic send error should be transient")
	}
}

func TestIsPermanentTelegramError(t *testing.T) {
	cases := map[string]bool{
		"Forbidden: bot was blocked by the user": true,
		"Bad Request: chat not found":            true,
		"user is deactivated":                    true,
		"Too Many Requests: retry after 5":       false,
		"":                                       false,
	}
	for msg, want := range cases {
		var err error
		if msg != "" {
			err = errors.New(msg)
		}
		if got := isPermanentTelegramError(err); got != want {
			t.Errorf("isPermanentTelegramError(%q)=%v want %v", msg, got, want)
		}
	}
}
