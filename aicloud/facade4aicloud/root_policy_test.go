package facade4aicloud

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

func TestQuestionAndCacheProtectedInfrastructureRoundtrip(t *testing.T) {
	db, e := firestorepolicy.ProtectRootCollections(sneatcoretesting.NewMemoryDB())
	if e != nil {
		t.Fatal(e)
	}
	ctx := facade.WithSneatDB(context.Background(), db)
	f := &fixture{t: t, ctx: ctx, db: db, s: NewQuestionStore(nil)}
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	paid := paidRequest("paid-user", "question", "call", 20)
	if res := f.admit(paid); !res.Admitted || !res.MoneyReserved {
		t.Fatal(res)
	}
	if res := f.admit(paid); !res.Replayed {
		t.Fatal("replay lost", res)
	}
	if e := f.s.SettlePaidMoney(ctx, aicloud.PaidMoneySettlement{CallID: paid.CallID, FinalKnown: true, FinalCostMicroEUR: 7}); e != nil {
		t.Fatal(e)
	}
	seedFreeSettings(f, 100, 50, 100)
	free := freeMoneyRequest("free-user", "question", "free-call", 20)
	if res := f.admit(free); !res.Admitted || !res.MoneyReserved {
		t.Fatal(res)
	}
	if res := f.admit(free); !res.Replayed {
		t.Fatal("free replay lost", res)
	}
	if e := f.s.SettleFreeMoney(ctx, aicloud.FreeMoneySettlement{CallID: free.CallID, FinalKnown: true, FinalCostMicroEUR: 9}); e != nil {
		t.Fatal(e)
	}
	cache := NewDecisionCacheStore()
	entry := cacheEntry()
	if e := cache.Put(ctx, cacheKey, entry); e != nil {
		t.Fatal(e)
	}
	if got, found, e := cache.Get(ctx, cacheKey); e != nil || !found || got.Decision != entry.Decision {
		t.Fatal(got, found, e)
	}
	if e := cache.Touch(ctx, cacheKey, fixedNow.Add(time.Minute), fixedNow.Add(time.Hour)); e != nil {
		t.Fatal(e)
	}
	key := record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "aicloud"), "aiCloudQuestionCalls", free.CallID)
	if e := db.Get(ctx, record.NewRecordWithData(key, &dbo4aicloud.QuestionCallDbo{})); e != nil {
		t.Fatal(e)
	}
	if e := db.Get(ctx, record.NewRecord(record.NewKeyWithID("aiCloudQuestionCalls", free.CallID))); !record.IsNotFound(e) {
		t.Fatal("obsolete root used", e)
	}
}
