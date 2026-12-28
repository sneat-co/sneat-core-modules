package facade4invitus

import (
	"context"
	"errors"
	"net/mail"
	"strings"

	"github.com/sneat-co/sneat-go-core/capturer"
	"github.com/sneat-co/sneat-go-core/emails"
)

// sendInviteEmail projects the invite onto the channel-agnostic InviteToSend
// payload and routes delivery through the injectable SendInviteEmail port
// (notifications-convergence Phase 4). By default the port is
// defaultSendInviteEmail (the legacy inline synchronous send); the sneat-go host
// overrides it to deliver through the converged queued EmailSender.
func sendInviteEmail(ctx context.Context, invite InviteEntry) (messageID string, err error) {
	if isPrivateHostingInvite(invite.ID, invite.Data) {
		return "", errPersonalInviteUnavailable
	}
	return SendInviteEmail(ctx, inviteToSendFromEntry(invite))
}

// defaultSendInviteEmail is the LEGACY invite-email delivery path: it renders the
// invite (via the shared RenderInviteEmail/InviteEmailSubject) and sends it
// synchronously through sneat-go-core/emails.Send. It is retained as the default
// SendInviteEmail port implementation so invitus keeps working unchanged when the
// host does not override the port (no functionality lost).
//
// Fable refactoring (notifications-convergence Phase 4): the old inline
// html/template + emails.Send code that previously lived in sendInviteEmail is
// preserved here verbatim (content unchanged) but is now the injectable FALLBACK
// — production (sneat-go) overrides SendInviteEmail to queue via the converged
// notificator EmailSender (queue + retry). Kept, not deleted, per the never-lose-
// functionality rule.
// InviteEmailFrom is the envelope From of an invite email: the inviter's
// display name on the inviter@sneat.app address. net/mail quotes and escapes
// the name (an ASCII `"` or a CR/LF in it can not add a second address or a
// header) and RFC 2047-encodes non-ASCII names.
func InviteEmailFrom(fromTitle string) string {
	return (&mail.Address{Name: headerSafe(fromTitle), Address: "inviter@sneat.app"}).String()
}

// headerSafe replaces CR and LF (header injection) with spaces.
func headerSafe(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func defaultSendInviteEmail(ctx context.Context, invite InviteToSend) (messageID string, err error) {
	if invite.ToAddress == "" {
		return "", errors.New("missing required field: invite.To.Address")
	}
	htmlBody, err := RenderInviteEmail(ctx, invite)
	if err != nil {
		return "", err
	}

	msg := emails.Email{
		From:    InviteEmailFrom(invite.FromTitle),
		To:      []string{invite.ToAddress},
		Subject: InviteEmailSubject(ctx, invite),
		HTML:    htmlBody,
		//ReplyTo: nil,
	}
	var response emails.Sent
	if response, err = emails.Send(ctx, msg); err != nil {
		err = capturer.CaptureError(ctx, err)
		return
	}
	if response != nil {
		messageID = response.MessageID()
	}
	return
}
