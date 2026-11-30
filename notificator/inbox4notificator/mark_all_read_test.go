package inbox4notificator

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
)

// MarkAllRead flips every unread item in a scope and reports how many it changed.
func TestMarkAllRead_MarksEveryUnreadInScope(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	scope := Scope{UserID: "user1"}

	// Three distinct unread items for the same user (distinct dedup ids).
	for i, ev := range []string{"e1", "e2", "e3"} {
		item := newItem()
		item.UserID = "user1"
		item.EventID = ev
		item.SubjectID = "s"
		if _, err := SaveItem(ctx, db, item); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	marked, err := MarkAllRead(ctx, db, scope)
	if err != nil {
		t.Fatalf("MarkAllRead: %v", err)
	}
	if marked != 3 {
		t.Fatalf("MarkAllRead marked=%d, want 3", marked)
	}

	items, err := List(ctx, db, scope, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(items))
	}
	for _, it := range items {
		if !it.Item.IsRead || it.Item.ReadAt.IsZero() {
			t.Fatalf("item %s not marked read: %+v", it.ID, it.Item)
		}
	}
}

// MarkAllRead is idempotent: a second call marks nothing new and does not error, and
// an already-read item is left untouched (its ReadAt is preserved).
func TestMarkAllRead_IdempotentAndSkipsAlreadyRead(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	scope := Scope{UserID: "user1"}

	item := newItem()
	item.UserID = "user1"
	id, err := SaveItem(ctx, db, item)
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Pre-mark it read and capture ReadAt.
	if err = MarkRead(ctx, db, scope, id); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	loaded, _, err := Load(ctx, db, scope, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	firstReadAt := loaded.ReadAt

	// Add one more, unread.
	item2 := newItem()
	item2.UserID = "user1"
	item2.EventID = "e2"
	if _, err = SaveItem(ctx, db, item2); err != nil {
		t.Fatalf("seed 2: %v", err)
	}

	time.Sleep(time.Millisecond) // ensure a later clock reading is distinguishable
	marked, err := MarkAllRead(ctx, db, scope)
	if err != nil {
		t.Fatalf("MarkAllRead: %v", err)
	}
	if marked != 1 {
		t.Fatalf("MarkAllRead marked=%d, want 1 (only the unread one)", marked)
	}

	// The pre-read item must keep its original ReadAt (not re-stamped).
	loaded, _, err = Load(ctx, db, scope, id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !loaded.ReadAt.Equal(firstReadAt) {
		t.Fatalf("already-read item was re-stamped: was %v now %v", firstReadAt, loaded.ReadAt)
	}

	// A second bulk call is a no-op.
	marked, err = MarkAllRead(ctx, db, scope)
	if err != nil {
		t.Fatalf("second MarkAllRead: %v", err)
	}
	if marked != 0 {
		t.Fatalf("second MarkAllRead marked=%d, want 0", marked)
	}
}

// A missing/empty collection is a no-op, not an error.
func TestMarkAllRead_EmptyScopeIsNoOp(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	marked, err := MarkAllRead(ctx, db, Scope{UserID: "nobody"})
	if err != nil {
		t.Fatalf("MarkAllRead on empty scope: %v", err)
	}
	if marked != 0 {
		t.Fatalf("empty scope marked=%d, want 0", marked)
	}
}

// An invalid scope (neither user nor space) is rejected.
func TestMarkAllRead_InvalidScope(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()
	if _, err := MarkAllRead(ctx, db, Scope{}); err == nil {
		t.Fatal("MarkAllRead with empty scope must error")
	}
}
