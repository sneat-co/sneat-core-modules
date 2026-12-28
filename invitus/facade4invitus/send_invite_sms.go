package facade4invitus

import (
	"context"
	"fmt"

	core "github.com/sneat-co/sneat-go-core"
	"github.com/strongo/logus"
)

// SendInviteSmsFunc delivers a rendered invite SMS to InviteToSend.ToPhone and
// returns a provider/queue message id (stored on the invite record).
type SendInviteSmsFunc func(ctx context.Context, invite InviteToSend) (messageID string, err error)

// SendInviteSms is the injectable invite-SMS delivery PORT (notifications-
// convergence SMS adoption). invitus lives in sneat-core-modules and cannot
// import the notificator engine (channels4notificator) that lives inside the
// sneat-go host — that would be an import cycle — so it declares this port and
// the host overrides it, exactly like the SendInviteEmail port.
//
// It defaults to defaultSendInviteSms — a graceful no-op — so invitus keeps
// working unchanged when used standalone (there is no built-in SMS transport, so
// the default is "skip", not "send", and no functionality is lost). The sneat-go
// host OVERRIDES this at startup to route delivery through the converged
// notificator SMS ChannelSender (Twilio provider), see
// sneat-go/pkg/modules/invitus. The rendered content comes from RenderInviteSms
// below so both paths produce identical copy.
var SendInviteSms SendInviteSmsFunc = defaultSendInviteSms

// defaultSendInviteSms is the standalone fallback for the SendInviteSms port: a
// graceful no-op that logs a skip and returns no message id (no error). invitus
// has no built-in SMS transport of its own, so when the host has NOT overridden
// the port (e.g. tests, or a deployment without the notificator SMS channel) an
// SMS invite is simply not sent rather than failing the invite creation. This is
// the "missing provider is a logged skip, not a crash" contract, applied at the
// invitus layer.
func defaultSendInviteSms(ctx context.Context, invite InviteToSend) (messageID string, err error) {
	logus.Infof(ctx, "invitus: SendInviteSms port not overridden; skipping SMS invite (phone=%q)", invite.ToPhone)
	return "", nil
}

// InviteSmsText renders the invite SMS body in the recipient's locale. It reuses
// the shared, localised invite subject copy (InviteEmailSubject — "You are
// invited by X to join Y") as the lead sentence, then appends the plain-text join
// link and the PIN, so the SMS carries everything the recipient needs to join and
// its lead line is localised via the same sneat-translations key as the email.
// It is the single source of the invite SMS copy, shared by the standalone default
// and the converged sneat-go adopter so content never diverges between them.
func InviteSmsText(ctx context.Context, invite InviteToSend) string {
	lead := InviteEmailSubject(ctx, invite)
	return fmt.Sprintf("%s: %s (PIN: %s)", lead, inviteJoinURL(invite), invite.Pin)
}

// inviteJoinURL builds the plain-text /join link for an invite, mirroring the
// link the email renderer embeds (same host + /join/{type}?id={id}#pin={pin}
// shape) so the SMS and email deep-links stay in lockstep.
func inviteJoinURL(invite InviteToSend) string {
	hostPath := "localhost:4200"
	if core.IsInProd() {
		hostPath = "sneat.app/pwa"
	}
	return fmt.Sprintf("https://%s/join/%s?id=%s#pin=%s", hostPath, invite.SpaceType, invite.InviteID, invite.Pin)
}

// sendInviteSms projects the invite onto the channel-agnostic InviteToSend payload
// and routes delivery through the injectable SendInviteSms port (mirroring
// sendInviteEmail). By default the port is the graceful no-op defaultSendInviteSms;
// the sneat-go host overrides it to deliver through the converged notificator SMS
// ChannelSender.
func sendInviteSms(ctx context.Context, invite InviteEntry) (messageID string, err error) {
	if isPrivateHostingInvite(invite.ID, invite.Data) {
		return "", errPersonalInviteUnavailable
	}
	return SendInviteSms(ctx, inviteToSendFromEntry(invite))
}
