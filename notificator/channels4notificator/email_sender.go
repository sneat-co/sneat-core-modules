package channels4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/auth/models4auth"
	"github.com/sneat-co/sneat-core-modules/emailing"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
)

// DefaultEmailFrom is the fallback From address used when an EmailSender has no
// explicit From configured. Matches the sender already used by the emailing
// pipeline's confirmation emails.
const DefaultEmailFrom = "Alex @ Sneat.app <alex@debtusbot.io>"

// EmailSender is the email channel adapter (design Phase 2). It wraps the
// EXISTING, already-built queued pipeline
// sneat-core-modules/emailing.CreateEmailRecordAndQueueForSending — inserting an
// Email record (status "queued") and enqueuing a Cloud Task on the "emailing"
// queue. Actual SES send + retry + common4all templating happen inside that
// pipeline, so this adapter is a thin, queue-first wrapper.
//
// Because delivery is queued, the only errors visible here are transient
// enqueue/DB failures, which are returned to the caller for its retry policy. A
// hard bounce is detected asynchronously inside the emailing pipeline, out of
// this adapter's view; the adapter therefore does not classify permanent email
// errors at Notify time.
type EmailSender struct {
	// From is the sender address; defaults to DefaultEmailFrom when empty.
	From string

	// queueEmail is a seam for tests; defaults to the real queued pipeline.
	queueEmail func(ctx context.Context, e *models4auth.EmailData) (string, error)
}

// NewEmailSender returns an EmailSender wired to the real emailing pipeline.
func NewEmailSender(from string) *EmailSender {
	return &EmailSender{From: from}
}

func (s *EmailSender) Channel() const4notificator.ChannelID { return const4notificator.ChannelEmail }

var createEmailRecordAndQueueForSending = emailing.CreateEmailRecordAndQueueForSending

func (s *EmailSender) enqueue(ctx context.Context, e *models4auth.EmailData) (string, error) {
	if s.queueEmail != nil {
		return s.queueEmail(ctx, e)
	}
	return createEmailRecordAndQueueForSending(ctx, e)
}

// Send queues an email for the resolved recipient address. The returned Receipt
// carries the Email record ID (the SES message ID is only known later, inside
// the queued pipeline).
func (s *EmailSender) Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error) {
	if addr.Address == "" {
		// No address should normally reach here (the resolver skips channels
		// without an address), but guard defensively and treat as permanent so a
		// fallback channel is tried rather than retrying forever.
		return Receipt{}, Permanent(fmt.Errorf("email address is empty"))
	}
	from := s.From
	if from == "" {
		from = DefaultEmailFrom
	}
	subject := msg.Subject
	if subject == "" {
		// emailing.EmailData.Validate requires a non-empty subject.
		subject = msg.Text
	}
	emailData := &models4auth.EmailData{
		From:     from,
		To:       addr.Address,
		Subject:  subject,
		BodyText: msg.Text,
		BodyHtml: msg.HTML,
	}
	id, err := s.enqueue(ctx, emailData)
	if err != nil {
		// Queue/DB failure is transient; the caller owns the retry policy.
		return Receipt{}, fmt.Errorf("failed to queue email for sending: %w", err)
	}
	return Receipt{MessageID: "email:" + id}, nil
}
