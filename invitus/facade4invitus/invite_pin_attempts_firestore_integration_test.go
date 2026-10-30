//go:build integration

package facade4invitus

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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/validation"
	"google.golang.org/api/option"
)

// What the memory DAL cannot show: guesses from separate instances, each with its
// own client, racing on one Firestore document. Every answer that depended on the
// PIN must be matched by a committed count, and there can be no more than the limit.
func TestInvitePinAttemptsHoldAcrossInstancesOnFirestore(t *testing.T) {
	host, project := os.Getenv("FIRESTORE_EMULATOR_HOST"), os.Getenv("GCLOUD_PROJECT")
	if host == "" || project == "" {
		t.Skip("test-owned Firestore emulator and GCLOUD_PROJECT required")
	}
	if (!strings.HasPrefix(host, "127.0.0.1:") && !strings.HasPrefix(host, "localhost:")) || !strings.HasPrefix(project, "demo-") {
		t.Fatal("refusing non-local or non-demo Firestore emulator")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	newInstance := func() *Service {
		client, err := firestore.NewClient(ctx, project, option.WithoutAuthentication())
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })
		return NewService(dalgo2firestore.NewDatabase("(default)", client))
	}
	inviteID := "attempts" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	admin := newInstance()
	require.NoError(t, admin.db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, NewInviteEntryWithDbo(inviteID, personalInviteForAttempts(shortPin, dbo4invitus.InviteStatusPending)).Record)
	}))
	t.Cleanup(func() {
		_ = admin.db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Delete(ctx, NewInviteKey(inviteID))
		})
	})

	_, err := admin.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: "missing" + inviteID, Pin: shortPin})
	assert.True(t, validation.IsBadRequestError(err), "an unknown invite is still a bad request through a transaction: %v", err)

	const guesses = 30
	instances := []*Service{newInstance(), newInstance(), newInstance()}
	var (
		mu                    sync.Mutex
		wrong, exceeded, fail int
		wg                    sync.WaitGroup
	)
	for i := 0; i < guesses; i++ {
		wg.Add(1)
		go func(service *Service) {
			defer wg.Done()
			_, err := service.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: inviteID, Pin: "9999"})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case errors.Is(err, ErrInviteAttemptsExceeded):
				exceeded++
			case errors.Is(err, facade.ErrForbidden):
				wrong++
			default:
				fail++ // lost the transaction race: fails closed and is no answer
			}
		}(instances[i%len(instances)])
	}
	wg.Wait()
	t.Logf("wrong=%d exceeded=%d failedClosed=%d", wrong, exceeded, fail)

	stored := storedInvite(t, admin.db, inviteID)
	assert.Equal(t, wrong, stored.PinFailures, "every PIN-dependent answer has its committed count")
	assert.LessOrEqual(t, wrong, invitePinAttemptLimit)

	for stored.PinFailures < invitePinAttemptLimit {
		_, err = admin.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: inviteID, Pin: "9999"})
		require.ErrorIs(t, err, facade.ErrForbidden)
		stored = storedInvite(t, admin.db, inviteID)
	}
	_, err = admin.GetSpaceJoinInfo(ctx, JoinInfoRequest{InviteID: inviteID, Pin: shortPin})
	assert.ErrorIs(t, err, ErrInviteAttemptsExceeded, "the right PIN is refused too")
}
