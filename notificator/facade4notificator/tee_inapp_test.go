package facade4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/prefs4notificator"
)

// --- test seams ---------------------------------------------------------------

// recordingWriter is a fake channels4notificator.InboxWriter that records the
// items it was asked to persist (so a tee that "writes an inbox doc" is observable
// without a DB), and can be told to return an error to prove best-effort.
type recordingWriter struct {
	saved []inbox4notificator.InboxItem
	err   error
}

func (w *recordingWriter) Save(_ context.Context, item inbox4notificator.InboxItem) (string, error) {
	if w.err != nil {
		return "", w.err
	}
	w.saved = append(w.saved, item)
	return item.DocID(), nil
}

// recordingSender records which channels it was asked to send on (to prove the tee
// only ever touches the in-app channel — additivity).
type recordingSender struct {
	ch   const4notificator.ChannelID
	sent []const4notificator.ChannelID
}

func (s *recordingSender) Channel() const4notificator.ChannelID { return s.ch }
func (s *recordingSender) Send(context.Context, channels4notificator.RecipientAddress, channels4notificator.RenderedMessage) (channels4notificator.Receipt, error) {
	s.sent = append(s.sent, s.ch)
	return channels4notificator.Receipt{MessageID: "ok"}, nil
}

func teeArgs() extensions4notificator.UserNotificationArgs {
	return extensions4notificator.UserNotificationArgs{
		ExtID: "eventius", SubjType: "happening", SubjID: "h1", EventID: "rsvp:u2",
	}
}

// inAppResolve resolves the in-app address exactly as the production resolver does.
func inAppResolve(userID, spaceID string, args extensions4notificator.UserNotificationArgs) channels4notificator.ResolveFunc {
	return func(ch const4notificator.ChannelID) (channels4notificator.RecipientAddress, bool, error) {
		return channels4notificator.RecipientAddress{
			Channel: ch, UserID: userID, SpaceID: spaceID,
			Extension: args.ExtID, SubjectKind: args.SubjType, SubjectID: args.SubjID, EventID: args.EventID,
		}, true, nil
	}
}

func okRender(text string) channels4notificator.RenderFunc {
	return func(const4notificator.ChannelID, channels4notificator.RecipientAddress) (channels4notificator.RenderedMessage, error) {
		return channels4notificator.RenderedMessage{Text: text}, nil
	}
}

func inAppGetSender(w channels4notificator.InboxWriter) channels4notificator.SenderFunc {
	sender := channels4notificator.NewInAppSender(w)
	return func(ch const4notificator.ChannelID) (channels4notificator.ChannelSender, bool) {
		if ch == const4notificator.ChannelInApp {
			return sender, true
		}
		return nil, false
	}
}

// --- tests --------------------------------------------------------------------

// (A) tee writes an inbox doc for a type that renders in-app.
func TestTeeInAppInbox_WritesInboxDoc(t *testing.T) {
	args := teeArgs()
	w := &recordingWriter{}
	teeInAppInbox(context.Background(), prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "space1", args), okRender("You have a new RSVP"), inAppGetSender(w), "u1", args)

	if len(w.saved) != 1 {
		t.Fatalf("expected 1 inbox doc written, got %d", len(w.saved))
	}
	got := w.saved[0]
	if got.SpaceID != "space1" || got.Extension != "eventius" || got.EventID != "rsvp:u2" {
		t.Fatalf("unexpected inbox item written: %+v", got)
	}
	if got.Body != "You have a new RSVP" {
		t.Fatalf("unexpected body: %q", got.Body)
	}
}

// (A) tee SKIPPED when the recipient opted the in-app channel out in prefs.
func TestTeeInAppInbox_SkippedWhenInAppOptedOut(t *testing.T) {
	args := teeArgs()
	w := &recordingWriter{}
	prefs := prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelInApp},
	}
	teeInAppInbox(context.Background(), prefs,
		inAppResolve("u1", "", args), okRender("hi"), inAppGetSender(w), "u1", args)

	if len(w.saved) != 0 {
		t.Fatalf("expected no inbox doc when in-app opted out, got %d", len(w.saved))
	}
}

// A user who disabled a DIFFERENT channel (e.g. email) still gets the in-app tee.
func TestTeeInAppInbox_NotSkippedWhenOtherChannelOptedOut(t *testing.T) {
	args := teeArgs()
	w := &recordingWriter{}
	prefs := prefs4notificator.NotificationPreferences{
		DisabledChannels: []const4notificator.ChannelID{const4notificator.ChannelEmail},
	}
	teeInAppInbox(context.Background(), prefs,
		inAppResolve("u1", "", args), okRender("hi"), inAppGetSender(w), "u1", args)

	if len(w.saved) != 1 {
		t.Fatalf("expected in-app tee despite email opt-out, got %d writes", len(w.saved))
	}
}

// (A) tee SKIPPED (no error, no write) for a type that can't render in-app.
func TestTeeInAppInbox_SkippedWhenRenderUnsupported(t *testing.T) {
	args := teeArgs()
	w := &recordingWriter{}
	unsupportedRender := func(const4notificator.ChannelID, channels4notificator.RecipientAddress) (channels4notificator.RenderedMessage, error) {
		return channels4notificator.RenderedMessage{}, errors.New("legacy registration supports only the telegram channel")
	}
	// Must not panic, must not write.
	teeInAppInbox(context.Background(), prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "", args), unsupportedRender, inAppGetSender(w), "u1", args)

	if len(w.saved) != 0 {
		t.Fatalf("expected no inbox doc when in-app render unsupported, got %d", len(w.saved))
	}
}

// (A) tee is best-effort: a write failure never panics/propagates.
func TestTeeInAppInbox_WriteFailureSwallowed(t *testing.T) {
	args := teeArgs()
	w := &recordingWriter{err: errors.New("firestore unavailable")}
	// Must return normally (no panic, no propagation) — the alerting chain runs next.
	teeInAppInbox(context.Background(), prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "", args), okRender("hi"), inAppGetSender(w), "u1", args)
}

// (A) tee only ever sends on the in-app channel — it never touches other channels,
// proving it is additive to (not part of) the alerting chain.
func TestTeeInAppInbox_OnlyTouchesInAppChannel(t *testing.T) {
	args := teeArgs()
	rec := &recordingSender{ch: const4notificator.ChannelInApp}
	getSender := func(ch const4notificator.ChannelID) (channels4notificator.ChannelSender, bool) {
		if ch == const4notificator.ChannelInApp {
			return rec, true
		}
		t.Fatalf("tee requested a non-in-app sender: %q", ch)
		return nil, false
	}
	teeInAppInbox(context.Background(), prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "", args), okRender("hi"), getSender, "u1", args)

	if len(rec.sent) != 1 || rec.sent[0] != const4notificator.ChannelInApp {
		t.Fatalf("tee sent on channels %v, want [in-app] only", rec.sent)
	}
}

// (A) idempotent re-tee: a retry re-tees the SAME doc (Set-not-Add) and preserves
// CreatedAt + read state (no double-count, no resurfacing an already-read item).
func TestTeeInAppInbox_IdempotentReTee(t *testing.T) {
	ctx := context.Background()
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	args := teeArgs()
	writer := memWriter{db: db}
	getSender := inAppGetSender(writer)
	scope := inbox4notificator.Scope{SpaceID: "space1"}

	// First tee writes the doc.
	teeInAppInbox(ctx, prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "space1", args), okRender("v1"), getSender, "u1", args)

	first, found, err := inbox4notificator.Load(ctx, db, scope, inbox4notificator.DocID("eventius", "happening", "h1", "rsvp:u2"))
	if err != nil || !found {
		t.Fatalf("after first tee: found=%v err=%v", found, err)
	}

	// Mark it read (simulate the user reading it).
	if err = inbox4notificator.MarkRead(ctx, db, scope, first.DocID()); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	// A Cloud Tasks retry re-tees the same event.
	teeInAppInbox(ctx, prefs4notificator.NotificationPreferences{},
		inAppResolve("u1", "space1", args), okRender("v2"), getSender, "u1", args)

	after, found, err := inbox4notificator.Load(ctx, db, scope, first.DocID())
	if err != nil || !found {
		t.Fatalf("after re-tee: found=%v err=%v", found, err)
	}
	if !after.IsRead {
		t.Fatalf("re-tee resurfaced an already-read item (IsRead=false)")
	}
	if !after.CreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("re-tee changed CreatedAt: %v -> %v", first.CreatedAt, after.CreatedAt)
	}

	// Exactly one doc exists (no duplicate/double-count).
	items, err := inbox4notificator.List(ctx, db, scope, 100)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("re-tee produced %d docs, want 1", len(items))
	}
}

// memWriter persists via the real inbox4notificator store against an in-memory DB.
type memWriter struct{ db dal.DB }

func (w memWriter) Save(ctx context.Context, item inbox4notificator.InboxItem) (string, error) {
	return inbox4notificator.SaveItem(ctx, w.db, item)
}
