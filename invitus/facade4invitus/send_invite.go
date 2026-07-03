package facade4invitus

import (
	"bytes"
	"context"
	"fmt"
	"html/template"

	core "github.com/sneat-co/sneat-go-core"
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
	// ToAddress is the recipient email address (the delivery target).
	ToAddress string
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

const inviteEmailTemplateText = `
<p>
	InviteDbo from: <i>{{.FromHTML}}</i>
</p>

<p>
	To join <b>{{.SpaceTitle}}</b> please follow the link:
</p>

<p>
	https://{{.HostPath}}/join/{{.SpaceType}}?id={{.ID}}#pin={{.PinCode}}
</p>

<p>You personal PIN code to join the space is: <b><code>{{.PinCode}}</code></b></p>

<p>https://sneat.app/ - A family app that saves you time & money.</p>

<p>P.S. If any issues feel free to get <a href="mailto:help@sneat.app">help@sneat.app</a></p>
`

var inviteEmailTemplate = template.Must(template.New("inviteEmail").Parse(inviteEmailTemplateText))

// InviteEmailSubject builds the invite email subject. It is the single source of
// the invite subject copy, shared by the legacy default sender and the converged
// sneat-go adopter so content never diverges between them.
func InviteEmailSubject(invite InviteToSend) string {
	return fmt.Sprintf("You are invited by %s to join %s", invite.FromTitle, invite.SpaceTitle)
}

// RenderInviteEmail renders the invite email HTML body. It is the single source
// of the invite body copy (shared by the legacy default sender and the converged
// sneat-go adopter). NOTE: this copy is still hardcoded English — invitus's
// space-join invite has no matching sneat-translations keys (the existing
// EMAIL_INVITE_* keys are DebtsTracker-specific and would render the wrong
// content), so localisation is a deferred follow-up (a dedicated
// sneat-translations change adding space-join invite keys).
func RenderInviteEmail(invite InviteToSend) (htmlBody string, err error) {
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
		// exactly as the legacy inline template did — preserving byte-identical output.
		"FromHTML":   fromHTML,
		"SpaceTitle": invite.SpaceTitle,
		"SpaceType":  invite.SpaceType,
		"HostPath":   hostPath,
		"ID":         invite.InviteID,
		"PinCode":    invite.Pin,
	}
	buf := new(bytes.Buffer)
	if err = inviteEmailTemplate.Execute(buf, templateData); err != nil {
		return "", fmt.Errorf("failed to create email message body: %w", err)
	}
	return buf.String(), nil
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
		toSend.ToTitle = invite.Data.To.Title
	}
	if invite.Data.Space != nil {
		toSend.SpaceTitle = invite.Data.Space.Title
		toSend.SpaceType = string(invite.Data.Space.Type)
	}
	return toSend
}
