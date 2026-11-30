package facade4notificator

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/notificator/inbox4notificator"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// stubMarkAllRead overrides the bulk store seam so the authZ DECISION (resolved scope)
// is asserted without a DB round-trip — the same reason mark_notification_read_test uses
// markReadFunc (dalgo2memory flattens same-leaf-id docs across parents).
func stubMarkAllRead(t *testing.T, capScope *inbox4notificator.Scope, ret int, retErr error) {
	t.Helper()
	orig := markAllReadFunc
	markAllReadFunc = func(_ context.Context, _ dal.DB, scope inbox4notificator.Scope) (int, error) {
		if capScope != nil {
			*capScope = scope
		}
		return ret, retErr
	}
	t.Cleanup(func() { markAllReadFunc = orig })
}

// User-level bulk mark-read marks every unread item in the caller's own inbox.
func TestMarkAllNotificationsRead_UserLevel_OK(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := contextWithDB(t, db)

	for _, ev := range []string{"e1", "e2"} {
		seedItem(t, db, inbox4notificator.InboxItem{
			Extension: "eventius", SubjectKind: "happening", SubjectID: "h1", EventID: ev, UserID: "u1",
		})
	}

	if err := MarkAllNotificationsRead(ctx, "u1", MarkAllNotificationsReadRequest{}); err != nil {
		t.Fatalf("MarkAllNotificationsRead: %v", err)
	}

	items, err := inbox4notificator.List(ctx, db, inbox4notificator.Scope{UserID: "u1"}, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	for _, it := range items {
		if !it.Item.IsRead {
			t.Fatalf("item %s not marked read: %+v", it.ID, it.Item)
		}
	}
}

// AuthZ: user-level bulk mark-read is ALWAYS scoped to the CALLER's own userID, so a
// caller can never bulk-read another user's inbox. Asserted on the RESOLVED SCOPE (not
// a DB round-trip) — dalgo2memory flattens same-leaf-id docs across parents, masking
// cross-user isolation that production Firestore enforces by path.
func TestMarkAllNotificationsRead_UserLevel_ScopesToCaller(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	var gotScope inbox4notificator.Scope
	stubMarkAllRead(t, &gotScope, 0, nil)

	if err := MarkAllNotificationsRead(ctx, "u2", MarkAllNotificationsReadRequest{}); err != nil {
		t.Fatalf("MarkAllNotificationsRead: %v", err)
	}
	if gotScope.UserID != "u2" {
		t.Fatalf("user-level bulk mark-read must scope to caller u2, got scope %+v", gotScope)
	}
	if gotScope.SpaceID != "" {
		t.Fatalf("user-level bulk mark-read must not carry a spaceID, got scope %+v", gotScope)
	}
}

// Space-scoped bulk mark-read is allowed for a member and resolves to the space scope.
func TestMarkAllNotificationsRead_SpaceScoped_MemberOK(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())
	stubIsSpaceMember(t, true, nil)

	var gotScope inbox4notificator.Scope
	stubMarkAllRead(t, &gotScope, 3, nil)

	if err := MarkAllNotificationsRead(ctx, "u1", MarkAllNotificationsReadRequest{SpaceID: "space1"}); err != nil {
		t.Fatalf("MarkAllNotificationsRead (member): %v", err)
	}
	if gotScope.SpaceID != "space1" {
		t.Fatalf("space-scoped bulk mark-read must resolve to space1, got scope %+v", gotScope)
	}
	if gotScope.UserID != "" {
		t.Fatalf("space-scoped bulk mark-read must not carry a userID, got scope %+v", gotScope)
	}
}

// AuthZ: a non-member is rejected (forbidden) and the store seam is never reached.
func TestMarkAllNotificationsRead_SpaceScoped_NonMemberForbidden(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())
	stubIsSpaceMember(t, false, nil)

	called := false
	orig := markAllReadFunc
	markAllReadFunc = func(context.Context, dal.DB, inbox4notificator.Scope) (int, error) {
		called = true
		return 0, nil
	}
	t.Cleanup(func() { markAllReadFunc = orig })

	err := MarkAllNotificationsRead(ctx, "intruder", MarkAllNotificationsReadRequest{SpaceID: "space1"})
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-member, got %v", err)
	}
	if called {
		t.Fatal("non-member must not reach the bulk store write — authZ bypass")
	}
}

// An empty userID is rejected with ErrUnauthorized.
func TestMarkAllNotificationsRead_EmptyUserIDUnauthorized(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())
	if err := MarkAllNotificationsRead(ctx, "", MarkAllNotificationsReadRequest{}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for empty userID, got %v", err)
	}
}
