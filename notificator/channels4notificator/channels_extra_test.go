package channels4notificator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bots-go-framework/bots-api-telegram/tgbotapi"
	"github.com/bots-go-framework/bots-fw/botsfw"
	"github.com/bots-go-framework/bots-fw/botsfwconst"
	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

func TestPermanentError_Error(t *testing.T) {
	err := Permanent(errors.New("something permanent"))
	if err.Error() != "something permanent" {
		t.Fatalf("expected 'something permanent', got %q", err.Error())
	}
}

func TestSenderRegistry(t *testing.T) {
	// RegisterSender nil panic
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic when registering nil sender")
		}
	}()
	RegisterSender(nil)
}

func TestSenderRegistry_Success(t *testing.T) {
	sender := NewEmailSender("test@example.com")
	RegisterSender(sender)

	got, ok := GetSender(const4notificator.ChannelEmail)
	if !ok || got != sender {
		t.Fatalf("expected sender to be found")
	}

	_, ok = GetSender("unknown-channel")
	if ok {
		t.Fatal("expected unknown channel not to be found")
	}
}

type fakePermSender struct {
	channel const4notificator.ChannelID
}

func (f fakePermSender) Channel() const4notificator.ChannelID { return f.channel }
func (f fakePermSender) Send(context.Context, RecipientAddress, RenderedMessage) (Receipt, error) {
	return Receipt{}, Permanent(errors.New("always permanent fail"))
}

func TestDeliver_AllPermanent(t *testing.T) {
	ctx := context.Background()
	senders := map[const4notificator.ChannelID]ChannelSender{
		const4notificator.ChannelTelegram: fakePermSender{channel: const4notificator.ChannelTelegram},
		const4notificator.ChannelEmail:    fakePermSender{channel: const4notificator.ChannelEmail},
	}
	chain := []const4notificator.ChannelID{const4notificator.ChannelTelegram, const4notificator.ChannelEmail}
	addrs := map[const4notificator.ChannelID]RecipientAddress{
		const4notificator.ChannelTelegram: {Channel: const4notificator.ChannelTelegram, BotID: "b1", ChatID: 1},
		const4notificator.ChannelEmail:    {Channel: const4notificator.ChannelEmail, Address: "a@b.com"},
	}

	outcomes, delivered, err := Deliver(
		ctx,
		chain,
		func(ch const4notificator.ChannelID) (RecipientAddress, bool, error) {
			addr, ok := addrs[ch]
			return addr, ok, nil
		},
		func(ch const4notificator.ChannelID, addr RecipientAddress) (RenderedMessage, error) {
			return RenderedMessage{Text: "hi"}, nil
		},
		func(ch const4notificator.ChannelID) (ChannelSender, bool) {
			s, ok := senders[ch]
			return s, ok
		},
	)
	if delivered || err != nil {
		t.Fatalf("expected delivered=false, err=nil, got delivered=%v, err=%v", delivered, err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("expected 2 outcomes, got %d", len(outcomes))
	}
}

func TestEmailSender_EnqueueDefault(t *testing.T) {
	ctx := context.Background()
	orig := createEmailRecordAndQueueForSending
	t.Cleanup(func() { createEmailRecordAndQueueForSending = orig })

	called := false
	createEmailRecordAndQueueForSending = func(ctx context.Context, e *models4auth.EmailData) (string, error) {
		called = true
		return "email-id-999", nil
	}

	sender := NewEmailSender("test@example.com")
	receipt, err := sender.Send(ctx, RecipientAddress{Channel: const4notificator.ChannelEmail, Address: "user@example.com"}, RenderedMessage{Subject: "Sub", Text: "Body"})
	if err != nil || receipt.MessageID != "email:email-id-999" {
		t.Fatalf("unexpected result: receipt=%+v, err=%v", receipt, err)
	}
	if !called {
		t.Fatal("expected createEmailRecordAndQueueForSending to be called")
	}
}

type fakeTGAPISimple struct{}

func (fakeTGAPISimple) Send(tgbotapi.Sendable) (tgbotapi.Message, error) {
	return tgbotapi.Message{MessageID: 101}, nil
}

func TestTelegramSender_ResolveBotTokenAndNewAPIDefaults(t *testing.T) {
	ctx := context.Background()
	origGetContext := getBotContext
	origNewBotAPI := newBotAPI
	t.Cleanup(func() {
		getBotContext = origGetContext
		newBotAPI = origNewBotAPI
	})

	sender := NewTelegramSender()

	// 1. getBotContext error
	getBotContext = func(ctx context.Context, platformID botsfwconst.Platform, botID string) (*botsfw.BotContext, error) {
		return nil, errors.New("bot context error")
	}
	_, err := sender.Send(ctx, RecipientAddress{Channel: const4notificator.ChannelTelegram, BotID: "b1", ChatID: 123}, RenderedMessage{Text: "hi"})
	if err == nil || err.Error() != "bot context error" {
		t.Fatalf("expected bot context error, got %v", err)
	}

	// 2. getBotContext success & newBotAPI default
	getBotContext = func(ctx context.Context, platformID botsfwconst.Platform, botID string) (*botsfw.BotContext, error) {
		return &botsfw.BotContext{
			BotSettings: &botsfw.BotSettings{Token: "test-token-xyz"},
		}, nil
	}
	newBotAPI = func(token string) TelegramAPI {
		return fakeTGAPISimple{}
	}

	receipt, err := sender.Send(ctx, RecipientAddress{Channel: const4notificator.ChannelTelegram, BotID: "b1", ChatID: 123}, RenderedMessage{Text: "hi"})
	if err != nil || receipt.MessageID != "101" {
		t.Fatalf("expected message ID 101, got receipt=%+v, err=%v", receipt, err)
	}

	// 3. Test default newBotAPI closure directly
	api := origNewBotAPI("dummy-token")
	if api == nil {
		t.Fatal("expected non-nil TelegramAPI from default newBotAPI")
	}
}

func TestWhatsAppSender_SendTemplateError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"internal error"}}`))
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{
		Channel:        const4notificator.ChannelWhatsApp,
		WhatsAppChatID: "15550001234",
	}
	msg := RenderedMessage{
		WhatsAppTemplate: &waTemplateConfig{
			TemplateName: "my_template",
			LanguageCode: "en_US",
			BodyParams:   []string{"param1"},
		},
	}
	_, err := s.Send(context.Background(), addr, msg)
	if err == nil {
		t.Fatal("expected template send error, got nil")
	}
}
