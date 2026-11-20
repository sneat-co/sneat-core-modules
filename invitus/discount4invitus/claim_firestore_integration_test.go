//go:build integration

package discount4invitus

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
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
					st, err := svc.ReadFirstDiscountTx(ctx, tx, askstage, a.payer, a.codeID)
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
		voucher, err := svc.MintVoucher(user("ann"), askstage, remote)
		require.NoError(t, err)
		errs := interleave(t, []struct{ payer, codeID, referrer, chargeRef string }{
			{"bob" + suffix, voucher.ID, ann, "ch-bob" + suffix},
			{"dan" + suffix, voucher.ID, ann, "ch-dan" + suffix},
		}, dbo4invitus.DiscountKindVoucher)
		exactlyOne(t, errs, ErrVoucherUsed)
	})

	t.Run("one payer, two codes", func(t *testing.T) {
		cara, eve := "cara"+suffix, "eve"+suffix
		a, err := svc.CreateDiscountCode(user("cara"), askstage, "youtube", remote)
		require.NoError(t, err)
		b, err := svc.CreateDiscountCode(user("eve"), askstage, "youtube", remote)
		require.NoError(t, err)
		payer := "fay" + suffix
		errs := interleave(t, []struct{ payer, codeID, referrer, chargeRef string }{
			{payer, a.ID, cara, "ch-a" + suffix},
			{payer, b.ID, eve, "ch-b" + suffix},
		}, dbo4invitus.DiscountKindCode)
		exactlyOne(t, errs, ErrUserDiscountUsed)
	})
}
