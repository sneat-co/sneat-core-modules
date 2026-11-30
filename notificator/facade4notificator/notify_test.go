package facade4notificator

import (
	"context"
	"errors"
	"sort"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/channels4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/const4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/entries4notificator"
	"github.com/sneat-co/sneat-core-modules/notificator/extensions4notificator"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// registerTestSpec registers a minimal Telegram+Email NotificationTypeSpec for a
// test extension so Notify's "type must be registered" gate is satisfied.
// Registration is process-global and cannot be undone, so callers pass a unique
// extID per test.
func registerTestSpec(extID coretypes.ExtID) {
	extensions4notificator.RegisterNotificationType(extID, extensions4notificator.NotificationTypeSpec{
		DefaultChannels: []const4notificator.ChannelID{const4notificator.ChannelTelegram},
		FallbackChain:   []const4notificator.ChannelID{const4notificator.ChannelEmail},
		Render: func(_ context.Context, rc extensions4notificator.RenderContext) (channels4notificator.RenderedMessage, error) {
			return channels4notificator.RenderedMessage{Text: "test"}, nil
		},
	})
}

// stubAddNotification replaces the addNotificationFunc seam with a recorder.
func stubAddNotification(t *testing.T) *[]AddNotificationRequest {
	t.Helper()
	var got []AddNotificationRequest
	orig := addNotificationFunc
	addNotificationFunc = func(_ context.Context, _ *Service, r AddNotificationRequest) (entries4notificator.NotificatorUserEntry, error) {
		got = append(got, r)
		return entries4notificator.NotificatorUserEntry{}, nil
	}
	t.Cleanup(func() { addNotificationFunc = orig })
	return &got
}

// stubSpaceMembers replaces the getSpaceMemberUserIDs seam.
func stubSpaceMembers(t *testing.T, members []string, err error) {
	t.Helper()
	orig := getSpaceMemberUserIDs
	getSpaceMemberUserIDs = func(context.Context, dal.DB, string) ([]string, error) { return members, err }
	t.Cleanup(func() { getSpaceMemberUserIDs = orig })
}

func TestNotification_Validate(t *testing.T) {
	base := Notification{Extension: "ext", SubjectKind: "k", SubjectID: "s", EventID: "e", UserID: "u1"}
	cases := []struct {
		name    string
		mutate  func(*Notification)
		wantErr bool
	}{
		{"valid user", func(*Notification) {}, false},
		{"valid space", func(n *Notification) { n.UserID = ""; n.SpaceID = "sp1" }, false},
		{"missing extension", func(n *Notification) { n.Extension = "" }, true},
		{"missing subjectKind", func(n *Notification) { n.SubjectKind = "" }, true},
		{"missing subjectID", func(n *Notification) { n.SubjectID = "" }, true},
		{"missing eventID", func(n *Notification) { n.EventID = "" }, true},
		{"neither recipient", func(n *Notification) { n.UserID = "" }, true},
		{"both recipients", func(n *Notification) { n.SpaceID = "sp1" }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n := base
			tc.mutate(&n)
			err := n.Validate()
			if tc.wantErr != (err != nil) {
				t.Fatalf("Validate() err=%v, wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestNotify_UnregisteredType_Errors(t *testing.T) {
	stubAddNotification(t)
	_, err := Notify(context.Background(), Notification{
		Extension: "totally-unregistered-ext", SubjectKind: "k", SubjectID: "s", EventID: "e", UserID: "u1",
	})
	if err == nil {
		t.Fatal("expected error for unregistered notification type, got nil")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
}

func TestNotify_SingleUser_EnqueuesOne(t *testing.T) {
	const extID = coretypes.ExtID("notify-test-single")
	registerTestSpec(extID)
	got := stubAddNotification(t)

	service := NewService(sneatcoretesting.NewMemoryDB())
	recipients, err := service.Notify(context.Background(), Notification{
		Extension: extID, SubjectKind: "happening", SubjectID: "h1", EventID: "rsvp-received",
		UserID: "host1", Params: map[string]any{"GuestName": "Alice"},
	})
	if err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if len(recipients) != 1 || recipients[0] != "host1" {
		t.Fatalf("recipients = %v, want [host1]", recipients)
	}
	if len(*got) != 1 {
		t.Fatalf("expected 1 AddNotification call, got %d", len(*got))
	}
	r := (*got)[0]
	if r.UserID != "host1" || r.Extension != extID || r.SubjectID != "h1" || r.EventID != "rsvp-received" {
		t.Fatalf("unexpected request: %+v", r)
	}
	if r.Params["GuestName"] != "Alice" {
		t.Fatalf("params not propagated: %+v", r.Params)
	}
	if r.CreatedOn == "" || r.CreateAt.IsZero() {
		t.Fatalf("required metadata not set: %+v", r)
	}
}

func TestNotify_SpaceFanout_ExcludesActor(t *testing.T) {
	const extID = coretypes.ExtID("notify-test-fanout")
	registerTestSpec(extID)
	service := NewService(sneatcoretesting.NewMemoryDB())
	got := stubAddNotification(t)
	stubSpaceMembers(t, []string{"m1", "m2", "actor", "m3"}, nil)

	recipients, err := service.Notify(context.Background(), Notification{
		Extension: extID, SubjectKind: "happening", SubjectID: "h1", EventID: "rsvp-received",
		SpaceID: "space1", ExcludeUserIDs: []string{"actor"},
	})
	if err != nil {
		t.Fatalf("Notify: %v", err)
	}
	sort.Strings(recipients)
	want := []string{"m1", "m2", "m3"}
	if len(recipients) != len(want) {
		t.Fatalf("recipients = %v, want %v", recipients, want)
	}
	for i := range want {
		if recipients[i] != want[i] {
			t.Fatalf("recipients = %v, want %v", recipients, want)
		}
	}
	if len(*got) != 3 {
		t.Fatalf("expected 3 AddNotification calls, got %d", len(*got))
	}
	for _, r := range *got {
		if r.UserID == "actor" {
			t.Fatal("excluded actor was notified")
		}
	}
}

func TestNotify_SpaceFanout_ResolveError(t *testing.T) {
	const extID = coretypes.ExtID("notify-test-fanout-err")
	registerTestSpec(extID)
	service := NewService(sneatcoretesting.NewMemoryDB())
	stubAddNotification(t)
	stubSpaceMembers(t, nil, errors.New("boom"))

	_, err := service.Notify(context.Background(), Notification{
		Extension: extID, SubjectKind: "happening", SubjectID: "h1", EventID: "rsvp-received",
		SpaceID: "space1",
	})
	if err == nil {
		t.Fatal("expected error when member resolution fails")
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
}

// TestNotify_Dedup_RepeatIsNoOp exercises the real AddNotification path against an
// in-memory DB: two Notify calls with the same {Extension,SubjectKind,SubjectID,
// EventID} tree key must not re-create the event (the second call's Params must
// NOT overwrite the first's), proving the dedup guarantee (design §2.1).
func TestNotify_Dedup_RepeatIsNoOp(t *testing.T) {
	const extID = coretypes.ExtID("notify-test-dedup")
	registerTestSpec(extID)
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	setupDelayers(t)

	n := Notification{
		Extension: extID, SubjectKind: "happening", SubjectID: "h1", EventID: "rsvp-received",
		UserID: "host1", Params: map[string]any{"attempt": "first"},
	}
	if _, err := Notify(ctx, n); err != nil {
		t.Fatalf("first Notify: %v", err)
	}
	n2 := n
	n2.Params = map[string]any{"attempt": "second"}
	if _, err := Notify(ctx, n2); err != nil {
		t.Fatalf("second Notify: %v", err)
	}

	entry := entries4notificator.NewNotificatorUserEntry("host1")
	if err := db.Get(ctx, entry.Record); err != nil {
		t.Fatalf("get record: %v", err)
	}
	subject := entry.Data.Extensions[string(extID)]["happening"]["h1"]
	if len(subject) != 1 {
		t.Fatalf("expected exactly 1 event under subject, got %d: %+v", len(subject), subject)
	}
	event := subject["rsvp-received"]
	if event == nil {
		t.Fatalf("event not found under EventID key: %+v", subject)
		return // unreachable: t.Fatal stops the test; explicit for staticcheck SA5011
	}
	if got := event.Params["attempt"]; got != "first" {
		t.Fatalf("dedup failed: event was re-created, Params[attempt]=%v, want 'first'", got)
	}
}
