package channels4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// DeliveryOutcome records the result of attempting one channel in the chain.
type DeliveryOutcome struct {
	Channel   const4notificator.ChannelID
	Receipt   Receipt
	Err       error
	Permanent bool // true when Err was classified permanent (chain advanced)
	Skipped   bool // true when the channel had no resolved address
}

// ResolveFunc resolves a recipient address for a channel. ok=false means the
// recipient has no address for this channel (skip it and try the next). A
// non-nil error is a hard failure that aborts the whole delivery (e.g. a
// malformed stored account) — it is returned to the caller unchanged.
type ResolveFunc func(ch const4notificator.ChannelID) (addr RecipientAddress, ok bool, err error)

// RenderFunc renders the message for a channel+address. A non-nil error aborts
// the whole delivery (a registrant that claims a channel must be able to render it).
type RenderFunc func(ch const4notificator.ChannelID, addr RecipientAddress) (RenderedMessage, error)

// SenderFunc looks up the ChannelSender for a channel.
type SenderFunc func(ch const4notificator.ChannelID) (ChannelSender, bool)

// Deliver drives one notification through an ordered channel chain, applying the
// fallback semantics from the notifications-convergence design (§2.4):
//
//   - a channel with no resolved address is skipped (try the next);
//   - the first channel that succeeds ends delivery (delivered=true);
//   - a PERMANENT send error advances to the next channel in the chain;
//   - a TRANSIENT send error stops and is returned so Cloud Tasks task-level
//     retry re-runs the whole attempt (the chain is NOT advanced — retrying the
//     same channel is the right move for a transient fault);
//   - a resolve or render error is a hard failure returned unchanged.
//
// outcomes always reflects every channel actually attempted, in order, so the
// caller can persist a per-channel Deliveries map.
func Deliver(
	ctx context.Context,
	chain []const4notificator.ChannelID,
	resolve ResolveFunc,
	render RenderFunc,
	getSender SenderFunc,
) (outcomes []DeliveryOutcome, delivered bool, err error) {
	for _, ch := range chain {
		var addr RecipientAddress
		var ok bool
		if addr, ok, err = resolve(ch); err != nil {
			return outcomes, false, err
		}
		if !ok {
			outcomes = append(outcomes, DeliveryOutcome{Channel: ch, Skipped: true})
			continue
		}

		var msg RenderedMessage
		if msg, err = render(ch, addr); err != nil {
			return outcomes, false, err
		}

		sender, hasSender := getSender(ch)
		if !hasSender {
			// No adapter configured for a declared channel: treat as permanent
			// so the chain advances rather than getting stuck retrying a channel
			// that can never send.
			outcomes = append(outcomes, DeliveryOutcome{
				Channel:   ch,
				Err:       fmt.Errorf("no sender registered for channel %q", ch),
				Permanent: true,
			})
			continue
		}

		var receipt Receipt
		receipt, sendErr := sender.Send(ctx, addr, msg)
		if sendErr == nil {
			outcomes = append(outcomes, DeliveryOutcome{Channel: ch, Receipt: receipt})
			return outcomes, true, nil
		}
		if IsPermanent(sendErr) {
			outcomes = append(outcomes, DeliveryOutcome{Channel: ch, Err: sendErr, Permanent: true})
			continue
		}
		// Transient: stop and let Cloud Tasks retry the whole attempt.
		outcomes = append(outcomes, DeliveryOutcome{Channel: ch, Err: sendErr})
		return outcomes, false, sendErr
	}
	return outcomes, false, nil
}
