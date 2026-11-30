package inbox4notificator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/adapters/dalgo2memory"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type mockTx struct {
	dal.ReadwriteTransaction
	getErr error
}

func (m mockTx) Get(ctx context.Context, record record.Record) error {
	if m.getErr != nil {
		return m.getErr
	}
	return m.ReadwriteTransaction.Get(ctx, record)
}

type mockDB struct {
	dal.DB
	txErr    error
	customTx func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
	getErr   error
	queryErr error
}

func (m mockDB) RunReadwriteTransaction(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	if m.txErr != nil {
		return m.txErr
	}
	return m.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if m.customTx != nil {
			tx = m.customTx(tx)
		}
		return f(ctx, tx)
	}, options...)
}

func (m mockDB) Get(ctx context.Context, record record.Record) error {
	if m.getErr != nil {
		return m.getErr
	}
	return m.DB.Get(ctx, record)
}

func (m mockDB) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if m.queryErr != nil {
		return nil, m.queryErr
	}
	return m.DB.ExecuteQueryToRecordsReader(ctx, query)
}

func TestStore_DBSpecificErrors(t *testing.T) {
	ctx, rawDB := sneatcoretesting.SetupMemoryDB(t)
	userScope := Scope{UserID: "u1"}
	validItem := InboxItem{
		Extension:   "ext",
		SubjectKind: "kind",
		SubjectID:   "id",
		EventID:     "ev1",
		Body:        "Hello",
		UserID:      "u1",
	}

	// SaveItem with txErr
	mdb := mockDB{DB: rawDB, txErr: errors.New("tx error")}
	if _, err := SaveItem(ctx, mdb, validItem); err == nil {
		t.Fatal("expected error from SaveItem on tx error")
	}

	// SaveItem with tx.Get error
	mdb = mockDB{
		DB: rawDB,
		customTx: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, getErr: errors.New("tx get failed")}
		},
	}
	if _, err := SaveItem(ctx, mdb, validItem); err == nil {
		t.Fatal("expected error from SaveItem on tx.Get error")
	}

	// Load with db.Get error
	mdb = mockDB{DB: rawDB, getErr: errors.New("db get error")}
	if _, _, err := Load(ctx, mdb, userScope, "id"); err == nil {
		t.Fatal("expected error from Load on db.Get error")
	}

	// List with query error
	mdb = mockDB{DB: rawDB, queryErr: errors.New("query error")}
	if _, err := List(ctx, mdb, userScope, 10); err == nil {
		t.Fatal("expected error from List on query error")
	}

	// MarkRead with tx.Get error
	mdb = mockDB{
		DB: rawDB,
		customTx: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, getErr: errors.New("tx get failed")}
		},
	}
	if err := MarkRead(ctx, mdb, userScope, "id"); err == nil {
		t.Fatal("expected error from MarkRead on tx.Get error")
	}

	// MarkRead on already read item (line 178-180: dbo.IsRead == true)
	id, err := SaveItem(ctx, rawDB, validItem)
	if err != nil {
		t.Fatalf("unexpected SaveItem error: %v", err)
	}
	if err := MarkRead(ctx, rawDB, userScope, id); err != nil {
		t.Fatalf("first MarkRead error: %v", err)
	}
	if err := MarkRead(ctx, rawDB, userScope, id); err != nil {
		t.Fatalf("second MarkRead (already read) error: %v", err)
	}

	// MarkAllRead with query error
	mdb = mockDB{DB: rawDB, queryErr: errors.New("query error")}
	if _, err := MarkAllRead(ctx, mdb, userScope); err == nil {
		t.Fatal("expected error from MarkAllRead on query error")
	}

	// MarkAllRead with items already read and unread
	item2 := validItem
	item2.EventID = "ev2"
	id2, err := SaveItem(ctx, rawDB, item2)
	if err != nil {
		t.Fatalf("failed to save item2: %v", err)
	}
	_ = id2
	marked, err := MarkAllRead(ctx, rawDB, userScope)
	if err != nil {
		t.Fatalf("MarkAllRead error: %v", err)
	}
	if marked != 1 {
		t.Fatalf("expected 1 marked read, got %d", marked)
	}

	// MarkAllRead with MarkRead failing
	item3 := validItem
	item3.EventID = "ev3"
	if _, err := SaveItem(ctx, rawDB, item3); err != nil {
		t.Fatalf("failed to save item3: %v", err)
	}
	mdb = mockDB{
		DB: rawDB,
		customTx: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
			return mockTx{ReadwriteTransaction: tx, getErr: errors.New("tx get failed")}
		},
	}
	if _, err := MarkAllRead(ctx, mdb, userScope); err == nil {
		t.Fatal("expected MarkAllRead to fail when MarkRead fails")
	}

	// SaveItem with scopeKey error
	origScopeKey := scopeKey
	t.Cleanup(func() { scopeKey = origScopeKey })
	scopeKey = func(s Scope, id string) (*record.Key, error) {
		return nil, errors.New("scopeKey failure")
	}
	if _, err := SaveItem(ctx, rawDB, validItem); err == nil {
		t.Fatal("expected SaveItem error when scopeKey fails")
	}
	scopeKey = origScopeKey

	// MarkAllRead with non-string key ID (line 215: continue)
	col, err := userScope.collectionRef()
	if err != nil {
		t.Fatalf("unexpected collectionRef err: %v", err)
	}
	nonStringKey := record.NewKeyWithParentAndID(col.Parent(), col.Name(), 9999)
	itemForIntKey := validItem
	itemForIntKey.EventID = "ev-int"
	itemForIntKey.CreatedAt = time.Now()
	intRec := record.NewRecordWithData(nonStringKey, &itemForIntKey)
	if err := rawDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, intRec)
	}); err != nil {
		t.Fatalf("unexpected rawDB.Set err: %v", err)
	}
	if _, err := MarkAllRead(ctx, rawDB, userScope); err != nil {
		t.Fatalf("unexpected MarkAllRead error with non-string key: %v", err)
	}
}

func TestInboxItem_ValidateExtraFields(t *testing.T) {
	valid := newItem()
	valid.UserID = "user1"
	valid.CreatedAt = time.Now()

	// Missing extension
	item := valid
	item.Extension = ""
	if err := item.Validate(); err == nil {
		t.Fatal("expected error for missing extension")
	}

	// Missing subjectKind
	item = valid
	item.SubjectKind = ""
	if err := item.Validate(); err == nil {
		t.Fatal("expected error for missing subjectKind")
	}

	// Missing subjectID
	item = valid
	item.SubjectID = ""
	if err := item.Validate(); err == nil {
		t.Fatal("expected error for missing subjectID")
	}

	// Missing eventID
	item = valid
	item.EventID = ""
	if err := item.Validate(); err == nil {
		t.Fatal("expected error for missing eventID")
	}
}

func TestScope_CollectionRefAndKey(t *testing.T) {
	// Space scope
	spaceScope := Scope{SpaceID: "space1"}
	col, err := spaceScope.collectionRef()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if col.Path() != "spaces/space1/notifications" {
		t.Errorf("unexpected path: %s", col.Path())
	}

	k, err := spaceScope.key("item1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if k.String() != "spaces/space1/notifications/item1" {
		t.Errorf("unexpected key: %s", k.String())
	}

	// Invalid scope
	invalidScope := Scope{}
	if _, err := invalidScope.collectionRef(); err == nil {
		t.Fatal("expected error from collectionRef on invalid scope")
	}
	if _, err := invalidScope.key("id"); err == nil {
		t.Fatal("expected error from key on invalid scope")
	}
}

func TestStore_ErrorPaths(t *testing.T) {
	ctx := context.Background()
	db := dalgo2memory.New(dalgo2memory.FirestoreProfile())

	// SaveItem invalid item
	_, err := SaveItem(ctx, db, InboxItem{})
	if err == nil {
		t.Fatal("expected error from SaveItem on invalid item")
	}

	// Load with invalid scope
	_, found, err := Load(ctx, db, Scope{}, "id")
	if found || err == nil {
		t.Fatal("expected error from Load on invalid scope")
	}

	// Load non-existent doc returns found=false, nil
	userScope := Scope{UserID: "user1"}
	_, found, err = Load(ctx, db, userScope, "non-existent")
	if found || err != nil {
		t.Fatalf("expected found=false, err=nil, got found=%v, err=%v", found, err)
	}

	// List with invalid scope
	_, err = List(ctx, db, Scope{}, 10)
	if err == nil {
		t.Fatal("expected error from List on invalid scope")
	}

	// List with limit <= 0
	items, err := List(ctx, db, userScope, -1)
	if err != nil {
		t.Fatalf("unexpected error from List: %v", err)
	}
	if len(items) != 0 {
		t.Errorf("expected 0 items, got %d", len(items))
	}

	// MarkRead with invalid scope
	err = MarkRead(ctx, db, Scope{}, "id")
	if err == nil {
		t.Fatal("expected error from MarkRead on invalid scope")
	}

	// MarkRead on missing doc -> returns nil
	err = MarkRead(ctx, db, userScope, "missing-doc")
	if err != nil {
		t.Fatalf("expected nil for missing doc in MarkRead, got %v", err)
	}

	// MarkAllRead with invalid scope
	_, err = MarkAllRead(ctx, db, Scope{})
	if err == nil {
		t.Fatal("expected error from MarkAllRead on invalid scope")
	}
}

func TestDefaultWriter(t *testing.T) {
	ctx, db := sneatcoretesting.SetupMemoryDB(t)
	writer := DefaultWriter{}

	// getSneatDB error
	origGetDB := getSneatDB
	t.Cleanup(func() { getSneatDB = origGetDB })
	getSneatDB = func(ctx context.Context) (dal.DB, error) {
		return nil, errors.New("db error")
	}

	_, err := writer.Save(ctx, InboxItem{})
	if err == nil || err.Error() != "db error" {
		t.Fatalf("expected db error, got %v", err)
	}

	// Success path
	getSneatDB = func(ctx context.Context) (dal.DB, error) {
		return db, nil
	}
	item := InboxItem{
		Extension:   "ext",
		SubjectKind: "kind",
		SubjectID:   "id",
		EventID:     "ev1",
		Body:        "Hello",
		UserID:      "u1",
	}
	id, err := writer.Save(ctx, item)
	if err != nil || id == "" {
		t.Fatalf("expected success, got id=%q, err=%v", id, err)
	}
}
