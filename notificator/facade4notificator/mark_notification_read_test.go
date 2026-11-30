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

// contextWithDB returns an isolated context-scoped DB for a test.
func contextWithDB(t *testing.T, db dal.DB) context.Context {
	t.Helper()
	return facade.WithSneatDB(context.Background(), db)
}

// stubIsSpaceMember overrides the membership seam so the authZ decision is asserted
// without seeding a full space record.
func stubIsSpaceMember(t *testing.T, member bool, err error) {
	t.Helper()
	orig := isSpaceMemberFunc
	isSpaceMemberFunc = func(context.Context, dal.DB, string, string) (bool, error) { return member, err }
	t.Cleanup(func() { isSpaceMemberFunc = orig })
}

func seedItem(t *testing.T, db dal.DB, item inbox4notificator.InboxItem) string {
	t.Helper()
	if item.Body == "" {
		item.Body = "hello"
	}
	id, err := inbox4notificator.SaveItem(context.Background(), db, item)
	if err != nil {
		t.Fatalf("seed SaveItem: %v", err)
	}
	return id
}

// (B) mark-read sets the flag for the authorized user (user-level doc).
func TestMarkNotificationRead_UserLevel_OK(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := contextWithDB(t, db)

	id := seedItem(t, db, inbox4notificator.InboxItem{
		Extension: "eventius", SubjectKind: "happening", SubjectID: "h1", EventID: "e1", UserID: "u1",
	})

	if err := MarkNotificationRead(ctx, "u1", MarkNotificationReadRequest{ID: id}); err != nil {
		t.Fatalf("MarkNotificationRead: %v", err)
	}

	item, found, err := inbox4notificator.Load(ctx, db, inbox4notificator.Scope{UserID: "u1"}, id)
	if err != nil || !found {
		t.Fatalf("Load: found=%v err=%v", found, err)
	}
	if !item.IsRead || item.ReadAt.IsZero() {
		t.Fatalf("item not marked read: %+v", item)
	}
}

// (B) mark-read for a user-level doc is ALWAYS scoped to the CALLER's own userID,
// so caller u2 can never address another user's inbox — the security property that
// makes user-level mark-read safe. Asserted on the RESOLVED SCOPE (not a DB
// round-trip) because dalgo2memory flattens same-leaf-id docs across parents, which
// would mask cross-user isolation that production Firestore actually enforces by path.
func TestMarkNotificationRead_UserLevel_ScopesToCallerNotTarget(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	var gotScope inbox4notificator.Scope
	orig := markReadFunc
	markReadFunc = func(_ context.Context, _ dal.DB, scope inbox4notificator.Scope, _ string) error {
		gotScope = scope
		return nil
	}
	t.Cleanup(func() { markReadFunc = orig })

	// u2 marks a user-level notification (no spaceID) whose id belongs to u1's inbox.
	if err := MarkNotificationRead(ctx, "u2", MarkNotificationReadRequest{ID: "eventius.happening.h1.e1"}); err != nil {
		t.Fatalf("MarkNotificationRead: %v", err)
	}
	// The facade MUST scope to u2 (the caller), never to the referenced doc's owner.
	if gotScope.UserID != "u2" {
		t.Fatalf("user-level mark-read must scope to caller u2, got scope %+v", gotScope)
	}
	if gotScope.SpaceID != "" {
		t.Fatalf("user-level mark-read must not carry a spaceID, got scope %+v", gotScope)
	}
}

// (B) mark-read sets the flag for a space MEMBER (space-scoped doc).
func TestMarkNotificationRead_SpaceScoped_MemberOK(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := contextWithDB(t, db)
	stubIsSpaceMember(t, true, nil)

	id := seedItem(t, db, inbox4notificator.InboxItem{
		Extension: "eventius", SubjectKind: "happening", SubjectID: "h1", EventID: "e1", SpaceID: "space1",
	})

	if err := MarkNotificationRead(ctx, "u1", MarkNotificationReadRequest{ID: id, SpaceID: "space1"}); err != nil {
		t.Fatalf("MarkNotificationRead (member): %v", err)
	}

	item, found, err := inbox4notificator.Load(ctx, db, inbox4notificator.Scope{SpaceID: "space1"}, id)
	if err != nil || !found {
		t.Fatalf("Load: found=%v err=%v", found, err)
	}
	if !item.IsRead {
		t.Fatalf("space-scoped item not marked read: %+v", item)
	}
}

// (B) mark-read REJECTED (forbidden) for a non-member on a space-scoped doc.
func TestMarkNotificationRead_SpaceScoped_NonMemberForbidden(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := contextWithDB(t, db)
	stubIsSpaceMember(t, false, nil)

	id := seedItem(t, db, inbox4notificator.InboxItem{
		Extension: "eventius", SubjectKind: "happening", SubjectID: "h1", EventID: "e1", SpaceID: "space1",
	})

	err := MarkNotificationRead(ctx, "intruder", MarkNotificationReadRequest{ID: id, SpaceID: "space1"})
	if !errors.Is(err, facade.ErrForbidden) {
		t.Fatalf("expected ErrForbidden for non-member, got %v", err)
	}

	// The doc must remain unread.
	item, found, lErr := inbox4notificator.Load(ctx, db, inbox4notificator.Scope{SpaceID: "space1"}, id)
	if lErr != nil || !found {
		t.Fatalf("Load: found=%v err=%v", found, lErr)
	}
	if item.IsRead {
		t.Fatalf("non-member marked a space doc read — authZ bypass: %+v", item)
	}
}

func TestMarkNotificationRead_Validation(t *testing.T) {
	ctx := contextWithDB(t, sneatcoretesting.NewMemoryDB())

	if err := MarkNotificationRead(ctx, "u1", MarkNotificationReadRequest{}); err == nil {
		t.Fatal("expected validation error for missing id")
	}
	if err := MarkNotificationRead(ctx, "", MarkNotificationReadRequest{ID: "x"}); !errors.Is(err, facade.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for empty userID, got %v", err)
	}
}
