package facade4invitus

import (
	"context"
	"html/template"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProductInviteEmail_Voucher(t *testing.T) {
	ctx := context.Background()
	invite := InviteToSend{
		InviteID:  "mi_1",
		FromTitle: "Bob",
		ToTitle:   "Ann",
		ToAddress: "ann@example.com",
		Pin:       "0123",
		Message:   "Enjoy <3",
		Template:  InviteEmailTemplateCMVoucher,
		ClaimURL:  "https://sneat.app/committedme/vouchers/claim?invite=mi_1&pin=0123",
	}
	assert.Equal(t, "Bob sent you a CommittedMe gift voucher", InviteEmailSubject(ctx, invite))
	html, err := RenderInviteEmail(ctx, invite)
	require.NoError(t, err)
	assert.Contains(t, html, "Hi Ann,")
	assert.Contains(t, html, "<b>Bob</b> has sent you a CommittedMe gift voucher")
	assert.Contains(t, html, "<blockquote>Enjoy &lt;3</blockquote>", "message must be HTML-escaped")
	assert.Contains(t, html, `href="https://sneat.app/committedme/vouchers/claim?invite=mi_1&amp;pin=0123"`)
	assert.Contains(t, html, "<code>0123</code>")
	assert.NotContains(t, html, "/join/", "must not render the space-join copy")

	// Other locales fall back to English; no name/message renders cleanly.
	invite.Locale, invite.ToTitle, invite.Message = "ru-RU", "", ""
	assert.Equal(t, "Bob sent you a CommittedMe gift voucher", InviteEmailSubject(ctx, invite))
	html, err = RenderInviteEmail(ctx, invite)
	require.NoError(t, err)
	assert.Contains(t, html, "<p>Hi,</p>")
	assert.NotContains(t, html, "blockquote")
}

func TestProductInviteEmail_Referral(t *testing.T) {
	ctx := context.Background()
	invite := InviteToSend{
		FromTitle: "Bob",
		Pin:       "0123",
		Template:  InviteEmailTemplateCMReferral,
		ClaimURL:  "https://sneat.app/committedme/join?invite=mi_1&pin=0123",
	}
	assert.Equal(t, "Bob invited you to CommittedMe", InviteEmailSubject(ctx, invite))
	html, err := RenderInviteEmail(ctx, invite)
	require.NoError(t, err)
	assert.Contains(t, html, `href="https://sneat.app/committedme/join?invite=mi_1&amp;pin=0123"`)
}

func TestProductInviteEmail_Errors(t *testing.T) {
	ctx := context.Background()
	_, err := RenderInviteEmail(ctx, InviteToSend{Template: InviteEmailTemplateCMVoucher})
	assert.ErrorContains(t, err, "ClaimURL")
	_, err = RenderInviteEmail(ctx, InviteToSend{Template: "nope", ClaimURL: "https://x"})
	assert.ErrorContains(t, err, "unknown invite email template")
	// An unknown template keeps the space-join subject; the default sender
	// refuses to send what it cannot render.
	subject := InviteEmailSubject(ctx, InviteToSend{Template: "nope", FromTitle: "Bob", SpaceTitle: "S"})
	assert.True(t, strings.Contains(subject, "Bob"), subject)
	_, err = defaultSendInviteEmail(ctx, InviteToSend{Template: "nope", ToAddress: "a@b.c"})
	assert.Error(t, err)
}

func TestProductInviteEmail_ExactLocaleAndExecError(t *testing.T) {
	ctx := context.Background()
	invite := InviteToSend{FromTitle: "Bob", Template: InviteEmailTemplateCMReferral, Locale: "en-UK", ClaimURL: "https://x"}
	assert.Equal(t, "Bob invited you to CommittedMe", InviteEmailSubject(ctx, invite))

	productInviteCopies["broken"] = map[string]productInviteCopy{
		"en-UK": {subject: "%s", html: template.Must(template.New("broken").Parse(`{{.Missing}}`))},
	}
	defer delete(productInviteCopies, "broken")
	_, err := RenderInviteEmail(ctx, InviteToSend{Template: "broken", ClaimURL: "https://x"})
	assert.Error(t, err)
}

func TestProductInviteEmail_WithoutPIN(t *testing.T) {
	for _, tmpl := range []string{InviteEmailTemplateCMVoucher, InviteEmailTemplateCMReferral} {
		html, err := renderProductInviteEmail(InviteToSend{Template: tmpl, ClaimURL: "https://app.test/?invite=K7M4PXQ2R", FromTitle: "Ann"})
		if err != nil || strings.Contains(html, "PIN") || strings.Contains(html, "\n\n") {
			t.Errorf("%s: %v\n%s", tmpl, err, html)
		}
	}
}
