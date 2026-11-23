//go:build integration

package discount4invitus

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/facade4invitus"
	"github.com/sneat-co/sneat-core-modules/invitus/referral4invitus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/option"
)

// Real Firestore serialisation, which the memory DAL lacks: two checkouts
// that read the same voucher (or the same payer) before either writes must
// not both reserve it. Each transaction's first attempt waits until both
// have read, so the reads truly interleave.
func TestDiscountClaimFirestoreEmulatorInterleavedReserves(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	db := dalgo2firestore.NewDatabase("(default)", client)
	ctx = facade.WithSneatDB(ctx, db)
	now := time.Now().UTC().Truncate(time.Second)
	svc, err := NewService(Config{IDKey: []byte(strings.Repeat("e", 32)), Now: func() time.Time { return now }})
	require.NoError(t, err)
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	user := func(name string) facade.ContextWithUser {
		return facade.NewContextWithUser(ctx, testUser{id: name + suffix})
	}

	// interleave runs one reserve per payer, all reading before any writes.
	interleave := func(t *testing.T, attempts []struct{ payer, codeID, referrer, chargeRef string }, kind string) []error {
		var ready sync.WaitGroup
		ready.Add(len(attempts))
		release := make(chan struct{})
		go func() { ready.Wait(); close(release) }()
		errs := make([]error, len(attempts))
		var done sync.WaitGroup
		for i, a := range attempts {
			done.Add(1)
			go func() {
				defer done.Done()
				first := true
				errs[i] = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					st, err := svc.ReadFirstDiscountTx(ctx, tx, amastage, a.payer, a.codeID)
					if first {
						first = false
						ready.Done()
						select {
						case <-release:
						case <-time.After(20 * time.Second):
						}
					}
					if err != nil {
						return err
					}
					return svc.ReserveFirstDiscount(ctx, tx, st, claimFor(kind, a.codeID, a.referrer, a.payer, a.chargeRef, now))
				})
			}()
		}
		done.Wait()
		return errs
	}
	exactlyOne := func(t *testing.T, errs []error, refusal error) {
		t.Helper()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else if !errors.Is(err, refusal) {
				t.Fatalf("unexpected error: %v", err)
			}
		}
		require.Equal(t, 1, ok, "exactly one reservation must win: %v", errs)
	}

	t.Run("one voucher, two payers", func(t *testing.T) {
		ann := "ann" + suffix
		voucher, err := svc.MintVoucher(user("ann"), amastage, remote)
		require.NoError(t, err)
		errs := interleave(t, []struct{ payer, codeID, referrer, chargeRef string }{
			{"bob" + suffix, voucher.ID, ann, "ch-bob" + suffix},
			{"dan" + suffix, voucher.ID, ann, "ch-dan" + suffix},
		}, dbo4invitus.DiscountKindVoucher)
		exactlyOne(t, errs, ErrVoucherUsed)
	})

	t.Run("one payer, two codes", func(t *testing.T) {
		cara, eve := "cara"+suffix, "eve"+suffix
		a, err := svc.CreateDiscountCode(user("cara"), amastage, "youtube", remote)
		require.NoError(t, err)
		b, err := svc.CreateDiscountCode(user("eve"), amastage, "youtube", remote)
		require.NoError(t, err)
		payer := "fay" + suffix
		errs := interleave(t, []struct{ payer, codeID, referrer, chargeRef string }{
			{payer, a.ID, cara, "ch-a" + suffix},
			{payer, b.ID, eve, "ch-b" + suffix},
		}, dbo4invitus.DiscountKindCode)
		exactlyOne(t, errs, ErrUserDiscountUsed)
	})

	// Consume, release and two concurrent counting runs over the real
	// `counted == false` query and the transactional write-back.
	t.Run("consume, release, concurrent counts", func(t *testing.T) {
		gus := "gus" + suffix
		code, err := svc.CreateDiscountCode(user("gus"), amastage, "x", remote)
		require.NoError(t, err)
		run := func(payer string, step func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, c dbo4invitus.DiscountClaim) error) {
			t.Helper()
			c := claimFor(dbo4invitus.DiscountKindCode, code.ID, gus, payer, "ch-"+payer, now)
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				st, err := svc.ReadFirstDiscountTx(ctx, tx, amastage, payer, code.ID)
				if err != nil {
					return err
				}
				return step(ctx, tx, st, c)
			}))
		}
		reserve := func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, c dbo4invitus.DiscountClaim) error {
			return svc.ReserveFirstDiscount(ctx, tx, st, c)
		}
		payers := []string{"p1" + suffix, "p2" + suffix, "p3" + suffix}
		for _, p := range payers {
			run(p, reserve)
		}
		run(payers[0], func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, c dbo4invitus.DiscountClaim) error {
			if err := svc.ConsumeFirstDiscount(ctx, tx, st, c, now); err != nil {
				return err
			}
			// A second write of the payer's record in the same commit.
			return svc.FixReferrerFromDiscount(ctx, tx, st, c, now)
		})
		run(payers[1], func(ctx context.Context, tx dal.ReadwriteTransaction, st *FirstDiscountState, c dbo4invitus.DiscountClaim) error {
			return svc.ReleaseFirstDiscount(ctx, tx, st, c, now)
		})
		var counting sync.WaitGroup
		countErrs := make([]error, 2)
		for i := range countErrs {
			counting.Add(1)
			go func() { defer counting.Done(); countErrs[i] = svc.CountCodeClaims(ctx, db, code.ID, time.Minute) }()
		}
		counting.Wait()
		require.NoError(t, errors.Join(countErrs...))
		got := facade4invitus.NewMassInviteEntry(code.ID)
		require.NoError(t, db.Get(ctx, got.Record))
		require.Equal(t, 1, got.Data.ReservedCount, "p3 still reserved")
		require.Equal(t, 1, got.Data.AcceptedCount, "p1 consumed; p2 released")
		var rec referral4invitus.Record
		require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			rec, err = referral4invitus.NewStore().ReadTx(ctx, tx, payers[0], amastage)
			return err
		}))
		require.NotNil(t, rec.Fixed)
		require.Equal(t, gus, rec.Fixed.ReferrerID)
		require.Equal(t, dbo4invitus.DiscountClaimConsumed, rec.DiscountClaim.Status, "both writes of the record landed")
		for _, p := range payers {
			c := new(dbo4invitus.CodeClaim)
			require.NoError(t, db.Get(ctx, record.NewRecordWithData(CodeClaimKey(code.ID, p), c)))
			require.True(t, c.Counted, p)
		}
	})

	// The expired-hold pass pages past a full page of live holds with a
	// DocumentID cursor (no composite index) on real Firestore.
	t.Run("expired hold behind a full page of live ones", func(t *testing.T) {
		hal := "hal" + suffix
		code, err := svc.CreateDiscountCode(user("hal"), amastage, "x", remote)
		require.NoError(t, err)
		require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			for i := range CountBatchSize + 1 {
				payer := fmt.Sprintf("a%03d", i) + suffix
				expires := now.Add(30 * time.Minute)
				if i == CountBatchSize {
					payer, expires = "z"+suffix, now.Add(time.Minute) // sorts last, expires first
				}
				c := &dbo4invitus.CodeClaim{DiscountClaim: claimFor(dbo4invitus.DiscountKindCode, code.ID, hal, payer, "ch-"+payer, now)}
				c.ExpiresAt = expires
				if err := tx.Set(ctx, record.NewRecordWithData(CodeClaimKey(code.ID, payer), c)); err != nil {
					return err
				}
			}
			return nil
		}))
		require.NoError(t, svc.CountCodeClaims(ctx, db, code.ID, time.Minute))
		later, err := NewService(Config{IDKey: []byte(strings.Repeat("e", 32)), Now: func() time.Time { return now.Add(3 * time.Minute) }})
		require.NoError(t, err)
		require.NoError(t, later.CountCodeClaims(ctx, db, code.ID, time.Minute))
		got := facade4invitus.NewMassInviteEntry(code.ID)
		require.NoError(t, db.Get(ctx, got.Record))
		require.Equal(t, CountBatchSize, got.Data.ReservedCount, "the expired hold after the first page is dropped")
	})
}
