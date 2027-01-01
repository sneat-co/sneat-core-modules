package facade4invitus

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"

	"github.com/strongo/i18n"
)

// Invite email templates (InviteToSend.Template).
const (
	// InviteEmailTemplateSpaceJoin is the default space-join invite email.
	InviteEmailTemplateSpaceJoin = ""
	// InviteEmailTemplateCMVoucher delivers a CommittedMe gift voucher.
	InviteEmailTemplateCMVoucher = "cm_voucher"
	// InviteEmailTemplateCMReferral invites a friend to CommittedMe.
	InviteEmailTemplateCMReferral = "cm_referral"
)

// productInviteCopy is the copy of one product invite email in one locale.
// subject is a fmt format taking the inviter's display name; html is an
// html/template over productInviteData (values are HTML-escaped).
type productInviteCopy struct {
	subject string
	html    *template.Template
}

type productInviteData struct {
	FromTitle, ToTitle, Message, ClaimURL, Pin string
}

// productInviteCopies holds the product invite copy per template and locale.
// English (en-UK) is the only locale today; every other locale falls back to
// it (as the space-join email does for locales it has no copy for). Adding a
// locale is adding an entry here, or moving the copy to sneat-translations.
var productInviteCopies = map[string]map[string]productInviteCopy{
	InviteEmailTemplateCMVoucher: {
		i18n.LocaleCodeEnUK: {
			subject: "%s sent you a CommittedMe gift voucher",
			html: template.Must(template.New(InviteEmailTemplateCMVoucher).Parse(`<p>{{if .ToTitle}}Hi {{.ToTitle}},{{else}}Hi,{{end}}</p>
<p><b>{{.FromTitle}}</b> has sent you a CommittedMe gift voucher.</p>
{{if .Message}}<blockquote>{{.Message}}</blockquote>
{{end}}<p>To claim your voucher, follow the link:</p>
<p><a href="{{.ClaimURL}}">{{.ClaimURL}}</a></p>
{{if .Pin}}<p>Your PIN code: <b><code>{{.Pin}}</code></b></p>
{{end}}<p>The link works once: whoever claims it first receives the voucher, so keep it to yourself.</p>
<p>P.S. If any issues feel free to get <a href="mailto:help@sneat.app">help@sneat.app</a></p>`)),
		},
	},
	InviteEmailTemplateCMReferral: {
		i18n.LocaleCodeEnUK: {
			subject: "%s invited you to CommittedMe",
			html: template.Must(template.New(InviteEmailTemplateCMReferral).Parse(`<p>{{if .ToTitle}}Hi {{.ToTitle}},{{else}}Hi,{{end}}</p>
<p><b>{{.FromTitle}}</b> invited you to CommittedMe: small accountability groups with a mentor that help you keep your commitments.</p>
{{if .Message}}<blockquote>{{.Message}}</blockquote>
{{end}}<p>To join, follow the link:</p>
<p><a href="{{.ClaimURL}}">{{.ClaimURL}}</a></p>
{{if .Pin}}<p>Your PIN code: <b><code>{{.Pin}}</code></b></p>
{{end}}<p>P.S. If any issues feel free to get <a href="mailto:help@sneat.app">help@sneat.app</a></p>`)),
		},
	},
}

// productInviteCopyFor returns the copy of a product template in locale,
// falling back to en-UK; ok is false for the space-join or an unknown template.
func productInviteCopyFor(tmpl, locale string) (c productInviteCopy, ok bool) {
	byLocale, ok := productInviteCopies[tmpl]
	if !ok {
		return c, false
	}
	if c, ok = byLocale[locale]; ok {
		return c, true
	}
	return byLocale[i18n.LocaleCodeEnUK], true
}

func renderProductInviteEmail(invite InviteToSend) (string, error) {
	c, ok := productInviteCopyFor(invite.Template, invite.Locale)
	if !ok {
		return "", fmt.Errorf("unknown invite email template %q", invite.Template)
	}
	if invite.ClaimURL == "" {
		return "", errors.New("missing required field: invite.ClaimURL")
	}
	var buf bytes.Buffer
	if err := c.html.Execute(&buf, productInviteData{
		FromTitle: invite.FromTitle,
		ToTitle:   invite.ToTitle,
		Message:   invite.Message,
		ClaimURL:  invite.ClaimURL,
		Pin:       invite.Pin,
	}); err != nil {
		return "", err
	}
	return buf.String(), nil
}
