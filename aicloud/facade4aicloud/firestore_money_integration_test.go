//go:build integration

package facade4aicloud

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/aicloud"
	"github.com/sneat-co/sneat-core-modules/aicloud/dbo4aicloud"
	"github.com/sneat-co/sneat-go-core/facade"
	"google.golang.org/api/option"
)

type bypassRootPlacementDB struct {
	dal.DB
}

func (db bypassRootPlacementDB) Adapter() dal.Adapter {
	return dal.NewAdapter("firestore-emulator-test", "1")
}

func TestQuestionMoneyFirestoreEmulatorRoundtrip(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Fatal("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if !strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:") {
		t.Fatalf("refusing non-local Firestore emulator %q", host)
	}
	if !strings.HasPrefix(project, "demo-") {
		t.Fatalf("refusing non-demo Firestore project %q", project)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	db := dalgo2firestore.NewDatabase("(default)", client)
	f := &fixture{t: t, ctx: facade.WithSneatDB(ctx, bypassRootPlacementDB{DB: db}), db: db, s: NewQuestionStore(nil)}
	// A nonzero nanosecond timestamp is canonicalized once to Firestore's
	// microsecond precision; replay compares that same admitted instant.
	now := time.Date(2026, 10, 5, 12, 0, 0, 123456789, time.UTC)
	seedPaidMonth(f, "2026-10", 200, 0, 0)
	paid := paidRequest("paid-user", "paid-q", "paid-call", 20)
	paid.Now = now
	if res := f.admit(paid); !res.Admitted || !res.MoneyReserved || res.Replayed {
		t.Fatalf("paid admission: %+v", res)
	}
	if res := f.admit(paid); !res.Replayed {
		t.Fatalf("paid replay issued a new lease: %+v", res)
	}
	changed := paid
	changed.Now = paid.Now.Add(time.Microsecond)
	if _, err := f.s.Admit(f.ctx, changed); err == nil {
		t.Fatal("changed admitted microsecond replay was accepted")
	}
	paidCall, found := f.call(paid.CallID)
	if !found || !paidCall.AdmittedAt.Equal(admissionTime(now)) || len(paidCall.MoneyCounters) != 1 ||
		paidCall.MoneyCounters[0].Segments[1].ID != "2026-10" {
		t.Fatalf("paid call did not roundtrip: %+v", paidCall)
	}
	if err := f.s.SettlePaidMoney(f.ctx, aicloud.PaidMoneySettlement{CallID: paid.CallID, FinalKnown: true, FinalCostMicroEUR: 7}); err != nil {
		t.Fatal(err)
	}
	if month := paidMonth(f, "2026-10"); month.OutstandingMicroEUR != 0 || month.SettledMicroEUR != 7 {
		t.Fatalf("paid settlement changed wrong month: %+v", month)
	}

	seedFreeSettings(f, 100, 50, 100)
	free := freeMoneyRequest("free-user", "free-q", "free-call", 20)
	free.Now = now
	if res := f.admit(free); !res.Admitted || !res.MoneyReserved || res.Replayed {
		t.Fatalf("Free admission: %+v", res)
	}
	if res := f.admit(free); !res.Replayed {
		t.Fatalf("Free replay issued a new lease: %+v", res)
	}
	freeCall, found := f.call(free.CallID)
	if !found || !freeCall.AdmittedAt.Equal(admissionTime(now)) || len(freeCall.MoneyCounters) != 2 ||
		freeCall.MoneyCounters[0].Segments[0].Collection != "fakeFreePeople" ||
		freeCall.MoneyCounters[1].Segments[0].Collection != "fakeFreeGlobal" {
		t.Fatalf("Free call lost person/global order: %+v", freeCall)
	}
	if err := f.s.SettleFreeMoney(f.ctx, aicloud.FreeMoneySettlement{CallID: free.CallID, FinalKnown: true, FinalCostMicroEUR: 9}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []*record.Key{freePersonKey("free-user", "2026-10"), freeGlobalKey("2026-10")} {
		if month := freeMonth(f, key); month.OutstandingMicroEUR != 0 || month.SettledMicroEUR != 9 {
			t.Fatalf("Free settlement changed wrong counter %v: %+v", key, month)
		}
	}

	legacy := admitReq("legacy-user", "legacy-q")
	legacy.CallID, legacy.Now = "legacy-call", now
	if res := f.admit(legacy); !res.Admitted {
		t.Fatalf("old count-only admission: %+v", res)
	}
	oldCall, found := f.call(legacy.CallID)
	if !found || oldCall.MoneyCounters != nil || oldCall.Intent.MoneyRequired || oldCall.Validate() != nil {
		t.Fatalf("old count-only call changed: %+v", oldCall)
	}
	if res := f.admit(legacy); !res.Replayed {
		t.Fatalf("old count-only replay failed: %+v", res)
	}
	late := admitReq("october-user", "october-q")
	late.CallID = "october-call"
	late.Now = time.Date(2026, 10, 31, 23, 59, 59, 999999999, time.UTC)
	if res := f.admit(late); !res.Admitted || res.AdmissionPeriodID != "2026-10" {
		t.Fatalf("October boundary was moved into November: %+v", res)
	}
	lateCall, _ := f.call(late.CallID)
	if !lateCall.AdmittedAt.Equal(late.Now.Truncate(time.Microsecond)) {
		t.Fatalf("October boundary admission instant: %s", lateCall.AdmittedAt)
	}
	early := inNovember(admitReq("november-user", "november-q"))
	early.CallID = "november-call"
	early.Now = time.Date(2026, 11, 1, 0, 0, 0, 999, time.UTC)
	if res := f.admit(early); !res.Admitted || res.AdmissionPeriodID != "2026-11" {
		t.Fatalf("November boundary was moved into October: %+v", res)
	}
	earlyCall, _ := f.call(early.CallID)
	if !earlyCall.AdmittedAt.Equal(early.Now.Truncate(time.Microsecond)) {
		t.Fatalf("November boundary admission instant: %s", earlyCall.AdmittedAt)
	}
	// The actual SDK read proves the DAL transaction committed a compatible
	// record, rather than merely returning nil from Transaction.Set.
	snapshot, err := client.Collection(dbo4aicloud.QuestionCallCollection).Doc(free.CallID).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var raw dbo4aicloud.QuestionCallDbo
	if err := snapshot.DataTo(&raw); err != nil || len(raw.MoneyCounters) != 2 {
		t.Fatalf("Go SDK could not decode committed Free call: %+v, %v", raw, err)
	}
}
