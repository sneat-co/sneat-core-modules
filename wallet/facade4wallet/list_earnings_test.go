package facade4wallet

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

type querySpyDB struct {
	dal.DB
	queries []dal.StructuredQuery
	failAt  int // 1-based call index to fail; 0 disables
	failErr error
}

func (d *querySpyDB) ExecuteQueryToRecordsReader(ctx context.Context, q dal.Query) (dal.RecordsReader, error) {
	if sq, ok := q.(dal.StructuredQuery); ok {
		d.queries = append(d.queries, sq)
	}
	if d.failAt > 0 && len(d.queries) == d.failAt {
		return nil, d.failErr
	}
	return d.DB.ExecuteQueryToRecordsReader(ctx, q)
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func TestListEarnings_Validation(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")
	cet := time.FixedZone("CET", 3600)

	cases := []struct {
		name string
		req  ListEarningsRequest
		want string
	}{
		{"empty-product", ListEarningsRequest{}, "product"},
		{"spaced-product", ListEarningsRequest{Product: " committedme "}, "product"},
		{"too-long-product", ListEarningsRequest{Product: strings.Repeat("a", dbo4wallet.MaxEarningProductLength+1)}, "product"},
		{"negative-limit", ListEarningsRequest{Product: "committedme", Limit: -1}, "limit"},
		{"over-max-limit", ListEarningsRequest{Product: "committedme", Limit: MaxEarningsListLimit + 1}, "limit"},
		{"zero-from", ListEarningsRequest{Product: "committedme", From: timePtr(time.Time{})}, "from"},
		{"zero-before", ListEarningsRequest{Product: "committedme", Before: timePtr(time.Time{})}, "before"},
		{"before-equal-from", ListEarningsRequest{Product: "committedme", From: timePtr(earnT0), Before: timePtr(earnT0)}, "before"},
		{"before-earlier-than-from", ListEarningsRequest{Product: "committedme", From: timePtr(earnT0.Add(time.Hour)), Before: timePtr(earnT0)}, "before"},
		{"before-equal-from-after-micro-truncation", ListEarningsRequest{
			Product: "committedme",
			From:    timePtr(earnT0.Add(100 * time.Nanosecond)),
			Before:  timePtr(earnT0.Add(500 * time.Nanosecond)),
		}, "before"},
		{"before-equal-from-different-tz", ListEarningsRequest{
			Product: "committedme",
			From:    timePtr(earnT0.In(cet)),
			Before:  timePtr(earnT0.UTC()),
		}, "before"},
		{"cursor-zero-time", ListEarningsRequest{Product: "committedme", Cursor: &ListEarningsCursor{ID: "e1"}}, "cursor.earnedAt"},
		{"cursor-empty-id", ListEarningsRequest{Product: "committedme", Cursor: &ListEarningsCursor{EarnedAt: earnT0}}, "cursor.id"},
		{"cursor-slash-id", ListEarningsRequest{Product: "committedme", Cursor: &ListEarningsCursor{EarnedAt: earnT0, ID: "a/b"}}, "cursor.id"},
		{"cursor-reserved-id", ListEarningsRequest{Product: "committedme", Cursor: &ListEarningsCursor{EarnedAt: earnT0, ID: "__name__"}}, "cursor.id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ListEarnings(fctx, tc.req); err == nil || !contains(err.Error(), tc.want) {
				t.Fatalf("ListEarnings(%s): err=%v, want error containing %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestListEarnings_DBAndQueryErrors(t *testing.T) {
	// GetSneatDB error.
	noDBCtx := facade.NewContextWithUserID(withDB(nil, errors.New("no db")), "u1")
	if _, err := ListEarnings(noDBCtx, ListEarningsRequest{Product: "committedme"}); err == nil {
		t.Fatal("want db error")
	}

	boom := errors.New("query boom")

	// Page 1 query error.
	spy1 := &querySpyDB{DB: sneatcoretesting.NewMemoryDB(), failAt: 1, failErr: boom}
	ctx1 := facade.NewContextWithUserID(withDB(spy1, nil), "u1")
	if _, err := ListEarnings(ctx1, ListEarningsRequest{Product: "committedme"}); !errors.Is(err, boom) {
		t.Fatalf("page 1 error = %v, want %v", err, boom)
	}

	// Cursor part 1 (sameTimeQuery) error.
	spy2 := &querySpyDB{DB: sneatcoretesting.NewMemoryDB(), failAt: 1, failErr: boom}
	ctx2 := facade.NewContextWithUserID(withDB(spy2, nil), "u1")
	if _, err := ListEarnings(ctx2, ListEarningsRequest{
		Product: "committedme",
		Cursor:  &ListEarningsCursor{EarnedAt: earnT0, ID: "e1"},
	}); !errors.Is(err, boom) {
		t.Fatalf("cursor part 1 error = %v, want %v", err, boom)
	}

	// Cursor part 2 (olderQuery) error.
	spy3 := &querySpyDB{DB: sneatcoretesting.NewMemoryDB(), failAt: 2, failErr: boom}
	ctx3 := facade.NewContextWithUserID(withDB(spy3, nil), "u1")
	if _, err := ListEarnings(ctx3, ListEarningsRequest{
		Product: "committedme",
		Cursor:  &ListEarningsCursor{EarnedAt: earnT0, ID: "e1"},
	}); !errors.Is(err, boom) {
		t.Fatalf("cursor part 2 error = %v, want %v", err, boom)
	}
}

func TestListEarnings_Empty(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u-empty")

	res, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme"})
	if err != nil {
		t.Fatalf("ListEarnings empty: %v", err)
	}
	if len(res.Items) != 0 || res.NextCursor != nil {
		t.Fatalf("empty = %+v, want 0 items and nil NextCursor", res)
	}
}

func TestListEarnings_FilterStatusesFieldsAndUserIsolation(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	paramsU1 := seedParams("u1", "EUR", 0)
	paramsU1.Started = earnT0.Add(10 * time.Hour)
	useMemoryUserWorker(t, db, paramsU1, nil)
	ctxU1 := facade.NewContextWithUserID(withDB(db, nil), "u1")

	// 1. Released committedme service earning (oldest).
	eReleased := RecordEarningRequest{
		EarningID:  "cm-rel",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/rel-1",
		Currency:   dbo4wallet.EUR,
		Amount:     1713,
		EarnedAt:   earnT0,
		ReleaseAt:  earnT0.Add(time.Hour),
	}
	if _, err := RecordEarning(ctxU1, eReleased); err != nil {
		t.Fatalf("record released: %v", err)
	}
	if released, more, err := ReleaseDueEarnings(ctxU1); err != nil || released != 1 || more {
		t.Fatalf("release: n=%d more=%v err=%v", released, more, err)
	}

	// 2. Cancelled committedme service earning (middle).
	eCancelled := RecordEarningRequest{
		EarningID:  "cm-can",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/can-2",
		Currency:   dbo4wallet.EUR,
		Amount:     2500,
		EarnedAt:   earnT0.Add(2 * time.Hour),
		ReleaseAt:  earnT0.Add(30 * 24 * time.Hour),
	}
	if _, err := RecordEarning(ctxU1, eCancelled); err != nil {
		t.Fatalf("record cancelled: %v", err)
	}
	if _, err := CancelEarning(ctxU1, CancelEarningRequest{
		EarningID:      "cm-can",
		Reason:         "session complaint upheld",
		ReleaseEnabled: true,
	}); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	// 3. Held committedme service earning (newest).
	eHeld := RecordEarningRequest{
		EarningID:  "cm-held",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/held-3",
		Currency:   dbo4wallet.EUR,
		Amount:     3333,
		EarnedAt:   earnT0.Add(4 * time.Hour),
		ReleaseAt:  earnT0.Add(30 * 24 * time.Hour),
	}
	if _, err := RecordEarning(ctxU1, eHeld); err != nil {
		t.Fatalf("record held: %v", err)
	}

	// 4. Other product (qnastage referral commission) for same user u1.
	eQna := RecordEarningRequest{
		EarningID:  "qna-1",
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "qnastage",
		ProductRef: "show/qna-1",
		Currency:   dbo4wallet.EUR,
		Amount:     1475,
		BaseMinor:  5900,
		BaseKind:   dbo4wallet.EarningBaseKindGrossPaid,
		RateBP:     2500,
		EarnedAt:   earnT0.Add(5 * time.Hour),
		ReleaseAt:  earnT0.Add(120 * 24 * time.Hour),
	}
	if _, err := RecordEarning(ctxU1, eQna); err != nil {
		t.Fatalf("record qnastage: %v", err)
	}

	// 5. Same product (committedme) for a different user u2.
	paramsU2 := seedParams("u2", "EUR", 0)
	paramsU2.Started = earnT0.Add(10 * time.Hour)
	useMemoryUserWorker(t, db, paramsU2, nil)
	ctxU2 := facade.NewContextWithUserID(withDB(db, nil), "u2")
	if _, err := RecordEarning(ctxU2, RecordEarningRequest{
		EarningID:  "cm-other-user",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/u2",
		Currency:   dbo4wallet.EUR,
		Amount:     5000,
		EarnedAt:   earnT0.Add(6 * time.Hour),
		ReleaseAt:  earnT0.Add(30 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("record u2: %v", err)
	}

	// List u1 committedme: newest first, all 3 statuses, none from qnastage or u2.
	cmRes, err := ListEarnings(ctxU1, ListEarningsRequest{Product: "committedme"})
	if err != nil {
		t.Fatalf("ListEarnings committedme: %v", err)
	}
	if cmRes.NextCursor != nil || len(cmRes.Items) != 3 {
		t.Fatalf("committedme len=%d next=%+v, want 3 and nil cursor", len(cmRes.Items), cmRes.NextCursor)
	}
	if cmRes.Items[0].ID != "cm-held" || cmRes.Items[0].Data.Status != dbo4wallet.EarningStatusHeld ||
		cmRes.Items[0].Data.Amount != 3333 || cmRes.Items[0].Data.Currency != dbo4wallet.EUR ||
		cmRes.Items[0].Data.ProductRef != "session/held-3" || cmRes.Items[0].Data.Kind != dbo4wallet.EarningKindService ||
		cmRes.Items[0].Data.ReleasedAt != nil || cmRes.Items[0].Data.CancelledAt != nil {
		t.Fatalf("item[0] = %s %+v", cmRes.Items[0].ID, cmRes.Items[0].Data)
	}
	if cmRes.Items[1].ID != "cm-can" || cmRes.Items[1].Data.Status != dbo4wallet.EarningStatusCancelled ||
		cmRes.Items[1].Data.CancelledAt == nil || cmRes.Items[1].Data.CancelReason != "session complaint upheld" ||
		cmRes.Items[1].Data.ReleasedAt != nil {
		t.Fatalf("item[1] = %s %+v", cmRes.Items[1].ID, cmRes.Items[1].Data)
	}
	if cmRes.Items[2].ID != "cm-rel" || cmRes.Items[2].Data.Status != dbo4wallet.EarningStatusReleased ||
		cmRes.Items[2].Data.ReleasedAt == nil || cmRes.Items[2].Data.CancelledAt != nil ||
		!cmRes.Items[2].Data.EarnedAt.Equal(earnT0) || !cmRes.Items[2].Data.ReleaseAt.Equal(earnT0.Add(time.Hour)) {
		t.Fatalf("item[2] = %s %+v", cmRes.Items[2].ID, cmRes.Items[2].Data)
	}

	// List u1 qnastage: verifies referral commission fields are returned intact.
	qnaRes, err := ListEarnings(ctxU1, ListEarningsRequest{Product: "qnastage"})
	if err != nil {
		t.Fatalf("ListEarnings qnastage: %v", err)
	}
	if len(qnaRes.Items) != 1 || qnaRes.Items[0].ID != "qna-1" ||
		qnaRes.Items[0].Data.BaseMinor != 5900 ||
		qnaRes.Items[0].Data.BaseKind != dbo4wallet.EarningBaseKindGrossPaid ||
		qnaRes.Items[0].Data.RateBP != 2500 ||
		qnaRes.Items[0].Data.ProductRef != "show/qna-1" {
		t.Fatalf("qnastage = %+v", qnaRes.Items)
	}
}

func TestListEarnings_PaginationTiesDefaultAndMaxLimits(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	params := seedParams("u1", "EUR", 0)
	params.Started = earnT0.Add(10 * time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

	// Seed 5 earnings at identical timestamp T2 + 2 older earnings at T1 and T0.
	t2 := earnT0.Add(2 * time.Hour)
	t1 := earnT0.Add(time.Hour)
	seed := []struct {
		id       string
		earnedAt time.Time
	}{
		{"tie-1", t2},
		{"tie-2", t2},
		{"tie-3", t2},
		{"tie-4", t2},
		{"tie-5", t2},
		{"mid-1", t1},
		{"old-1", earnT0},
	}
	for _, s := range seed {
		req := serviceRequest(s.id, 1000, s.earnedAt.Add(30*24*time.Hour))
		req.EarnedAt = s.earnedAt
		if _, err := RecordEarning(fctx, req); err != nil {
			t.Fatalf("seed %s: %v", s.id, err)
		}
	}

	// Paginate with limit=2 through all 7 items:
	// Page 1: [tie-5, tie-4]
	// Page 2: [tie-3, tie-2] (hits Part 1 early return: len(sameTime)=3 >= want=3)
	// Page 3: [tie-1, mid-1] (merges Part 1 [tie-1] + Part 2 [mid-1, old-1])
	// Page 4: [old-1], NextCursor == nil
	wantOrder := []string{"tie-5", "tie-4", "tie-3", "tie-2", "tie-1", "mid-1", "old-1"}
	var gotOrder []string
	var cursor *ListEarningsCursor
	pages := 0
	for {
		pages++
		if pages > 10 {
			t.Fatal("pagination did not terminate")
		}
		// Pass a non-UTC cursor with sub-microsecond nanos to verify canonicalization.
		var reqCursor *ListEarningsCursor
		if cursor != nil {
			cet := time.FixedZone("CET", 3600)
			reqCursor = &ListEarningsCursor{
				EarnedAt: cursor.EarnedAt.In(cet).Add(123 * time.Nanosecond),
				ID:       cursor.ID,
			}
		}
		res, err := ListEarnings(fctx, ListEarningsRequest{
			Product: "committedme",
			Cursor:  reqCursor,
			Limit:   2,
		})
		if err != nil {
			t.Fatalf("page %d: %v", pages, err)
		}
		for _, item := range res.Items {
			gotOrder = append(gotOrder, item.ID)
		}
		if res.NextCursor == nil {
			break
		}
		cursor = res.NextCursor
	}
	if pages != 4 || strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("pages=%d got=%v want=%v", pages, gotOrder, wantOrder)
	}

	// Exact page boundary (limit=7 for 7 items -> NextCursor must be nil).
	exact, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", Limit: 7})
	if err != nil || len(exact.Items) != 7 || exact.NextCursor != nil {
		t.Fatalf("exact boundary: len=%d next=%+v err=%v", len(exact.Items), exact.NextCursor, err)
	}

	// Max limit (100) is accepted.
	maxRes, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", Limit: MaxEarningsListLimit})
	if err != nil || len(maxRes.Items) != 7 || maxRes.NextCursor != nil {
		t.Fatalf("max limit: len=%d next=%+v err=%v", len(maxRes.Items), maxRes.NextCursor, err)
	}

	// Default limit (50) with 55 records produces page of 50 + page of 5.
	db2 := sneatcoretesting.NewMemoryDB()
	params2 := seedParams("u-many", "EUR", 0)
	params2.Started = earnT0.Add(10 * time.Hour)
	useMemoryUserWorker(t, db2, params2, nil)
	ctx2 := facade.NewContextWithUserID(withDB(db2, nil), "u-many")
	for i := range 55 {
		req := serviceRequest(time.Unix(int64(1000+i), 0).UTC().Format("e-150405"), 100, earnT0.Add(30*24*time.Hour))
		req.EarnedAt = earnT0.Add(time.Duration(i) * time.Second)
		if _, err := RecordEarning(ctx2, req); err != nil {
			t.Fatalf("seed many %d: %v", i, err)
		}
	}
	p1, err := ListEarnings(ctx2, ListEarningsRequest{Product: "committedme"})
	if err != nil || len(p1.Items) != DefaultEarningsListLimit || p1.NextCursor == nil {
		t.Fatalf("default p1: len=%d next=%+v err=%v", len(p1.Items), p1.NextCursor, err)
	}
	p2, err := ListEarnings(ctx2, ListEarningsRequest{Product: "committedme", Cursor: p1.NextCursor})
	if err != nil || len(p2.Items) != 5 || p2.NextCursor != nil {
		t.Fatalf("default p2: len=%d next=%+v err=%v", len(p2.Items), p2.NextCursor, err)
	}
}

func TestListEarnings_DateRangeAndBoundaryTies(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	before := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	params := seedParams("u-range", "EUR", 0)
	params.Started = before.Add(24 * time.Hour)
	useMemoryUserWorker(t, db, params, nil)
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u-range")

	seed := []struct {
		id       string
		earnedAt time.Time
	}{
		{"oct-last", from.Add(-time.Microsecond)},
		{"nov-start-a", from},
		{"nov-start-b", from},
		{"nov-start-c", from},
		{"nov-mid", from.Add(10 * 24 * time.Hour)},
		{"nov-end-a", before.Add(-time.Microsecond)},
		{"nov-end-b", before.Add(-time.Microsecond)},
		{"nov-end-c", before.Add(-time.Microsecond)},
		{"dec-start-a", before},
		{"dec-start-b", before},
		{"dec-start-c", before},
		{"dec-later", before.Add(time.Hour)},
	}
	for _, s := range seed {
		req := serviceRequest(s.id, 1000, s.earnedAt.Add(30*24*time.Hour))
		req.EarnedAt = s.earnedAt
		if _, err := RecordEarning(fctx, req); err != nil {
			t.Fatalf("seed %s: %v", s.id, err)
		}
	}

	// Pass non-UTC From and Before with sub-microsecond nanos to verify
	// UTC normalization, microsecond truncation, and caller-pointer immutability.
	cet := time.FixedZone("CET", 3600)
	rawFrom := from.In(cet).Add(456 * time.Nanosecond)
	rawBefore := before.In(cet).Add(789 * time.Nanosecond)

	wantMonth := []string{
		"nov-end-c", "nov-end-b",
		"nov-end-a", "nov-mid",
		"nov-start-c", "nov-start-b",
		"nov-start-a",
	}
	var gotMonth []string
	var cursor *ListEarningsCursor
	pages := 0
	for {
		pages++
		if pages > 10 {
			t.Fatal("month pagination did not terminate")
		}
		res, err := ListEarnings(fctx, ListEarningsRequest{
			Product: "committedme",
			From:    &rawFrom,
			Before:  &rawBefore,
			Cursor:  cursor,
			Limit:   2,
		})
		if err != nil {
			t.Fatalf("month page %d: %v", pages, err)
		}
		for _, item := range res.Items {
			gotMonth = append(gotMonth, item.ID)
		}
		if res.NextCursor == nil {
			break
		}
		cursor = res.NextCursor
	}
	if pages != 4 || strings.Join(gotMonth, ",") != strings.Join(wantMonth, ",") {
		t.Fatalf("month pages=%d got=%v want=%v", pages, gotMonth, wantMonth)
	}
	if rawFrom.Nanosecond() != 456 || rawBefore.Nanosecond() != 789 {
		t.Fatalf("caller pointers mutated: from=%v before=%v", rawFrom, rawBefore)
	}

	// From-only bound includes inclusive start and everything newer, excludes oct-last.
	fromOnly, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("from-only: %v", err)
	}
	wantFromOnly := []string{
		"dec-later", "dec-start-c", "dec-start-b", "dec-start-a",
		"nov-end-c", "nov-end-b", "nov-end-a", "nov-mid",
		"nov-start-c", "nov-start-b", "nov-start-a",
	}
	gotIDs := make([]string, len(fromOnly.Items))
	for i, it := range fromOnly.Items {
		gotIDs[i] = it.ID
	}
	if strings.Join(gotIDs, ",") != strings.Join(wantFromOnly, ",") || fromOnly.NextCursor != nil {
		t.Fatalf("from-only got=%v next=%+v want=%v", gotIDs, fromOnly.NextCursor, wantFromOnly)
	}

	// Before-only bound excludes dec-start-* (exclusive end) and dec-later, includes oct-last.
	beforeOnly, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		Before:  &before,
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("before-only: %v", err)
	}
	wantBeforeOnly := []string{
		"nov-end-c", "nov-end-b", "nov-end-a", "nov-mid",
		"nov-start-c", "nov-start-b", "nov-start-a", "oct-last",
	}
	gotIDs = make([]string, len(beforeOnly.Items))
	for i, it := range beforeOnly.Items {
		gotIDs[i] = it.ID
	}
	if strings.Join(gotIDs, ",") != strings.Join(wantBeforeOnly, ",") || beforeOnly.NextCursor != nil {
		t.Fatalf("before-only got=%v next=%+v want=%v", gotIDs, beforeOnly.NextCursor, wantBeforeOnly)
	}

	// Cursor exactly at exclusive Before: ties at Before must NOT be returned;
	// rows strictly inside [From, Before) are returned.
	atBeforeRes, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: before, ID: "dec-start-c"},
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("cursor at before: %v", err)
	}
	gotIDs = make([]string, len(atBeforeRes.Items))
	for i, it := range atBeforeRes.Items {
		gotIDs[i] = it.ID
	}
	if strings.Join(gotIDs, ",") != strings.Join(wantMonth, ",") || atBeforeRes.NextCursor != nil {
		t.Fatalf("cursor at before got=%v next=%+v want=%v", gotIDs, atBeforeRes.NextCursor, wantMonth)
	}

	// Cursor strictly after Before: behaves identically (capped by Before).
	afterBeforeRes, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: before.Add(time.Hour), ID: "dec-later"},
		Limit:   50,
	})
	if err != nil {
		t.Fatalf("cursor after before: %v", err)
	}
	if len(afterBeforeRes.Items) != len(wantMonth) || afterBeforeRes.Items[0].ID != "nov-end-c" {
		t.Fatalf("cursor after before got=%d first=%+v", len(afterBeforeRes.Items), afterBeforeRes.Items)
	}

	// Cursor strictly before From: empty result.
	beforeFromRes, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: from.Add(-time.Microsecond), ID: "oct-last"},
		Limit:   10,
	})
	if err != nil || len(beforeFromRes.Items) != 0 || beforeFromRes.NextCursor != nil {
		t.Fatalf("cursor before from = %+v err=%v, want empty", beforeFromRes, err)
	}
}

type wantWhereCond struct {
	field string
	op    dal.Operator
	val   any
}

func flattenWhereComparisons(t *testing.T, cond dal.Condition) []dal.Comparison {
	t.Helper()
	if cond == nil {
		return nil
	}
	switch c := cond.(type) {
	case dal.Comparison:
		return []dal.Comparison{c}
	case dal.GroupCondition:
		if c.Operator() != dal.And {
			t.Fatalf("unexpected group operator %q in %v", c.Operator(), c)
		}
		var out []dal.Comparison
		for _, sub := range c.Conditions() {
			out = append(out, flattenWhereComparisons(t, sub)...)
		}
		return out
	default:
		t.Fatalf("unexpected condition type %T (%v)", cond, cond)
		return nil
	}
}

func assertExactWhere(t *testing.T, label string, q dal.StructuredQuery, want ...wantWhereCond) {
	t.Helper()
	got := flattenWhereComparisons(t, q.Where())
	if len(got) != len(want) {
		t.Fatalf("%s: where condition count = %d (%v), want exact %d (%+v)", label, len(got), got, len(want), want)
	}
	used := make([]bool, len(got))
	for _, w := range want {
		matched := false
		for i, g := range got {
			if used[i] {
				continue
			}
			fr, ok := g.Left.(dal.FieldRef)
			if !ok || fr.IsID() || fr.Name() != w.field || g.Operator != w.op {
				continue
			}
			cn, ok := g.Right.(dal.Constant)
			if !ok {
				continue
			}
			if wantT, isTime := w.val.(time.Time); isTime {
				gotT, ok := cn.Value.(time.Time)
				if ok && gotT.Equal(wantT) && gotT.Location() == time.UTC && gotT.Nanosecond() == wantT.Nanosecond() {
					used[i] = true
					matched = true
					break
				}
			} else if cn.Value == w.val {
				used[i] = true
				matched = true
				break
			}
		}
		if !matched {
			t.Fatalf("%s: missing expected condition (%s %s %v) in %v", label, w.field, w.op, w.val, got)
		}
	}
}

func assertOrderEarnedAtDescIDDesc(t *testing.T, label string, q dal.StructuredQuery) {
	t.Helper()
	order := q.OrderBy()
	if len(order) != 2 ||
		order[0].Expression().String() != "earnedAt" || !order[0].Descending() ||
		!order[1].Expression().(dal.FieldRef).IsID() || !order[1].Descending() {
		t.Fatalf("%s: orderBy = %v, want earnedAt DESC, DocumentID DESC", label, order)
	}
}

func assertOrderIDDesc(t *testing.T, label string, q dal.StructuredQuery) {
	t.Helper()
	order := q.OrderBy()
	if len(order) != 1 || !order[0].Expression().(dal.FieldRef).IsID() || !order[0].Descending() {
		t.Fatalf("%s: orderBy = %v, want DocumentID DESC", label, order)
	}
}

func TestListEarnings_UsesApprovedCompositeIndexShape(t *testing.T) {
	spy := &querySpyDB{DB: sneatcoretesting.NewMemoryDB()}
	fctx := facade.NewContextWithUserID(withDB(spy, nil), "u1")

	from := earnT0
	mid := earnT0.Add(2 * time.Hour)
	before := earnT0.Add(4 * time.Hour)

	// 1. Page 1 unbounded: exact WHERE {product == X}.
	if _, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", Limit: 10}); err != nil {
		t.Fatalf("page 1 unbounded: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("page 1 unbounded query count = %d, want 1", len(spy.queries))
	}
	q1 := spy.queries[0]
	if q1.Limit() != 11 {
		t.Fatalf("q1 limit = %d, want 11", q1.Limit())
	}
	assertExactWhere(t, "page1-unbounded", q1,
		wantWhereCond{"product", dal.Equal, "committedme"},
	)
	assertOrderEarnedAtDescIDDesc(t, "page1-unbounded", q1)

	// 2. Page 1 with From only: exact WHERE {product == X, earnedAt >= from}.
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", From: &from, Limit: 10}); err != nil {
		t.Fatalf("page 1 from-only: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("page 1 from-only query count = %d, want 1", len(spy.queries))
	}
	assertExactWhere(t, "page1-from", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.GreaterOrEqual, from},
	)
	assertOrderEarnedAtDescIDDesc(t, "page1-from", spy.queries[0])

	// 3. Page 1 with Before only: exact WHERE {product == X, earnedAt < before}.
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", Before: &before, Limit: 10}); err != nil {
		t.Fatalf("page 1 before-only: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("page 1 before-only query count = %d, want 1", len(spy.queries))
	}
	assertExactWhere(t, "page1-before", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.LessThen, before},
	)
	assertOrderEarnedAtDescIDDesc(t, "page1-before", spy.queries[0])

	// 4. Page 1 with From and Before: exact WHERE {product == X, earnedAt >= from, earnedAt < before}.
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", From: &from, Before: &before, Limit: 10}); err != nil {
		t.Fatalf("page 1 range: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("page 1 range query count = %d, want 1", len(spy.queries))
	}
	assertExactWhere(t, "page1-range", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.GreaterOrEqual, from},
		wantWhereCond{"earnedAt", dal.LessThen, before},
	)
	assertOrderEarnedAtDescIDDesc(t, "page1-range", spy.queries[0])

	// 5. Cursor unbounded:
	//    Part 1 (tie): exact WHERE {product == X, earnedAt == T}, OrderBy(DocumentID DESC), StartAfter(id)
	//    Part 2 (older): exact WHERE {product == X, earnedAt < T}, OrderBy(earnedAt DESC, DocumentID DESC)
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		Cursor:  &ListEarningsCursor{EarnedAt: mid, ID: "e-5"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("cursor unbounded: %v", err)
	}
	if len(spy.queries) != 2 {
		t.Fatalf("cursor unbounded query count = %d, want 2", len(spy.queries))
	}
	if spy.queries[0].StartAfter() != dal.Cursor("e-5") {
		t.Fatalf("tie StartAfter = %q, want e-5", spy.queries[0].StartAfter())
	}
	assertExactWhere(t, "cursor-unbounded-tie", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.Equal, mid},
	)
	assertOrderIDDesc(t, "cursor-unbounded-tie", spy.queries[0])
	assertExactWhere(t, "cursor-unbounded-older", spy.queries[1],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.LessThen, mid},
	)
	assertOrderEarnedAtDescIDDesc(t, "cursor-unbounded-older", spy.queries[1])

	// 6. Cursor inside [From, Before):
	//    Part 1 (tie): exact WHERE {product == X, earnedAt == mid} (no range filters added)
	//    Part 2 (older): exact WHERE {product == X, earnedAt >= from, earnedAt < mid}
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: mid, ID: "e-5"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("cursor in range: %v", err)
	}
	if len(spy.queries) != 2 {
		t.Fatalf("cursor in range query count = %d, want 2", len(spy.queries))
	}
	assertExactWhere(t, "cursor-range-tie", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.Equal, mid},
	)
	assertOrderIDDesc(t, "cursor-range-tie", spy.queries[0])
	assertExactWhere(t, "cursor-range-older", spy.queries[1],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.GreaterOrEqual, from},
		wantWhereCond{"earnedAt", dal.LessThen, mid},
	)
	assertOrderEarnedAtDescIDDesc(t, "cursor-range-older", spy.queries[1])

	// 7. Cursor at or after Before: tie query skipped; older query uses Before as upper bound.
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: before, ID: "e-9"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("cursor at before: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("cursor at before query count = %d, want 1", len(spy.queries))
	}
	assertExactWhere(t, "cursor-at-before-older", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.GreaterOrEqual, from},
		wantWhereCond{"earnedAt", dal.LessThen, before},
	)
	assertOrderEarnedAtDescIDDesc(t, "cursor-at-before-older", spy.queries[0])

	// 8. Cursor at inclusive From: tie query runs; older query skipped (no row can be < From and >= From).
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: from, ID: "e-1"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("cursor at from: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("cursor at from query count = %d, want 1", len(spy.queries))
	}
	assertExactWhere(t, "cursor-at-from-tie", spy.queries[0],
		wantWhereCond{"product", dal.Equal, "committedme"},
		wantWhereCond{"earnedAt", dal.Equal, from},
	)
	assertOrderIDDesc(t, "cursor-at-from-tie", spy.queries[0])

	// 9. Cursor strictly before From: 0 queries executed.
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		From:    &from,
		Before:  &before,
		Cursor:  &ListEarningsCursor{EarnedAt: from.Add(-time.Second), ID: "e-0"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("cursor before from: %v", err)
	}
	if len(spy.queries) != 0 {
		t.Fatalf("cursor before from query count = %d, want 0", len(spy.queries))
	}
}
