package channels4notificator

import (
	"context"
	"fmt"

	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/strongo/validation"
)

// InboxWriter is the persistence seam for the in-app channel: it writes one
// rendered inbox item to the dual-path store (space- or user-scoped, decided by
// the item's own scope) and returns the doc id. Injecting it keeps the sender
// testable (a fake writer) and lets the real writer resolve the DB from context
// at send time (the sender is registered at startup, before any request DB
// exists — design §2.4). Save must be idempotent (Set, not Add).
type InboxWriter interface {
	Save(ctx context.Context, item inbox4notificator.InboxItem) (id string, err error)
}

// InAppSender is the in-app inbox channel adapter implementing ChannelSender
// (design §2.4). Unlike Telegram/email/SMS it has no external transport: it
// "delivers" by writing an inbox document to our own Firestore via an InboxWriter,
// so it essentially always succeeds. The write is dual-path: a space-scoped
// notification (addr.SpaceID set) lands under /spaces/{spaceID}/notifications, a
// user-level one under /users/{userID}/notifications (design §2.6). The doc is
// keyed by the notification's dedup identity, so a retry updates the same item.
type InAppSender struct {
	// Writer persists the inbox item. When nil the sender is not configured and
	// every Send returns a TRANSIENT error (never panics), so a later fix + Cloud
	// Tasks retry can still deliver — matching SmsSender's not-configured stance.
	Writer InboxWriter
}

// NewInAppSender returns an InAppSender backed by the given writer.
func NewInAppSender(writer InboxWriter) *InAppSender { return &InAppSender{Writer: writer} }

func (s *InAppSender) Channel() const4notificator.ChannelID { return const4notificator.ChannelInApp }

// Send persists an inbox item rendered from msg (Subject→Title, Text→Body) and
// the recipient scope + source identity carried on addr. A missing scope or empty
// body is a permanent error (nothing a retry can fix — advance the fallback
// chain). A nil writer is transient (not configured). A validation error from the
// store is permanent; any other write error is transient (let Cloud Tasks retry
// our own Firestore write). On success returns Receipt{MessageID: <docID>}.
func (s *InAppSender) Send(ctx context.Context, addr RecipientAddress, msg RenderedMessage) (Receipt, error) {
	if addr.UserID == "" && addr.SpaceID == "" {
		return Receipt{}, Permanent(fmt.Errorf("in-app recipient scope is empty (neither userID nor spaceID)"))
	}
	if msg.Text == "" && msg.Subject == "" {
		return Receipt{}, Permanent(fmt.Errorf("in-app message has no body or subject to persist"))
	}
	if s.Writer == nil {
		// Not configured: transient so the notification is not lost.
		return Receipt{}, fmt.Errorf("in-app inbox writer is not configured")
	}
	// Recipient scope is EXACTLY ONE of SpaceID or UserID (InboxItem's user-xor-
	// space rule). The resolver carries BOTH the recipient userID and the routing
	// SpaceID on the address, so map them to the single scope the design mandates
	// (§2.6): a space-scoped event lands in the shared /spaces/{spaceID} inbox
	// (SpaceID only), otherwise in the recipient's /users/{userID} inbox.
	//
	// Fable refactoring: previously this copied BOTH addr.UserID and addr.SpaceID
	// onto the InboxItem, which failed InboxItem.Validate (mutually exclusive) for
	// every space-scoped notification. That path was never exercised (in-app was in
	// no delivery chain); the in-app "tee" now writes for every notification, so the
	// scope must be resolved to exactly one field here.
	item := inbox4notificator.InboxItem{
		Extension:   addr.Extension,
		SubjectKind: addr.SubjectKind,
		SubjectID:   addr.SubjectID,
		EventID:     addr.EventID,
		Title:       msg.Subject,
		Body:        msg.Text,
	}
	if addr.SpaceID != "" {
		item.SpaceID = addr.SpaceID
	} else {
		item.UserID = addr.UserID
	}
	id, err := s.Writer.Save(ctx, item)
	if err != nil {
		// A bad-request/validation error is permanent (the same input will always
		// fail); anything else (contention, unavailable) is transient.
		if isValidationError(err) {
			return Receipt{}, Permanent(err)
		}
		return Receipt{}, err
	}
	return Receipt{MessageID: id}, nil
}

// isValidationError reports whether err is a strongo/validation bad-input error,
// which the in-app channel treats as permanent (advance the chain) rather than
// transient (retry).
func isValidationError(err error) bool {
	return validation.IsBadRequestError(err) || validation.IsValidationError(err)
}
