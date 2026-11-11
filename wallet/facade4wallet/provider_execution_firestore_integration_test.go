//go:build integration

package facade4wallet

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
)

func providerEmulatorDB(t *testing.T) dal.DB {
	t.Helper()
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("owned loopback FIRESTORE_EMULATOR_HOST and demo- GCLOUD_PROJECT required")
	}
	c, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	t.Cleanup(cancel)
	client, err := firestore.NewClient(c, project)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return dalgo2firestore.NewDatabase("(default)", client)
}

func TestProviderWalletFirestoreExecutionOrders(t *testing.T) {
	for _, early := range []bool{false, true} {
		t.Run(fmt.Sprint(early), func(t *testing.T) {
			providerFullOrders(t, providerEmulatorDB(t), fmt.Sprintf("provider-sdk-%t-%d", early, time.Now().UnixNano()), early)
		})
	}
}

// Both SDK transactions read the same original user/source/event before either
// writes. A genuine backend commit conflict must retry one callback. This is
// deliberately not a synthetic Aborted error or memory callback retry claim.
func TestProviderWalletFirestoreDuplicateCommitRetry(t *testing.T) {
	db := providerEmulatorDB(t)
	registerCommittedMeScope(t)
	t.Cleanup(dbo4wallet.ResetScopeRegistry)
	user := fmt.Sprintf("provider-retry-%d", time.Now().UnixNano())
	seedInvoiceUser(t, db, user)
	req := providerRequest(user)
	initPersistedWallet(t, db, user, req.Source.Currency, 100, 0, 100, 0, 1000, 0)
	providerRun(t, db, req, 0, 0)
	providerRun(t, db, providerAbsorb(req, 1), 0, 0)
	full := providerFull(req)
	barrier := make(chan struct{})
	var firstReads, attempts, freshReplay atomic.Int32
	base := providerExplicitPlan(t, 100, 100)
	participant := providerPrepare(func(c context.Context, r dal.ReadSession, f ProviderWalletFacts) (ProviderWalletPlan, error) {
		attempts.Add(1)
		if f.StoredEvent == nil {
			if firstReads.Add(1) == 2 {
				close(barrier)
			}
			select {
			case <-barrier:
			case <-c.Done():
				return ProviderWalletPlan{}, c.Err()
			}
		} else {
			if f.StoredEvent.Status == dbo4wallet.ProviderWalletApplied && f.Wallet.Seq == 4 {
				freshReplay.Add(1)
			}
		}
		return base(c, r, f)
	})
	c, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	type result struct {
		o   ProviderWalletOutcome
		err error
	}
	done := make(chan result, 2)
	for range 2 {
		go func() {
			ordered := &providerOrderDB{DB: db}
			ctx := facade.NewContextWithUserID(facade.WithSneatDB(c, ordered), user)
			out, err := ExecuteProviderWallet(ctx, full, participant)
			done <- result{out, err}
		}()
	}
	replayed := 0
	for range 2 {
		select {
		case r := <-done:
			if r.err != nil {
				t.Fatal(r.err)
			}
			if r.o.Replayed {
				replayed++
			}
		case <-c.Done():
			t.Fatal(c.Err())
		}
	}
	if attempts.Load() < 3 || freshReplay.Load() == 0 || replayed != 1 {
		t.Fatalf("no actual retry/fresh event replay: attempts=%d fresh=%d replayed=%d", attempts.Load(), freshReplay.Load(), replayed)
	}
	w := readPersistedUserWallet(t, db, user, req.Source.Currency)
	if w.Balance != 100 || w.CashIn != 200 || w.CashOut != 100 || w.Seq != 4 {
		t.Fatalf("duplicate actual commit moved twice %+v", w)
	}
}
