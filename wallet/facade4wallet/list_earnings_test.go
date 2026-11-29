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

func TestListEarnings_Validation(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	fctx := facade.NewContextWithUserID(withDB(db, nil), "u1")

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

func TestListEarnings_UsesApprovedCompositeIndexShape(t *testing.T) {
	spy := &querySpyDB{DB: sneatcoretesting.NewMemoryDB()}
	fctx := facade.NewContextWithUserID(withDB(spy, nil), "u1")

	// Page 1 query: product == X, OrderBy(earnedAt DESC, __name__ DESC).
	if _, err := ListEarnings(fctx, ListEarningsRequest{Product: "committedme", Limit: 10}); err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if len(spy.queries) != 1 {
		t.Fatalf("page 1 query count = %d, want 1", len(spy.queries))
	}
	q1 := spy.queries[0]
	if q1.Limit() != 11 {
		t.Fatalf("q1 limit = %d, want 11", q1.Limit())
	}
	order1 := q1.OrderBy()
	if len(order1) != 2 ||
		order1[0].Expression().String() != "earnedAt" || !order1[0].Descending() ||
		!order1[1].Expression().(dal.FieldRef).IsID() || !order1[1].Descending() {
		t.Fatalf("q1 orderBy = %v, want earnedAt DESC, DocumentID DESC", order1)
	}

	// Page 2 query with cursor:
	//   Part 1: product == X AND earnedAt == T, OrderBy(DocumentID DESC), StartAfter(id)
	//   Part 2: product == X AND earnedAt < T, OrderBy(earnedAt DESC, DocumentID DESC)
	spy.queries = nil
	if _, err := ListEarnings(fctx, ListEarningsRequest{
		Product: "committedme",
		Cursor:  &ListEarningsCursor{EarnedAt: earnT0, ID: "e-5"},
		Limit:   10,
	}); err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if len(spy.queries) != 2 {
		t.Fatalf("page 2 query count = %d, want 2", len(spy.queries))
	}
	part1 := spy.queries[0]
	if part1.StartAfter() != dal.Cursor("e-5") {
		t.Fatalf("part1 StartAfter = %q, want e-5", part1.StartAfter())
	}
	orderP1 := part1.OrderBy()
	if len(orderP1) != 1 || !orderP1[0].Expression().(dal.FieldRef).IsID() || !orderP1[0].Descending() {
		t.Fatalf("part1 orderBy = %v, want DocumentID DESC", orderP1)
	}
	part2 := spy.queries[1]
	orderP2 := part2.OrderBy()
	if len(orderP2) != 2 ||
		orderP2[0].Expression().String() != "earnedAt" || !orderP2[0].Descending() ||
		!orderP2[1].Expression().(dal.FieldRef).IsID() || !orderP2[1].Descending() {
		t.Fatalf("part2 orderBy = %v, want earnedAt DESC, DocumentID DESC", orderP2)
	}
}
