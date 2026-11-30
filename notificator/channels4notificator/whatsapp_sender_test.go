package channels4notificator

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	wabotapi "github.com/bots-go-framework/bots-api-whatsapp/wabotapi"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// okWAResponse is a minimal success envelope the Cloud API returns on send.
const okWAResponse = `{"messaging_product":"whatsapp","messages":[{"id":"wamid.TESTID"}]}`

// newTestWASender creates a WhatsAppSender pointed at an httptest server.
func newTestWASender(ts *httptest.Server) *WhatsAppSender {
	c := wabotapi.NewClientWithHTTPClient("test-token", "1234567890", ts.Client())
	c.BaseURL = ts.URL
	return &WhatsAppSender{Client: c}
}

func TestWhatsAppSender_Channel(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	s := newTestWASender(ts)
	if s.Channel() != const4notificator.ChannelWhatsApp {
		t.Fatalf("expected ChannelWhatsApp, got %q", s.Channel())
	}
}

// TestWhatsAppSender_SendText verifies that a free-form text send reaches the
// API and the receipt carries the returned wamid.
func TestWhatsAppSender_SendText(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okWAResponse))
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{
		Channel:        const4notificator.ChannelWhatsApp,
		WhatsAppChatID: "15550001234",
	}
	receipt, err := s.Send(context.Background(), addr, RenderedMessage{Text: "hello"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if receipt.MessageID != "wamid.TESTID" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
}

// TestWhatsAppSender_SendTemplate verifies that a template send builds the
// correct API request and the receipt carries the returned wamid.
func TestWhatsAppSender_SendTemplate(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okWAResponse))
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{
		Channel:        const4notificator.ChannelWhatsApp,
		WhatsAppChatID: "15550001234",
	}
	msg := RenderedMessage{
		WhatsAppTemplate: &waTemplateConfig{
			TemplateName: "togd_intent_notice",
			LanguageCode: "en_US",
			BodyParams:   []string{"Alice", "Saturday"},
		},
	}
	receipt, err := s.Send(context.Background(), addr, msg)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if receipt.MessageID != "wamid.TESTID" {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}
}

// TestWhatsAppSender_SendTemplate_NoBodyParams verifies that a template with no
// body params also succeeds (no WithBodyParams call needed).
func TestWhatsAppSender_SendTemplate_NoBodyParams(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(okWAResponse))
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{Channel: const4notificator.ChannelWhatsApp, WhatsAppChatID: "15550001234"}
	msg := RenderedMessage{
		WhatsAppTemplate: &waTemplateConfig{
			TemplateName: "simple_tpl",
			LanguageCode: "en",
		},
	}
	if _, err := s.Send(context.Background(), addr, msg); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
}

// TestWhatsAppSender_EmptyTextAndNoTemplate verifies that a send with neither
// text nor template returns ErrWhatsAppTemplateRequired.
func TestWhatsAppSender_EmptyTextAndNoTemplate(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Should never be reached.
		t.Error("unexpected HTTP call: neither text nor template was provided")
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{Channel: const4notificator.ChannelWhatsApp, WhatsAppChatID: "15550001234"}
	_, err := s.Send(context.Background(), addr, RenderedMessage{})
	if !errors.Is(err, ErrWhatsAppTemplateRequired) {
		t.Fatalf("expected ErrWhatsAppTemplateRequired, got %v", err)
	}
}

// TestWhatsAppSender_APIErrorIsTransient verifies that a Cloud API error on a
// text send is surfaced as a (non-permanent) error so Cloud Tasks can retry.
func TestWhatsAppSender_APIErrorIsTransient(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error":{"message":"service unavailable","code":131016}}`))
	}))
	defer ts.Close()

	s := newTestWASender(ts)
	addr := RecipientAddress{Channel: const4notificator.ChannelWhatsApp, WhatsAppChatID: "15550001234"}
	_, err := s.Send(context.Background(), addr, RenderedMessage{Text: "hello"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if IsPermanent(err) {
		t.Fatalf("API error should be transient, got permanent: %v", err)
	}
}
