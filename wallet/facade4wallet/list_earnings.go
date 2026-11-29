package facade4wallet

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/const4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dal4wallet"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/validation"
)

const (
	// DefaultEarningsListLimit is the page size used by ListEarnings when
	// Request.Limit is 0.
	DefaultEarningsListLimit = 50
	// MaxEarningsListLimit is the maximum page size accepted by ListEarnings.
	MaxEarningsListLimit = 100
)

// ListEarningsCursor identifies the last earning of a page so the next
// ListEarnings call resumes strictly after (EarnedAt, ID) in
// (earnedAt DESC, id DESC) order.
type ListEarningsCursor struct {
	EarnedAt time.Time
	ID       string
}

// ListEarningsRequest lists the context user's earnings for one product,
// newest earnedAt first. From (inclusive) and Before (exclusive) optionally
// bound earnedAt (normalized to UTC truncated to microseconds, matching
// Firestore storage precision).
type ListEarningsRequest struct {
	Product string
	From    *time.Time
	Before  *time.Time
	Cursor  *ListEarningsCursor
	Limit   int
}

func (r ListEarningsRequest) validate() (limit int, from, before *time.Time, err error) {
	if r.Product == "" {
		return 0, nil, nil, validation.NewErrRequestIsMissingRequiredField("product")
	}
	if strings.TrimSpace(r.Product) != r.Product {
		return 0, nil, nil, validation.NewErrBadRequestFieldValue("product", "has leading or trailing spaces")
	}
	if len(r.Product) > dbo4wallet.MaxEarningProductLength {
		return 0, nil, nil, validation.NewErrBadRequestFieldValue("product",
			fmt.Sprintf("is longer than %d bytes", dbo4wallet.MaxEarningProductLength))
	}
	if r.Limit < 0 {
		return 0, nil, nil, validation.NewErrBadRequestFieldValue("limit", "must not be negative")
	}
	if r.Limit > MaxEarningsListLimit {
		return 0, nil, nil, validation.NewErrBadRequestFieldValue("limit",
			fmt.Sprintf("must not exceed %d", MaxEarningsListLimit))
	}
	if r.From != nil {
		if r.From.IsZero() {
			return 0, nil, nil, validation.NewErrBadRequestFieldValue("from", "must not be zero")
		}
		from = dbo4wallet.CanonicalTimePtr(r.From)
	}
	if r.Before != nil {
		if r.Before.IsZero() {
			return 0, nil, nil, validation.NewErrBadRequestFieldValue("before", "must not be zero")
		}
		before = dbo4wallet.CanonicalTimePtr(r.Before)
	}
	if from != nil && before != nil && !before.After(*from) {
		return 0, nil, nil, validation.NewErrBadRequestFieldValue("before", "must be after from")
	}
	if r.Cursor != nil {
		if r.Cursor.EarnedAt.IsZero() {
			return 0, nil, nil, validation.NewErrRequestIsMissingRequiredField("cursor.earnedAt")
		}
		if err := dbo4wallet.ValidateDocumentID("cursor.id", r.Cursor.ID); err != nil {
			return 0, nil, nil, err
		}
	}
	limit = r.Limit
	if limit == 0 {
		limit = DefaultEarningsListLimit
	}
	return limit, from, before, nil
}

// ListEarningsResult is one bounded page of earnings for a product.
// NextCursor is non-nil if and only if another page exists.
type ListEarningsResult struct {
	Items      []dal4wallet.EarningEntry
	NextCursor *ListEarningsCursor
}

// ListEarnings lists the context user's earnings under
// users/{uid}/ext/wallet/earnings for req.Product, newest earnedAt first (with
// document ID descending as deterministic tiebreaker). Optional req.From
// (inclusive) and req.Before (exclusive) bound earnedAt.
//
// Read-only. Uses ONLY the approved COLLECTION-scoped composite index
// earnings(product ASC, earnedAt DESC) declared in firebase/policy.json (whose
// implicit Firestore tiebreaker is __name__ DESC).
//
// Cursor pagination executes up to two separate reads (same-timestamp ties and
// strictly older rows) without a shared snapshot: a row inserted concurrently
// at a tied instant with a higher ID can be missed by an in-flight pagination,
// but rows are never duplicated.
func ListEarnings(ctx facade.ContextWithUser, req ListEarningsRequest) (ListEarningsResult, error) {
	limit, from, before, err := req.validate()
	if err != nil {
		return ListEarningsResult{}, err
	}
	db, err := facade.GetSneatDB(ctx)
	if err != nil {
		return ListEarningsResult{}, err
	}
	records, err := listEarningsPage(ctx, db, ctx.User().GetUserID(), req.Product, from, before, req.Cursor, limit)
	if err != nil {
		return ListEarningsResult{}, err
	}
	hasMore := len(records) > limit
	if hasMore {
		records = records[:limit]
	}
	items := make([]dal4wallet.EarningEntry, 0, len(records))
	for _, rec := range records {
		items = append(items, dal4wallet.NewEarningEntryFromRecord(rec))
	}
	var nextCursor *ListEarningsCursor
	if hasMore {
		last := items[len(items)-1]
		nextCursor = &ListEarningsCursor{
			EarnedAt: dbo4wallet.CanonicalTime(last.Data.EarnedAt),
			ID:       last.ID,
		}
	}
	return ListEarningsResult{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func listEarningsPage(
	ctx facade.ContextWithUser,
	db dal.DB,
	userID string,
	product string,
	from, before *time.Time,
	cursor *ListEarningsCursor,
	limit int,
) ([]record.Record, error) {
	parent := dal4userus.NewUserExtKey(userID, const4wallet.ExtensionID)
	col := dal.NewCollectionRef(const4wallet.EarningsCollection, "", parent)
	newRec := func() record.Record {
		return record.NewRecordWithData(
			record.NewIncompleteKey(const4wallet.EarningsCollection, reflect.String, parent),
			new(dbo4wallet.EarningDbo),
		).SetError(nil)
	}
	want := limit + 1
	if cursor == nil {
		qb := dal.From(col).
			NewQuery().
			WhereField("product", dal.Equal, product)
		if from != nil {
			qb = qb.WhereField("earnedAt", dal.GreaterOrEqual, *from)
		}
		if before != nil {
			qb = qb.WhereField("earnedAt", dal.LessThen, *before)
		}
		q := qb.
			OrderBy(dal.DescendingField("earnedAt"), dal.Descending(dal.DocumentID())).
			Limit(want).
			SelectIntoRecord(newRec)
		return dal.ExecuteQueryAndReadAllToRecords(ctx, q, db)
	}

	cursorEarnedAt := dbo4wallet.CanonicalTime(cursor.EarnedAt)

	// Note: the two cursor queries below (same-timestamp ties and strictly older
	// rows) are separate reads, not one snapshot. A row inserted concurrently at
	// a tied instant with a higher ID can be missed by an in-flight pagination,
	// but never duplicated.
	var records []record.Record
	cursorInRange := (from == nil || !cursorEarnedAt.Before(*from)) &&
		(before == nil || cursorEarnedAt.Before(*before))
	if cursorInRange {
		// Part 1: remaining ties at cursorEarnedAt with ID < cursor.ID (descending).
		// Matches the approved composite index earnings(product ASC, earnedAt DESC)
		// with Firestore's implicit trailing __name__ DESC.
		sameTimeQuery := dal.From(col).
			NewQuery().
			WhereField("product", dal.Equal, product).
			WhereField("earnedAt", dal.Equal, cursorEarnedAt).
			OrderBy(dal.Descending(dal.DocumentID())).
			StartAfter(dal.Cursor(cursor.ID)).
			Limit(want).
			SelectIntoRecord(newRec)
		var err error
		records, err = dal.ExecuteQueryAndReadAllToRecords(ctx, sameTimeQuery, db)
		if err != nil {
			return nil, err
		}
		if len(records) >= want {
			return records, nil
		}
	}

	if from != nil && !cursorEarnedAt.After(*from) {
		return records, nil
	}

	// Part 2: strictly older earnedAt rows inside [from, before), newest first.
	// Uses the same approved composite index earnings(product ASC, earnedAt DESC).
	upper := cursorEarnedAt
	if before != nil && before.Before(upper) {
		upper = *before
	}
	olderQB := dal.From(col).
		NewQuery().
		WhereField("product", dal.Equal, product)
	if from != nil {
		olderQB = olderQB.WhereField("earnedAt", dal.GreaterOrEqual, *from)
	}
	olderQuery := olderQB.
		WhereField("earnedAt", dal.LessThen, upper).
		OrderBy(dal.DescendingField("earnedAt"), dal.Descending(dal.DocumentID())).
		Limit(want - len(records)).
		SelectIntoRecord(newRec)
	older, err := dal.ExecuteQueryAndReadAllToRecords(ctx, olderQuery, db)
	if err != nil {
		return nil, err
	}
	return append(records, older...), nil
}
