package facade4invitus

import (
	"context"
	"fmt"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/sneat-co/sneat-translations/trans"
	"github.com/strongo/i18n"
	// Fable refactoring (space-join invite email localisation): the legacy
	// hardcoded-English html/template renderer below is commented out in favour of
	// locale-driven rendering via sneat-translations keys, so its "bytes" and
	// "html/template" imports are no longer referenced:
	//   "bytes"
	//   "html/template"
)

// InviteToSend is the channel-agnostic payload for delivering an invite,
// passed to the injectable SendInviteEmail port (notifications-convergence
// design, Phase 4 — §4). It carries exactly what a renderer needs, decoupled
// from InviteDbo/InviteEntry so the host application (sneat-go) can render and
// deliver an invite through the converged notificator EmailSender (queue +
// retry) WITHOUT importing invitus DAL/DBO internals — mirroring the eventius
// DI-port pattern. See sneat-go/pkg/modules/invitus.
type InviteToSend struct {
	// InviteID is the invite record ID (used to build the join link).
	InviteID string
	// FromTitle is the inviter's display name (used in the subject, the body
	// and the envelope From display name).
	FromTitle string
	// FromAddress is the inviter's email address, if any; when set the body
	// renders the inviter as a mailto link.
	FromAddress string
	// ToAddress is the recipient email address (the email delivery target).
	ToAddress string
	// ToPhone is the recipient phone number in E.164 form (the SMS delivery
	// target). Set for a channel="sms" invite; empty otherwise. When empty the
	// SMS adopter performs a graceful no-op (nothing to send).
	ToPhone string
	// ToTitle is the recipient's display name, if known.
	ToTitle string
	// SpaceTitle is the title of the space the recipient is invited to join.
	SpaceTitle string
	// SpaceType is the space type (drives the /join/{type} link).
	SpaceType string
	// Pin is the personal PIN code the recipient uses to join the space.
	Pin string
	// Message is an optional inviter-supplied message (currently informational).
	Message string
	// Locale is the recipient's preferred locale code5 (e.g. "en-UK", "ru-RU")
	// used to localise the invite subject + body via sneat-translations. When
	// empty or unrecognised the renderer falls back to en-UK (preserving the
	// previous English-only behaviour). A space-join invite recipient is a raw
	// email address (often not yet a platform user), so a stored recipient locale
	// is frequently unavailable — the host sets this when it can resolve one.
	Locale string
	// Template selects the email copy: InviteEmailTemplateSpaceJoin (empty, the
	// default space-join invite) or a product variant such as
	// InviteEmailTemplateCMVoucher / InviteEmailTemplateCMReferral.
	Template string
	// ClaimURL is the product link the recipient follows (required by product
	// templates; the space-join template builds its own /join link). CommittedMe
	// uses {appOrigin}/committedme/vouchers/claim?invite={id}&pin={pin} and
	// {appOrigin}/committedme/join?invite={id}&pin={pin}.
	ClaimURL string
}

// SendInviteEmailFunc delivers a rendered invite email to InviteToSend.ToAddress
// and returns a provider/queue message id (stored on the invite record).
type SendInviteEmailFunc func(ctx context.Context, invite InviteToSend) (messageID string, err error)

// SendInviteEmail is the injectable invite-email delivery PORT
// (notifications-convergence Phase 4). It defaults to defaultSendInviteEmail —
// the legacy inline, synchronous sneat-go-core/emails.Send path — so invitus
// keeps working unchanged when used standalone (no functionality lost). The
// sneat-go host OVERRIDES this at startup to route delivery through the
// converged, queued notificator EmailSender (queue + retry), see
// sneat-go/pkg/modules/invitus. The rendered content is identical either way
// because both call RenderInviteEmail below.
var SendInviteEmail SendInviteEmailFunc = defaultSendInviteEmail

// Fable refactoring (space-join invite email localisation): the invite subject +
// body copy was hardcoded English because invitus had no matching
// sneat-translations keys (the existing EMAIL_INVITE_* keys are DebtsTracker-
// specific and would render the wrong content). They now exist
// (trans.InvitusSpaceInviteEmailSubject / trans.InvitusSpaceInviteEmailHtml, 18
// locales), so rendering is locale-driven via a SingleLocaleTranslator (mirroring
// the notificator render site). The old hardcoded English is preserved below,
// commented out, per the never-lose-functionality rule.
//
// const inviteEmailTemplateText = `
// <p>
// 	InviteDbo from: <i>{{.FromHTML}}</i>
// </p>
//
// <p>
// 	To join <b>{{.SpaceTitle}}</b> please follow the link:
// </p>
//
// <p>
// 	https://{{.HostPath}}/join/{{.SpaceType}}?id={{.ID}}#pin={{.PinCode}}
// </p>
//
// <p>You personal PIN code to join the space is: <b><code>{{.PinCode}}</code></b></p>
//
// <p>https://sneat.app/ - A family app that saves you time & money.</p>
//
// <p>P.S. If any issues feel free to get <a href="mailto:help@sneat.app">help@sneat.app</a></p>
// `
//
// var inviteEmailTemplate = template.Must(template.New("inviteEmail").Parse(inviteEmailTemplateText))

// inviteTranslator builds a SingleLocaleTranslator for the recipient's locale,
// falling back to en-UK when the locale is empty or unrecognised (GetLocaleByCode5
// would otherwise return a zero Locale). Mirrors the notificator render site.
func inviteTranslator(ctx context.Context, localeCode string) i18n.SingleLocaleTranslator {
	if _, ok := i18n.LocalesByCode5[localeCode]; !ok {
		localeCode = i18n.LocaleCodeEnUK
	}
	return i18n.NewSingleMapTranslator(
		i18n.GetLocaleByCode5(localeCode),
		i18n.NewMapTranslator(ctx, i18n.LocaleCodeEnUK, trans.TRANS),
	)
}

// InviteEmailSubject builds the invite email subject in the recipient's locale.
// It is the single source of the invite subject copy, shared by the legacy default
// sender and the converged sneat-go adopter so content never diverges between them.
func InviteEmailSubject(ctx context.Context, invite InviteToSend) string {
	if c, ok := productInviteCopyFor(invite.Template, invite.Locale); ok {
		return headerSafe(fmt.Sprintf(c.subject, invite.FromTitle))
	}
	// Fable refactoring: was `fmt.Sprintf("You are invited by %s to join %s", invite.FromTitle, invite.SpaceTitle)`.
	translator := inviteTranslator(ctx, invite.Locale)
	return headerSafe(translator.Translate(trans.InvitusSpaceInviteEmailSubject, invite.FromTitle, invite.SpaceTitle))
}

// RenderInviteEmail renders the invite email HTML body in the recipient's locale.
// It is the single source of the invite body copy (shared by the legacy default
// sender and the converged sneat-go adopter). The map translator renders the
// {{.Field}} template via html/template when given a single map arg, so interpolated
// values are HTML-escaped exactly as the legacy inline template did.
func RenderInviteEmail(ctx context.Context, invite InviteToSend) (htmlBody string, err error) {
	if invite.Template != InviteEmailTemplateSpaceJoin {
		return renderProductInviteEmail(invite)
	}
	fromHTML := invite.FromTitle
	if invite.FromAddress != "" {
		fromHTML = fmt.Sprintf(`<a href="mailto:%s">%s</a>`, invite.FromAddress, invite.FromTitle)
	}
	hostPath := "localhost:4200"
	if core.IsInProd() {
		hostPath = "sneat.app/pwa"
	}
	templateData := map[string]any{
		// Passed as a plain string (NOT template.HTML) so html/template escapes it
		// exactly as the legacy inline template did — preserving prior escaping.
		"FromHTML":   fromHTML,
		"SpaceTitle": invite.SpaceTitle,
		"SpaceType":  invite.SpaceType,
		"HostPath":   hostPath,
		"ID":         invite.InviteID,
		"PinCode":    invite.Pin,
	}
	translator := inviteTranslator(ctx, invite.Locale)
	htmlBody = translator.Translate(trans.InvitusSpaceInviteEmailHtml, templateData)
	return htmlBody, nil
}

// inviteToSendFromEntry projects an InviteEntry onto the channel-agnostic
// InviteToSend payload consumed by the SendInviteEmail port.
func inviteToSendFromEntry(invite InviteEntry) InviteToSend {
	toSend := InviteToSend{
		InviteID:    invite.ID,
		FromTitle:   invite.Data.From.Title,
		FromAddress: invite.Data.From.Address,
		Pin:         invite.Data.Pin,
		Message:     invite.Data.Message,
	}
	if invite.Data.To != nil {
		toSend.ToAddress = invite.Data.To.Address
		toSend.ToPhone = invite.Data.To.Phone
		toSend.ToTitle = invite.Data.To.Title
	}
	if invite.Data.Space != nil {
		toSend.SpaceTitle = invite.Data.Space.Title
		toSend.SpaceType = string(invite.Data.Space.Type)
		// Thread the space's REAL preferred locale (captured at invite creation)
		// so the invite is localised to it instead of the en-UK hardcoded default.
		// When empty the renderer falls back to en-UK (unchanged behaviour).
		toSend.Locale = invite.Data.Space.Locale
	}
	return toSend
}
