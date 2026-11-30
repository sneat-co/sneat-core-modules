package inbox4notificator

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
)

func newItem() InboxItem {
	return InboxItem{
		Extension:   "debtus",
		SubjectKind: "transfer",
		SubjectID:   "tr1",
		EventID:     "received",
		Body:        "You received $10",
		Title:       "Transfer received",
	}
}

func TestDocID(t *testing.T) {
	item := newItem()
	if got, want := item.DocID(), "debtus.transfer.tr1.received"; got != want {
		t.Fatalf("DocID() = %q, want %q", got, want)
	}
	// A slash in any part must be sanitized (Firestore doc IDs cannot contain '/').
	if got := DocID("a/b", "c", "d", "e"); got != "a_b.c.d.e" {
		t.Fatalf("DocID with slash = %q, want a_b.c.d.e", got)
	}
}

// The dual-path assertion is on the fully-qualified KEY the store builds. (The
// in-memory adapter keys collections by leaf name only, ignoring parent path, so
// a round-trip Get can't distinguish the two paths — the key string can.)
func TestSaveItem_SpaceScoped_LandsUnderSpacesPath(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()

	item := newItem()
	item.SpaceID = "space1"
	id, err := SaveItem(ctx, db, item)
	if err != nil {
		t.Fatalf("SaveItem: %v", err)
	}

	key, err := Scope{SpaceID: "space1"}.key(id)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	parent := key.Parent()
	if key.Collection() != "notifications" || key.ID != id {
		t.Fatalf("space-scoped leaf = %s/%v, want notifications/%s", key.Collection(), key.ID, id)
	}
	if parent == nil || parent.Collection() != "spaces" || parent.ID != "space1" {
		t.Fatalf("space-scoped parent = %v, want spaces/space1", parent)
	}
	// And it round-trips via the store's own scope.
	if _, found, lErr := Load(ctx, db, Scope{SpaceID: "space1"}, id); lErr != nil || !found {
		t.Fatalf("space-scoped Load: found=%v err=%v", found, lErr)
	}
}

func TestSaveItem_UserLevel_LandsUnderUsersPath(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()

	item := newItem()
	item.UserID = "user1"
	id, err := SaveItem(ctx, db, item)
	if err != nil {
		t.Fatalf("SaveItem: %v", err)
	}

	key, err := Scope{UserID: "user1"}.key(id)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	parent := key.Parent()
	if key.Collection() != "notifications" || key.ID != id {
		t.Fatalf("user-level leaf = %s/%v, want notifications/%s", key.Collection(), key.ID, id)
	}
	if parent == nil || parent.Collection() != "users" || parent.ID != "user1" {
		t.Fatalf("user-level parent = %v, want users/user1", parent)
	}
	if _, found, lErr := Load(ctx, db, Scope{UserID: "user1"}, id); lErr != nil || !found {
		t.Fatalf("user-level Load: found=%v err=%v", found, lErr)
	}
}

func TestSaveItem_Idempotent_ReSendUpdatesNotDuplicates(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()

	item := newItem()
	item.UserID = "user1"
	id1, err := SaveItem(ctx, db, item)
	if err != nil {
		t.Fatalf("first SaveItem: %v", err)
	}

	// Mark it read, then re-send the same event with a changed body.
	scope := Scope{UserID: "user1"}
	if err = MarkRead(ctx, db, scope, id1); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}

	item2 := newItem()
	item2.UserID = "user1"
	item2.Body = "You received $10 (updated)"
	id2, err := SaveItem(ctx, db, item2)
	if err != nil {
		t.Fatalf("second SaveItem: %v", err)
	}
	if id1 != id2 {
		t.Fatalf("re-send must reuse the same doc id: %q vs %q", id1, id2)
	}

	// Exactly one doc, with the updated body, and the read flag preserved (a retry
	// must not resurface an already-read item).
	items, err := List(ctx, db, scope, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("expected exactly 1 inbox item after re-send, got %d", len(items))
	}
	got := items[0].Item
	if got.Body != "You received $10 (updated)" {
		t.Fatalf("re-send must update body, got %q", got.Body)
	}
	if !got.IsRead {
		t.Fatal("re-send must preserve the read flag (idempotent, not a resurface)")
	}
}

func TestMarkRead_FlipsFlag(t *testing.T) {
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())
	ctx := context.Background()

	item := newItem()
	item.UserID = "user1"
	id, err := SaveItem(ctx, db, item)
	if err != nil {
		t.Fatalf("SaveItem: %v", err)
	}
	scope := Scope{UserID: "user1"}

	loaded, found, err := Load(ctx, db, scope, id)
	if err != nil || !found {
		t.Fatalf("Load: found=%v err=%v", found, err)
	}
	if loaded.IsRead {
		t.Fatal("new item must be unread")
	}

	before := time.Now()
	if err = MarkRead(ctx, db, scope, id); err != nil {
		t.Fatalf("MarkRead: %v", err)
	}
	loaded, found, err = Load(ctx, db, scope, id)
	if err != nil || !found {
		t.Fatalf("Load after MarkRead: found=%v err=%v", found, err)
	}
	if !loaded.IsRead {
		t.Fatal("MarkRead must set IsRead=true")
	}
	if loaded.ReadAt.Before(before) {
		t.Fatalf("MarkRead must stamp ReadAt (got %v, before=%v)", loaded.ReadAt, before)
	}
}

func TestScope_Validate(t *testing.T) {
	if err := (Scope{}).Validate(); err == nil {
		t.Fatal("empty scope must be invalid")
	}
	if err := (Scope{UserID: "u", SpaceID: "s"}).Validate(); err == nil {
		t.Fatal("both user and space must be invalid")
	}
	if err := (Scope{UserID: "u"}).Validate(); err != nil {
		t.Fatalf("user-only scope must be valid: %v", err)
	}
	if err := (Scope{SpaceID: "s"}).Validate(); err != nil {
		t.Fatalf("space-only scope must be valid: %v", err)
	}
}

func TestInboxItem_Validate(t *testing.T) {
	valid := newItem()
	valid.UserID = "user1"
	valid.CreatedAt = time.Now()
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid item rejected: %v", err)
	}

	noScope := valid
	noScope.UserID = ""
	if err := noScope.Validate(); err == nil {
		t.Fatal("item with no scope must be invalid")
	}

	bothScope := valid
	bothScope.SpaceID = "s"
	if err := bothScope.Validate(); err == nil {
		t.Fatal("item with both scopes must be invalid")
	}

	noBody := valid
	noBody.Body = ""
	if err := noBody.Validate(); err == nil {
		t.Fatal("item with no body must be invalid")
	}
}
