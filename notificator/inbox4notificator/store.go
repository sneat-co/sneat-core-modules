package inbox4notificator

import (
	"context"
	"reflect"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/strongo/validation"
)

// Scope identifies which dual path an inbox read/write targets: exactly one of
// UserID or SpaceID must be set (design §2.6). It is the read-side counterpart of
// the recipient scope carried on an InboxItem.
type Scope struct {
	UserID  string
	SpaceID string
}

// Validate enforces the user-xor-space rule.
func (s Scope) Validate() error {
	if s.UserID == "" && s.SpaceID == "" {
		return validation.NewErrRequestIsMissingRequiredField("userID|spaceID")
	}
	if s.UserID != "" && s.SpaceID != "" {
		return validation.NewErrBadRequestFieldValue("userID", "userID and spaceID are mutually exclusive")
	}
	return nil
}

// collectionRef returns the notifications sub-collection ref under this scope's
// parent (a space doc or a user doc), i.e. the parent of every inbox item key.
func (s Scope) collectionRef() (dal.CollectionRef, error) {
	if err := s.Validate(); err != nil {
		return dal.CollectionRef{}, err
	}
	var parent *record.Key
	if s.SpaceID != "" {
		parent = record.NewKeyWithID(dbo4spaceus.SpacesCollection, s.SpaceID)
	} else {
		parent = record.NewKeyWithID(dbo4userus.UsersCollection, s.UserID)
	}
	return dal.NewCollectionRef(NotificationsCollection, "", parent), nil
}

// key builds the full inbox item key: /spaces/{spaceID}/notifications/{id} for a
// space-scoped item, or /users/{userID}/notifications/{id} for a user-level one.
func (s Scope) key(id string) (*record.Key, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var parent *record.Key
	if s.SpaceID != "" {
		parent = record.NewKeyWithID(dbo4spaceus.SpacesCollection, s.SpaceID)
	} else {
		parent = record.NewKeyWithID(dbo4userus.UsersCollection, s.UserID)
	}
	return record.NewKeyWithParentAndID(parent, NotificationsCollection, id), nil
}

var scopeKey = Scope.key

// scopeOf derives the Scope of an item from its recipient fields.
func scopeOf(item InboxItem) Scope { return Scope{UserID: item.UserID, SpaceID: item.SpaceID} }

// ItemWithID pairs a loaded inbox item with its doc id (for List results).
type ItemWithID struct {
	ID   string
	Item InboxItem
}

// SaveItem idempotently writes an inbox item to its dual path. The doc id is the
// item's dedup identity (DocID), so a re-send of the same business event UPDATES
// the same document instead of creating a duplicate (design §2.4: Set, not Add).
//
// Idempotency detail: if a document already exists at the id, its CreatedAt and
// read state (IsRead/ReadAt) are preserved, so a delivery retry never resurfaces
// an already-read item nor bumps its list ordering. Returns the doc id on success.
func SaveItem(ctx context.Context, db dal.DB, item InboxItem) (id string, err error) {
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}
	if err = item.Validate(); err != nil {
		return "", err
	}
	scope := scopeOf(item)
	id = item.DocID()
	key, err := scopeKey(scope, id)
	if err != nil {
		return "", err
	}
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		existing := new(InboxItem)
		existingRec := record.NewRecordWithData(key, existing)
		if getErr := tx.Get(ctx, existingRec); getErr == nil && existingRec.Exists() {
			// Preserve first-seen ordering + user's read state across retries.
			item.CreatedAt = existing.CreatedAt
			item.IsRead = existing.IsRead
			item.ReadAt = existing.ReadAt
		} else if getErr != nil && !record.IsNotFound(getErr) {
			return getErr
		}
		return tx.Set(ctx, record.NewRecordWithData(key, &item))
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// Load fetches a single inbox item by scope+id. found=false (nil error) for a
// missing document.
func Load(ctx context.Context, db dal.DB, scope Scope, id string) (item InboxItem, found bool, err error) {
	key, err := scope.key(id)
	if err != nil {
		return InboxItem{}, false, err
	}
	dbo := new(InboxItem)
	rec := record.NewRecordWithData(key, dbo)
	if err = db.Get(ctx, rec); err != nil {
		if record.IsNotFound(err) {
			return InboxItem{}, false, nil
		}
		return InboxItem{}, false, err
	}
	return *dbo, true, nil
}

// List returns the inbox items for a scope, newest first, capped at limit
// (defaults to 100 when limit<=0). This is the read path the future frontend
// inbox surface uses.
func List(ctx context.Context, db dal.DB, scope Scope, limit int) ([]ItemWithID, error) {
	collection, err := scope.collectionRef()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	query := dal.From(collection).
		NewQuery().
		OrderBy(dal.DescendingField("createdAt")).
		Limit(limit).
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithIncompleteKey(NotificationsCollection, reflect.String, new(InboxItem))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return nil, err
	}
	items := make([]ItemWithID, 0, len(records))
	for _, r := range records {
		items = append(items, ItemWithID{
			ID:   r.Key().ID.(string),
			Item: *r.Data().(*InboxItem),
		})
	}
	return items, nil
}

// MarkRead flips an inbox item's read flag on (idempotently) and stamps ReadAt.
// A missing document is not an error (nothing to mark).
func MarkRead(ctx context.Context, db dal.DB, scope Scope, id string) error {
	key, err := scope.key(id)
	if err != nil {
		return err
	}
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		dbo := new(InboxItem)
		rec := record.NewRecordWithData(key, dbo)
		if getErr := tx.Get(ctx, rec); getErr != nil {
			if record.IsNotFound(getErr) {
				return nil
			}
			return getErr
		}
		if dbo.IsRead {
			return nil
		}
		dbo.IsRead = true
		dbo.ReadAt = time.Now()
		return tx.Set(ctx, record.NewRecordWithData(key, dbo))
	})
}

// MarkAllRead flips the read flag on for EVERY currently-unread inbox item in the
// scope, stamping ReadAt. It is the bulk counterpart of MarkRead: idempotent
// (already-read items are skipped), and an empty or missing collection is a no-op
// (returns 0, nil). Returns the number of items newly marked read.
//
// It lists the scope's notifications collection, then marks each unread item via
// MarkRead so every write goes through the same idempotent, per-doc transaction
// (a concurrently-read item is skipped by MarkRead's own IsRead guard).
func MarkAllRead(ctx context.Context, db dal.DB, scope Scope) (marked int, err error) {
	collection, err := scope.collectionRef()
	if err != nil {
		return 0, err
	}
	query := dal.From(collection).
		NewQuery().
		SelectIntoRecord(func() record.Record {
			return record.NewRecordWithIncompleteKey(NotificationsCollection, reflect.String, new(InboxItem))
		})
	records, err := dal.ExecuteQueryAndReadAllToRecords(ctx, query, db)
	if err != nil {
		return 0, err
	}
	for _, r := range records {
		if r.Data().(*InboxItem).IsRead {
			continue
		}
		id, ok := r.Key().ID.(string)
		if !ok {
			continue
		}
		if err = MarkRead(ctx, db, scope, id); err != nil {
			return marked, err
		}
		marked++
	}
	return marked, nil
}
