package referral4invitus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/firestorepolicy"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// protectedDB is an in-memory database behind the deployed placement policy:
// a write outside an approved placement fails.
func protectedDB(t *testing.T) (context.Context, dal.DB) {
	t.Helper()
	ctx, raw := sneatcoretesting.ContextWithMemoryDB(context.Background())
	db, err := firestorepolicy.ProtectRootCollections(raw)
	if err != nil {
		t.Fatal(err)
	}
	return facade.WithSneatDB(ctx, db), db
}

func TestProductRecordKey_ApprovedPath(t *testing.T) {
	if got := ProductRecordKey("u1", "askstage").String(); got != "users/u1/ext/invitus/products/askstage" {
		t.Fatalf("key = %s", got)
	}
}

func TestStore_RoundTripUnderPlacementPolicy(t *testing.T) {
	ctx, db := protectedDB(t)
	store := NewStore()
	fixed := Candidate{Kind: CandidateReferral, Code: testCode(1).Code, ReferrerID: "rR", Source: "x", At: t0}
	want := Record{FixedAt: t0.Add(time.Hour), Fixed: &fixed, Candidates: []Candidate{joinCandidate("rT", t0.Add(-time.Hour)), fixed}}
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		got, err := store.ReadTx(ctx, tx, "u1", "askstage")
		if err != nil || got.Fixed != nil || len(got.Candidates) != 0 {
			t.Fatalf("a missing record reads as zero: %+v, %v", got, err)
		}
		return store.WriteTx(ctx, tx, "u1", "askstage", want)
	})
	if err != nil {
		t.Fatalf("write under the placement policy: %v", err)
	}
	var got Record
	err = db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		got, err = store.ReadTx(ctx, tx, "u1", "askstage")
		return err
	})
	if err != nil || got.Fixed == nil || got.Fixed.ReferrerID != "rR" || !got.FixedAt.Equal(want.FixedAt) || len(got.Candidates) != 2 || got.Candidates[0].Kind != CandidateJoin {
		t.Fatalf("read back %+v, %v", got, err)
	}
}

func TestStore_RefusesInvalidRecordAndReportsReadFailure(t *testing.T) {
	ctx, db := protectedDB(t)
	err := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return NewStore().WriteTx(ctx, tx, "u1", "askstage", Record{Candidates: []Candidate{{Kind: "x"}}})
	})
	if err == nil || !strings.Contains(err.Error(), "candidates[0]") {
		t.Fatalf("an invalid record must never be written: %v", err)
	}
	if _, err := NewStore().ReadTx(ctx, &fakeReader{err: errors.New("down")}, "u1", "askstage"); err == nil {
		t.Fatal("a failed read must be reported")
	}
}

// End to end over the approved paths: R mints a link, C presents it at the
// first fix point, and the stored record names R.
func TestEndToEnd_MintThenFixPoint(t *testing.T) {
	ctx, db := protectedDB(t)
	cfg := Config{IDKey: testKey, Products: []string{"askstage"}, Store: NewStore()}
	mint, _ := NewMint(cfg)
	code, err := mint(facade.NewContextWithUserID(ctx, "rR"), "askstage", testClient)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	fix, _ := NewFixPoint(cfg)
	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		write, err := fix(ctx, tx, "askstage", "creator", ReferralCodes{{Code: code, Source: "x", At: t0}}, t0)
		if err != nil || write == nil {
			t.Fatalf("fix point: %v", err)
		}
		return write(ctx, tx)
	})
	if err != nil {
		t.Fatal(err)
	}
	var rec Record
	if err = db.Get(ctx, record.NewRecordWithData(ProductRecordKey("creator", "askstage"), &rec)); err != nil || rec.Fixed == nil || rec.Fixed.ReferrerID != "rR" {
		t.Fatalf("stored %+v, %v", rec, err)
	}
}

func testClient() dbmodels.RemoteClientInfo {
	return dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}
}
