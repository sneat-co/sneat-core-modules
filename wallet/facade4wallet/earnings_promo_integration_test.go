//go:build integration

package facade4wallet

import (
	"context"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud.google.com/go/firestore"
	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo2firestore"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/wallet/dbo4wallet"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
	"github.com/strongo/random"
	"google.golang.org/api/option"
)

func newWalletEmulatorDB(t *testing.T) dal.DB {
	t.Helper()
	emulatorHost := os.Getenv("FIRESTORE_EMULATOR_HOST")
	if emulatorHost == "" {
		t.Skip("FIRESTORE_EMULATOR_HOST is not set")
	}
	host, _, err := net.SplitHostPort(emulatorHost)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	project := os.Getenv("GCLOUD_PROJECT")
	require.True(t, strings.HasPrefix(project, "demo-"))
	client, err := firestore.NewClient(t.Context(), project, option.WithoutAuthentication())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	return dalgo2firestore.NewDatabase("(default)", client)
}

func TestEarningsFirestoreEmulatorRoundtrip(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "earnings-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	now := time.Now().UTC()
	req := RecordEarningRequest{
		EarningID:  "emu-earn-1",
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "committedme",
		ProductRef: "attr/emu-earn-1",
		Currency:   dbo4wallet.EUR,
		Amount:     1000,
		BaseMinor:  10000,
		BaseKind:   dbo4wallet.EarningBaseKindAfterVAT,
		RateBP:     1000,
		EarnedAt:   now.Add(-2 * time.Hour),
		ReleaseAt:  now.Add(-time.Hour),
	}

	held, err := RecordEarning(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1000, held)

	afterRecord := readCommittedWallet(t, db, userID, "committedme:EUR")
	require.Equal(t, 1000, afterRecord.Held)
	require.Equal(t, 0, afterRecord.EarnedIn)
	require.Equal(t, 0, afterRecord.Balance)

	released, more, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)
	require.False(t, more)

	afterRelease := readCommittedWallet(t, db, userID, "committedme:EUR")
	require.Equal(t, 0, afterRelease.Held)
	require.Equal(t, 1000, afterRelease.EarnedIn)
	require.Equal(t, 1000, afterRelease.Balance)

	stored := getEarning(t, db, userID, req.EarningID)
	require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
	require.NotNil(t, stored.ReleasedAt)

	released, more, err = ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 0, released)
	require.False(t, more)
}

func TestEarningsCancelFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)

	t.Run("SwitchOffPastReleaseAt", func(t *testing.T) {
		userID := "earn-can-off-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-off-1",
			Kind:       dbo4wallet.EarningKindReferralCommission,
			Product:    "committedme",
			ProductRef: "show/emu-off-1",
			Currency:   dbo4wallet.EUR,
			Amount:     1475,
			BaseMinor:  5900,
			BaseKind:   dbo4wallet.EarningBaseKindGrossPaid,
			RateBP:     2500,
			EarnedAt:   now.Add(-48 * time.Hour),
			ReleaseAt:  now.Add(-24 * time.Hour),
		}
		held, err := RecordEarning(ctx, req)
		require.NoError(t, err)
		require.Equal(t, 1475, held)

		res, err := CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "full payment reversal while switch off",
			ReleaseEnabled: false,
		})
		require.NoError(t, err)
		require.False(t, res.Released)
		require.Equal(t, 0, res.Held)

		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 0, after.Balance)
		require.Equal(t, 0, after.EarnedIn)

		stored := getEarning(t, db, userID, req.EarningID)
		require.Equal(t, dbo4wallet.EarningStatusCancelled, stored.Status)
		require.NotNil(t, stored.CancelledAt)
		require.Nil(t, stored.ReleasedAt)
		require.Equal(t, "full payment reversal while switch off", stored.CancelReason)
		require.Equal(t, 5900, stored.BaseMinor)
		require.Equal(t, dbo4wallet.EarningBaseKindGrossPaid, stored.BaseKind)
		require.NoError(t, stored.Validate())

		txns, err := ListUserTransactions(ctx, 0)
		require.NoError(t, err)
		require.Empty(t, txns)

		// ReleaseDueEarnings must never release the cancelled earning.
		released, more, err := ReleaseDueEarnings(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, released)
		require.False(t, more)

		// Second cancel returns ErrAlreadyProcessed.
		_, err = CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "duplicate",
			ReleaseEnabled: false,
		})
		require.ErrorIs(t, err, ErrAlreadyProcessed)
	})

	t.Run("SwitchOnBeforeReleaseAt", func(t *testing.T) {
		userID := "earn-can-on-pre-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-on-pre-1",
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/emu-on-pre-1",
			Currency:   dbo4wallet.EUR,
			Amount:     5000,
			EarnedAt:   now.Add(-time.Hour),
			ReleaseAt:  now.Add(24 * time.Hour),
		}
		held, err := RecordEarning(ctx, req)
		require.NoError(t, err)
		require.Equal(t, 5000, held)

		res, err := CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "cancelled before hold end",
			ReleaseEnabled: true,
		})
		require.NoError(t, err)
		require.False(t, res.Released)
		require.Equal(t, 0, res.Held)

		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 0, after.Balance)
		require.Equal(t, 0, after.EarnedIn)

		stored := getEarning(t, db, userID, req.EarningID)
		require.Equal(t, dbo4wallet.EarningStatusCancelled, stored.Status)
		require.NotNil(t, stored.CancelledAt)
		require.Nil(t, stored.ReleasedAt)
	})

	t.Run("SwitchOnAfterReleaseAtAlreadyReleased", func(t *testing.T) {
		userID := "earn-can-on-rel-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-on-rel-1",
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/emu-on-rel-1",
			Currency:   dbo4wallet.EUR,
			Amount:     3000,
			EarnedAt:   now.Add(-2 * time.Hour),
			ReleaseAt:  now.Add(-time.Hour),
		}
		_, err := RecordEarning(ctx, req)
		require.NoError(t, err)

		released, more, err := ReleaseDueEarnings(ctx)
		require.NoError(t, err)
		require.Equal(t, 1, released)
		require.False(t, more)

		_, err = CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "late dispute",
			ReleaseEnabled: true,
		})
		require.ErrorIs(t, err, ErrEarningNotCancellable)

		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 3000, after.Balance)
		require.Equal(t, 3000, after.EarnedIn)
	})

	t.Run("SwitchOnDormantReleaseThenRefuse", func(t *testing.T) {
		userID := "earn-can-dormant-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-dormant-1",
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/emu-dormant-1",
			Currency:   dbo4wallet.EUR,
			Amount:     4200,
			EarnedAt:   now.Add(-2 * time.Hour),
			ReleaseAt:  now.Add(-time.Hour),
		}
		_, err := RecordEarning(ctx, req)
		require.NoError(t, err)

		// Dormant payee: never called ReleaseDueEarnings; cancel with switch ON must release and commit.
		res, err := CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "late complaint",
			ReleaseEnabled: true,
		})
		require.NoError(t, err)
		require.True(t, res.Released)
		require.Equal(t, 0, res.Held)

		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 4200, after.Balance)
		require.Equal(t, 4200, after.EarnedIn)

		stored := getEarning(t, db, userID, req.EarningID)
		require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
		require.NotNil(t, stored.ReleasedAt)
		require.Nil(t, stored.CancelledAt)
		require.Empty(t, stored.CancelReason)
		require.NoError(t, stored.Validate())

		txns, err := ListUserTransactions(ctx, 0)
		require.NoError(t, err)
		require.Len(t, txns, 1)
		require.Equal(t, EarningReleaseOperation, txns[0].Data.Operation)
		require.Equal(t, dbo4wallet.TransactionTypeCredit, txns[0].Data.Type)
		require.Equal(t, 4200, txns[0].Data.Amount)
		require.Equal(t, 4200, txns[0].Data.Balance)

		// Follow-up cancel sees released and returns ErrEarningNotCancellable.
		_, err = CancelEarning(ctx, CancelEarningRequest{
			EarningID:      req.EarningID,
			Reason:         "retry",
			ReleaseEnabled: true,
		})
		require.ErrorIs(t, err, ErrEarningNotCancellable)
	})

	t.Run("ThreePhaseTxReadsBeforeWrites", func(t *testing.T) {
		userID := "earn-can-3phase-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		type callerDoc struct {
			State string `firestore:"state"`
		}
		callerKey := dal4userus.NewUserExtKey(userID, "paymentus")
		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-3phase-1",
			Kind:       dbo4wallet.EarningKindReferralCommission,
			Product:    "committedme",
			ProductRef: "show/emu-3phase-1",
			Currency:   dbo4wallet.EUR,
			Amount:     651,
			BaseMinor:  6505,
			BaseKind:   dbo4wallet.EarningBaseKindCreatorEarnings,
			RateBP:     1000,
			EarnedAt:   now.Add(-time.Hour),
			ReleaseAt:  now.Add(24 * time.Hour),
		}

		// RecordEarningTx inside a 3-phase Firestore transaction:
		// Phase 1 read -> Phase 2 RecordEarningTx -> Phase 3 write-only close.
		var held int
		err := facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			// Phase 1: read non-wallet record (not found yet).
			doc := new(callerDoc)
			if getErr := tx.Get(txCtx, record.NewRecordWithData(callerKey, doc)); getErr != nil && !record.IsNotFound(getErr) {
				return getErr
			}
			// Phase 2: single wallet op.
			ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
			if wErr := dal4userus.RunUserWorkerTx(ctxWithUser, tx, ctx.User(), true, func(wCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var rErr error
				held, rErr = RecordEarningTx(wCtx, tx, params, req)
				return rErr
			}); wErr != nil {
				return wErr
			}
			// Phase 3: write-only close.
			return tx.Set(txCtx, record.NewRecordWithData(callerKey, &callerDoc{State: "claimed"}))
		})
		require.NoError(t, err)
		require.Equal(t, 651, held)

		// CancelEarningTx inside a 3-phase Firestore transaction:
		// Phase 1 read -> Phase 2 CancelEarningTx -> Phase 3 write-only close.
		var cancelRes CancelEarningResult
		err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			doc := new(callerDoc)
			if getErr := tx.Get(txCtx, record.NewRecordWithData(callerKey, doc)); getErr != nil {
				return getErr
			}
			require.Equal(t, "claimed", doc.State)

			ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
			if wErr := dal4userus.RunUserWorkerTx(ctxWithUser, tx, ctx.User(), true, func(wCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var cErr error
				cancelRes, cErr = CancelEarningTx(wCtx, tx, params, CancelEarningRequest{
					EarningID:      req.EarningID,
					Reason:         "3-phase cancel",
					ReleaseEnabled: true,
				})
				return cErr
			}); wErr != nil {
				return wErr
			}
			// Phase 3: write-only close. When Released is true, the cancel was
			// refused (dormant earning released instead), so do not mark the
			// caller state as cancelled.
			if cancelRes.Released {
				return nil
			}
			return tx.Set(txCtx, record.NewRecordWithData(callerKey, &callerDoc{State: "cancelled"}))
		})
		require.NoError(t, err)
		require.False(t, cancelRes.Released)
		require.Equal(t, 0, cancelRes.Held)

		doc := new(callerDoc)
		require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(callerKey, doc)))
		require.Equal(t, "cancelled", doc.State)
		require.Equal(t, dbo4wallet.EarningStatusCancelled, getEarning(t, db, userID, req.EarningID).Status)
	})

	t.Run("ThreePhaseTxDormantRelease", func(t *testing.T) {
		userID := "earn-can-3phase-dormant-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		type callerDoc struct {
			State string `firestore:"state"`
		}
		callerKey := dal4userus.NewUserExtKey(userID, "paymentus")
		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-3phase-dormant-1",
			Kind:       dbo4wallet.EarningKindReferralCommission,
			Product:    "committedme",
			ProductRef: "show/emu-3phase-dormant-1",
			Currency:   dbo4wallet.EUR,
			Amount:     651,
			BaseMinor:  6505,
			BaseKind:   dbo4wallet.EarningBaseKindCreatorEarnings,
			RateBP:     1000,
			EarnedAt:   now.Add(-2 * time.Hour),
			ReleaseAt:  now.Add(-time.Hour),
		}

		// RecordEarningTx inside a 3-phase Firestore transaction.
		var held int
		err := facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			doc := new(callerDoc)
			if getErr := tx.Get(txCtx, record.NewRecordWithData(callerKey, doc)); getErr != nil && !record.IsNotFound(getErr) {
				return getErr
			}
			ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
			if wErr := dal4userus.RunUserWorkerTx(ctxWithUser, tx, ctx.User(), true, func(wCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var rErr error
				held, rErr = RecordEarningTx(wCtx, tx, params, req)
				return rErr
			}); wErr != nil {
				return wErr
			}
			return tx.Set(txCtx, record.NewRecordWithData(callerKey, &callerDoc{State: "claimed"}))
		})
		require.NoError(t, err)
		require.Equal(t, 651, held)

		// CancelEarningTx on a dormant earning (ReleaseAt in the past, switch ON):
		// Phase 3 branches on cancelRes.Released and does NOT mark caller cancelled.
		var cancelRes CancelEarningResult
		err = facade.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			doc := new(callerDoc)
			if getErr := tx.Get(txCtx, record.NewRecordWithData(callerKey, doc)); getErr != nil {
				return getErr
			}
			require.Equal(t, "claimed", doc.State)

			ctxWithUser := facade.NewContextWithUser(txCtx, ctx.User())
			if wErr := dal4userus.RunUserWorkerTx(ctxWithUser, tx, ctx.User(), true, func(wCtx facade.ContextWithUser, tx dal.ReadwriteTransaction, params *dal4userus.UserWorkerParams) error {
				var cErr error
				cancelRes, cErr = CancelEarningTx(wCtx, tx, params, CancelEarningRequest{
					EarningID:      req.EarningID,
					Reason:         "3-phase dormant cancel",
					ReleaseEnabled: true,
				})
				return cErr
			}); wErr != nil {
				return wErr
			}
			if cancelRes.Released {
				return nil
			}
			return tx.Set(txCtx, record.NewRecordWithData(callerKey, &callerDoc{State: "cancelled"}))
		})
		require.NoError(t, err)
		require.True(t, cancelRes.Released)
		require.Equal(t, 0, cancelRes.Held)

		doc := new(callerDoc)
		require.NoError(t, db.Get(t.Context(), record.NewRecordWithData(callerKey, doc)))
		require.Equal(t, "claimed", doc.State)

		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 651, after.Balance)
		require.Equal(t, 651, after.EarnedIn)

		stored := getEarning(t, db, userID, req.EarningID)
		require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
		require.NotNil(t, stored.ReleasedAt)
		require.Nil(t, stored.CancelledAt)
		require.Empty(t, stored.CancelReason)
		require.NoError(t, stored.Validate())

		txns, err := ListUserTransactions(ctx, 0)
		require.NoError(t, err)
		require.Len(t, txns, 1)
		require.Equal(t, dbo4wallet.TransactionTypeCredit, txns[0].Data.Type)
		require.Equal(t, EarningReleaseOperation, txns[0].Data.Operation)
		require.Equal(t, 651, txns[0].Data.Amount)
		require.Equal(t, 651, txns[0].Data.Balance)
	})

	t.Run("ConcurrentReleaseAndCancelRace_SwitchOn", func(t *testing.T) {
		userID := "earn-race-on-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-race-on-1",
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/emu-race-on-1",
			Currency:   dbo4wallet.EUR,
			Amount:     2500,
			EarnedAt:   now.Add(-2 * time.Hour),
			ReleaseAt:  now.Add(-time.Hour),
		}
		_, err := RecordEarning(ctx, req)
		require.NoError(t, err)

		start := make(chan struct{})
		var (
			wg         sync.WaitGroup
			releasedN  int
			releaseErr error
			cancelRes  CancelEarningResult
			cancelErr  error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			releasedN, _, releaseErr = ReleaseDueEarnings(ctx)
		}()
		go func() {
			defer wg.Done()
			<-start
			cancelRes, cancelErr = CancelEarning(ctx, CancelEarningRequest{
				EarningID:      req.EarningID,
				Reason:         "concurrent dispute",
				ReleaseEnabled: true,
			})
		}()
		close(start)
		wg.Wait()

		require.NoError(t, releaseErr)
		// Exactly one transaction performed the release.
		if releasedN == 1 {
			require.ErrorIs(t, cancelErr, ErrEarningNotCancellable)
		} else {
			require.Equal(t, 0, releasedN)
			require.NoError(t, cancelErr)
			require.True(t, cancelRes.Released)
		}

		// Final state is identical in both interleavings: released once, 1 credit txn.
		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		require.Equal(t, 0, after.Held)
		require.Equal(t, 2500, after.Balance)
		require.Equal(t, 2500, after.EarnedIn)
		stored := getEarning(t, db, userID, req.EarningID)
		require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
		require.NotNil(t, stored.ReleasedAt)
		txns, err := ListUserTransactions(ctx, 0)
		require.NoError(t, err)
		require.Len(t, txns, 1)
	})

	t.Run("ConcurrentReleaseAndCancelRace_SwitchOff", func(t *testing.T) {
		userID := "earn-race-off-" + random.ID(12)
		seedInvoiceUser(t, db, userID)
		ctx := invoiceContext(db, userID)

		now := time.Now().UTC()
		req := RecordEarningRequest{
			EarningID:  "emu-race-off-1",
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/emu-race-off-1",
			Currency:   dbo4wallet.EUR,
			Amount:     2500,
			EarnedAt:   now.Add(-2 * time.Hour),
			ReleaseAt:  now.Add(-time.Hour),
		}
		_, err := RecordEarning(ctx, req)
		require.NoError(t, err)

		start := make(chan struct{})
		var (
			wg         sync.WaitGroup
			releasedN  int
			releaseErr error
			cancelRes  CancelEarningResult
			cancelErr  error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			releasedN, _, releaseErr = ReleaseDueEarnings(ctx)
		}()
		go func() {
			defer wg.Done()
			<-start
			cancelRes, cancelErr = CancelEarning(ctx, CancelEarningRequest{
				EarningID:      req.EarningID,
				Reason:         "concurrent switch-off cancel",
				ReleaseEnabled: false,
			})
		}()
		close(start)
		wg.Wait()

		require.NoError(t, releaseErr)
		after := readCommittedWallet(t, db, userID, "committedme:EUR")
		stored := getEarning(t, db, userID, req.EarningID)
		txns, err := ListUserTransactions(ctx, 0)
		require.NoError(t, err)

		if releasedN == 1 {
			require.ErrorIs(t, cancelErr, ErrEarningNotCancellable)
			require.Equal(t, 0, after.Held)
			require.Equal(t, 2500, after.Balance)
			require.Equal(t, 2500, after.EarnedIn)
			require.Equal(t, dbo4wallet.EarningStatusReleased, stored.Status)
			require.Len(t, txns, 1)
		} else {
			require.Equal(t, 0, releasedN)
			require.NoError(t, cancelErr)
			require.False(t, cancelRes.Released)
			require.Equal(t, 0, after.Held)
			require.Equal(t, 0, after.Balance)
			require.Equal(t, 0, after.EarnedIn)
			require.Equal(t, dbo4wallet.EarningStatusCancelled, stored.Status)
			require.Empty(t, txns)
		}
	})
}

func TestPromoCreditFirestoreEmulatorRoundtrip(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Product:                 "sneat",
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	cet := time.FixedZone("CET", 3600)
	exp := time.Now().Add(24*time.Hour + 456*time.Nanosecond).In(cet)
	wantExp := dbo4wallet.CanonicalTime(exp)
	source := dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-1"}

	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-g1",
		ExpiresAt:      &exp,
		Source:         source,
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	afterGrant := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 1000, afterGrant.Balance)
	require.Equal(t, 500, afterGrant.PromoAmount)
	require.Len(t, afterGrant.Promos, 1)
	require.NotNil(t, afterGrant.Promos[0].ExpiresAt)
	require.True(t, afterGrant.Promos[0].ExpiresAt.Equal(wantExp), "after grant ExpiresAt=%v want=%v", afterGrant.Promos[0].ExpiresAt, wantExp)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	afterPay := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 700, afterPay.Balance)
	require.Equal(t, 0, afterPay.PromoAmount)
	require.Len(t, afterPay.Promos, 1)
	require.Equal(t, 500, afterPay.Promos[0].Redeemed)
	require.Equal(t, 0, afterPay.Promos[0].Remaining)
	require.NotNil(t, afterPay.Promos[0].ExpiresAt)
	require.True(t, afterPay.Promos[0].ExpiresAt.Equal(wantExp), "after pay ExpiresAt=%v want=%v", afterPay.Promos[0].ExpiresAt, wantExp)

	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-p1"})
	require.NoError(t, err)
	require.Equal(t, 500, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Equal(t, 0, cancelRes.ForfeitedPromo)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 500, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 1000, afterCancel.Balance)
	require.Equal(t, 500, afterCancel.PromoAmount)
	require.Len(t, afterCancel.Promos, 1)
	got := afterCancel.Promos[0]
	require.Equal(t, "promo-emu-g1", got.ID)
	require.Equal(t, 500, got.Amount)
	require.Equal(t, 0, got.Redeemed)
	require.Equal(t, 500, got.Remaining)
	require.Equal(t, dbo4wallet.EUR, got.Currency)
	require.Equal(t, source, got.Source)
	require.NotNil(t, got.ExpiresAt)
	require.True(t, got.ExpiresAt.Equal(wantExp), "after cancel ExpiresAt=%v want=%v", got.ExpiresAt, wantExp)
	require.True(t, got.GrantedAt.Equal(afterGrant.Promos[0].GrantedAt))
	require.Equal(t, afterGrant.Promos, afterCancel.Promos)
}

const emulatorPromoExpiryTTL = 5 * time.Second

func TestPromoCreditFirestoreEmulatorExpiredCancelForfeit(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-exp-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Product:                 "sneat",
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	exp := time.Now().UTC().Add(emulatorPromoExpiryTTL)
	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-exp-g1",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-exp-1"},
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-exp-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	if wait := time.Until(exp.Add(200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}

	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-exp-p1"})
	require.NoError(t, err)
	require.Equal(t, 500, cancelRes.ForfeitedPromo)
	require.Equal(t, 0, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Empty(t, cancelRes.MissingPromoCredits)
	require.Empty(t, cancelRes.MissingPromoUses)
	require.Equal(t, []PrunedPromoCredit{{CreditID: "promo-emu-exp-g1", Remaining: 0}}, cancelRes.PrunedPromoCredits)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 0, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Empty(t, afterCancel.Promos)
	require.Equal(t, 0, afterCancel.PromoAmount)
	require.Equal(t, 1000, afterCancel.Balance)
}

func TestPromoCreditFirestoreEmulatorPrunedCancelGrantRecord(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "promo-pruned-emu-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	ctx := invoiceContext(db, userID)

	_, bal, err := TopupUserWallet(ctx, TopupUserWalletRequest{
		Product:                 "sneat",
		Currency:                dbo4wallet.EUR,
		Amount:                  1000,
		PaymentProviderChargeID: "topup-" + userID,
		PaymentMode:             PaymentModeTest,
	})
	require.NoError(t, err)
	require.Equal(t, 1000, bal)

	exp := time.Now().UTC().Add(emulatorPromoExpiryTTL)
	promoAmt, err := GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Amount:         500,
		IdempotencyKey: "promo-emu-pruned-g1",
		ExpiresAt:      &exp,
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceInvite, ID: "inv-emu-pruned-1"},
	})
	require.NoError(t, err)
	require.Equal(t, 500, promoAmt)

	payRes, err := PayFromWallet(ctx, WalletPurchaseRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Price:          800,
		IdempotencyKey: "promo-emu-pruned-p1",
		Operation:      "show-fee",
	})
	require.NoError(t, err)
	require.Equal(t, 500, payRes.Promo)
	require.Equal(t, 300, payRes.Paid)
	require.Equal(t, 700, payRes.Balance)
	require.Equal(t, 0, payRes.PromoAmount)

	if wait := time.Until(exp.Add(200 * time.Millisecond)); wait > 0 {
		time.Sleep(wait)
	}

	// Second promo write after expiry prunes promo-emu-pruned-g1 from the user's wallet.
	promoAmt, err = GrantPromoCredit(ctx, GrantPromoCreditRequest{
		Product:        "sneat",
		Currency:       dbo4wallet.EUR,
		Amount:         200,
		IdempotencyKey: "promo-emu-pruned-g2",
		Source:         dbo4wallet.PromoSource{Kind: dbo4wallet.PromoSourceOperator, ID: "op-emu-pruned-2"},
	})
	require.NoError(t, err)
	require.Equal(t, 200, promoAmt)

	afterPrune := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.Equal(t, 700, afterPrune.Balance)
	require.Equal(t, 200, afterPrune.PromoAmount)
	require.Len(t, afterPrune.Promos, 1)
	require.Equal(t, "promo-emu-pruned-g2", afterPrune.Promos[0].ID)

	// Cancel the first purchase: promo-emu-pruned-g1 is absent on entry, so
	// CancelWalletPurchaseTx must read its grant idempotency record in Firestore
	// before any write, forfeit the promo part, and restore the paid part.
	cancelRes, err := CancelWalletPurchase(ctx, CancelWalletPurchaseRequest{PurchaseKey: "promo-emu-pruned-p1"})
	require.NoError(t, err)
	require.Equal(t, []string{"promo-emu-pruned-g1"}, cancelRes.MissingPromoCredits)
	require.Equal(t, []dbo4wallet.PromoUse{{CreditID: "promo-emu-pruned-g1", Amount: 500}}, cancelRes.MissingPromoUses)
	require.Equal(t, 500, cancelRes.ForfeitedPromo)
	require.Equal(t, 0, cancelRes.Promo)
	require.Equal(t, 300, cancelRes.Paid)
	require.Empty(t, cancelRes.PrunedPromoCredits)
	require.Equal(t, 1000, cancelRes.Balance)
	require.Equal(t, 200, cancelRes.PromoAmount)

	afterCancel := readCommittedWallet(t, db, userID, dbo4wallet.EUR)
	require.NoError(t, afterCancel.Validate())
	require.Equal(t, 1000, afterCancel.Balance)
	require.Equal(t, 200, afterCancel.PromoAmount)
	require.Len(t, afterCancel.Promos, 1)
	require.Equal(t, "promo-emu-pruned-g2", afterCancel.Promos[0].ID)
	require.Equal(t, 200, afterCancel.Promos[0].Remaining)
	require.Equal(t, 0, afterCancel.Promos[0].Redeemed)

	purchase := new(dbo4wallet.WalletPurchaseDbo)
	err = db.Get(t.Context(), record.NewRecordWithData(newWalletIdempotencyKey(userID, "promo-emu-pruned-p1"), purchase))
	require.NoError(t, err)
	require.NotNil(t, purchase.CancelledAt)
}

func TestListEarningsFirestoreEmulator(t *testing.T) {
	db := newWalletEmulatorDB(t)
	userID := "earn-list-emu-" + random.ID(12)
	otherUserID := "earn-list-other-" + random.ID(12)
	seedInvoiceUser(t, db, userID)
	seedInvoiceUser(t, db, otherUserID)
	ctx := invoiceContext(db, userID)
	otherCtx := invoiceContext(db, otherUserID)

	now := time.Now().UTC().Truncate(time.Microsecond)
	tOld := now.Add(-6 * time.Hour)
	tMid := now.Add(-4 * time.Hour)
	tTie := now.Add(-2 * time.Hour)

	// 1. Oldest committedme earning -> released.
	_, err := RecordEarning(ctx, RecordEarningRequest{
		EarningID:  "cm-1-released",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/s1",
		Currency:   dbo4wallet.EUR,
		Amount:     1713,
		EarnedAt:   tOld,
		ReleaseAt:  now.Add(-time.Hour),
	})
	require.NoError(t, err)
	released, more, err := ReleaseDueEarnings(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, released)
	require.False(t, more)

	// 2. Middle committedme earning -> cancelled.
	_, err = RecordEarning(ctx, RecordEarningRequest{
		EarningID:  "cm-2-cancelled",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/s2",
		Currency:   dbo4wallet.EUR,
		Amount:     2500,
		EarnedAt:   tMid,
		ReleaseAt:  now.Add(30 * 24 * time.Hour),
	})
	require.NoError(t, err)
	_, err = CancelEarning(ctx, CancelEarningRequest{
		EarningID:      "cm-2-cancelled",
		Reason:         "complaint upheld",
		ReleaseEnabled: true,
	})
	require.NoError(t, err)

	// 3. Three committedme held earnings sharing the exact same earnedAt (tTie)
	//    to exercise both Part 1 (same-timestamp StartAfter) and Part 2 (older)
	//    against the real Firestore emulator.
	for _, id := range []string{"cm-3-tie-a", "cm-3-tie-b", "cm-3-tie-c"} {
		_, err = RecordEarning(ctx, RecordEarningRequest{
			EarningID:  id,
			Kind:       dbo4wallet.EarningKindService,
			Product:    "committedme",
			ProductRef: "session/" + id,
			Currency:   dbo4wallet.EUR,
			Amount:     3000,
			EarnedAt:   tTie,
			ReleaseAt:  now.Add(30 * 24 * time.Hour),
		})
		require.NoError(t, err)
	}

	// 4. Other product (qnastage referral commission) for same user.
	_, err = RecordEarning(ctx, RecordEarningRequest{
		EarningID:  "qna-ref-1",
		Kind:       dbo4wallet.EarningKindReferralCommission,
		Product:    "qnastage",
		ProductRef: "show/qna-1",
		Currency:   dbo4wallet.EUR,
		Amount:     1475,
		BaseMinor:  5900,
		BaseKind:   dbo4wallet.EarningBaseKindGrossPaid,
		RateBP:     2500,
		EarnedAt:   now.Add(-time.Hour),
		ReleaseAt:  now.Add(120 * 24 * time.Hour),
	})
	require.NoError(t, err)

	// 5. Same product (committedme) for a different user.
	_, err = RecordEarning(otherCtx, RecordEarningRequest{
		EarningID:  "cm-other-user",
		Kind:       dbo4wallet.EarningKindService,
		Product:    "committedme",
		ProductRef: "session/other",
		Currency:   dbo4wallet.EUR,
		Amount:     4000,
		EarnedAt:   now.Add(-30 * time.Minute),
		ReleaseAt:  now.Add(30 * 24 * time.Hour),
	})
	require.NoError(t, err)

	// Paginate committedme with limit=2 across 3 pages:
	//   Page 1: [cm-3-tie-c, cm-3-tie-b]
	//   Page 2: [cm-3-tie-a, cm-2-cancelled]
	//   Page 3: [cm-1-released], NextCursor == nil
	p1, err := ListEarnings(ctx, ListEarningsRequest{Product: "committedme", Limit: 2})
	require.NoError(t, err)
	require.Len(t, p1.Items, 2)
	require.Equal(t, "cm-3-tie-c", p1.Items[0].ID)
	require.Equal(t, "cm-3-tie-b", p1.Items[1].ID)
	require.Equal(t, dbo4wallet.EarningStatusHeld, p1.Items[0].Data.Status)
	require.NotNil(t, p1.NextCursor)
	require.Equal(t, "cm-3-tie-b", p1.NextCursor.ID)
	require.True(t, p1.NextCursor.EarnedAt.Equal(tTie))

	p2, err := ListEarnings(ctx, ListEarningsRequest{Product: "committedme", Cursor: p1.NextCursor, Limit: 2})
	require.NoError(t, err)
	require.Len(t, p2.Items, 2)
	require.Equal(t, "cm-3-tie-a", p2.Items[0].ID)
	require.Equal(t, "cm-2-cancelled", p2.Items[1].ID)
	require.Equal(t, dbo4wallet.EarningStatusCancelled, p2.Items[1].Data.Status)
	require.NotNil(t, p2.Items[1].Data.CancelledAt)
	require.Equal(t, "complaint upheld", p2.Items[1].Data.CancelReason)
	require.NotNil(t, p2.NextCursor)
	require.Equal(t, "cm-2-cancelled", p2.NextCursor.ID)

	p3, err := ListEarnings(ctx, ListEarningsRequest{Product: "committedme", Cursor: p2.NextCursor, Limit: 2})
	require.NoError(t, err)
	require.Len(t, p3.Items, 1)
	require.Equal(t, "cm-1-released", p3.Items[0].ID)
	require.Equal(t, dbo4wallet.EarningStatusReleased, p3.Items[0].Data.Status)
	require.NotNil(t, p3.Items[0].Data.ReleasedAt)
	require.Equal(t, 1713, p3.Items[0].Data.Amount)
	require.Equal(t, "session/s1", p3.Items[0].Data.ProductRef)
	require.Nil(t, p3.NextCursor)

	// Verify qnastage product filter returns only the referral commission row.
	qnaPage, err := ListEarnings(ctx, ListEarningsRequest{Product: "qnastage"})
	require.NoError(t, err)
	require.Len(t, qnaPage.Items, 1)
	require.Equal(t, "qna-ref-1", qnaPage.Items[0].ID)
	require.Equal(t, 5900, qnaPage.Items[0].Data.BaseMinor)
	require.Equal(t, dbo4wallet.EarningBaseKindGrossPaid, qnaPage.Items[0].Data.BaseKind)
	require.Equal(t, 2500, qnaPage.Items[0].Data.RateBP)
	require.Nil(t, qnaPage.NextCursor)

	// Month range [from, before) on live Firestore emulator: inclusive start,
	// exclusive end, and ties exactly at both boundaries across pages.
	t.Run("DateRangeAndBoundaryTies", func(t *testing.T) {
		rangeUserID := "earn-range-emu-" + random.ID(12)
		seedInvoiceUser(t, db, rangeUserID)
		rangeCtx := invoiceContext(db, rangeUserID)

		from := now.Add(-10 * time.Hour)
		before := now.Add(-2 * time.Hour)

		seed := []struct {
			id       string
			earnedAt time.Time
		}{
			{"before-range-1us", from.Add(-time.Microsecond)},
			{"at-from-a", from},
			{"at-from-b", from},
			{"at-from-c", from},
			{"inside-mid", from.Add(4 * time.Hour)},
			{"just-before-end-a", before.Add(-time.Microsecond)},
			{"just-before-end-b", before.Add(-time.Microsecond)},
			{"at-before-a", before},
			{"at-before-b", before},
			{"after-before", before.Add(time.Hour)},
		}
		for _, s := range seed {
			_, recErr := RecordEarning(rangeCtx, RecordEarningRequest{
				EarningID:  s.id,
				Kind:       dbo4wallet.EarningKindService,
				Product:    "committedme",
				ProductRef: "session/" + s.id,
				Currency:   dbo4wallet.EUR,
				Amount:     1500,
				EarnedAt:   s.earnedAt,
				ReleaseAt:  now.Add(30 * 24 * time.Hour),
			})
			require.NoError(t, recErr)
		}

		cet := time.FixedZone("CET", 3600)
		rawFrom := from.In(cet).Add(321 * time.Nanosecond)
		rawBefore := before.In(cet).Add(654 * time.Nanosecond)

		// Paginate [from, before) with limit=2:
		//   Page 1: [just-before-end-b, just-before-end-a]
		//   Page 2: [inside-mid, at-from-c]
		//   Page 3: [at-from-b, at-from-a], NextCursor == nil
		// (All ties at before and before-range-1us must be excluded.)
		wantIDs := []string{
			"just-before-end-b", "just-before-end-a",
			"inside-mid", "at-from-c",
			"at-from-b", "at-from-a",
		}
		var gotIDs []string
		var cursor *ListEarningsCursor
		pages := 0
		for {
			pages++
			require.LessOrEqual(t, pages, 6)
			page, listErr := ListEarnings(rangeCtx, ListEarningsRequest{
				Product: "committedme",
				From:    &rawFrom,
				Before:  &rawBefore,
				Cursor:  cursor,
				Limit:   2,
			})
			require.NoError(t, listErr)
			for _, it := range page.Items {
				gotIDs = append(gotIDs, it.ID)
			}
			if page.NextCursor == nil {
				break
			}
			cursor = page.NextCursor
		}
		require.Equal(t, 3, pages)
		require.Equal(t, wantIDs, gotIDs)

		// Also verify splitting the 3 ties at inclusive From across 2 pages (limit=1 from inside-mid):
		pMid, listErr := ListEarnings(rangeCtx, ListEarningsRequest{
			Product: "committedme",
			From:    &from,
			Before:  &before,
			Cursor:  &ListEarningsCursor{EarnedAt: from, ID: "at-from-c"},
			Limit:   1,
		})
		require.NoError(t, listErr)
		require.Len(t, pMid.Items, 1)
		require.Equal(t, "at-from-b", pMid.Items[0].ID)
		require.NotNil(t, pMid.NextCursor)

		pLast, listErr := ListEarnings(rangeCtx, ListEarningsRequest{
			Product: "committedme",
			From:    &from,
			Before:  &before,
			Cursor:  pMid.NextCursor,
			Limit:   2,
		})
		require.NoError(t, listErr)
		require.Len(t, pLast.Items, 1)
		require.Equal(t, "at-from-a", pLast.Items[0].ID)
		require.Nil(t, pLast.NextCursor)

		// Cursor positioned at exclusive Before must skip ties at Before and return [from, before).
		pAtBefore, listErr := ListEarnings(rangeCtx, ListEarningsRequest{
			Product: "committedme",
			From:    &from,
			Before:  &before,
			Cursor:  &ListEarningsCursor{EarnedAt: before, ID: "at-before-b"},
			Limit:   50,
		})
		require.NoError(t, listErr)
		atBeforeIDs := make([]string, len(pAtBefore.Items))
		for i, it := range pAtBefore.Items {
			atBeforeIDs[i] = it.ID
		}
		require.Equal(t, wantIDs, atBeforeIDs)
		require.Nil(t, pAtBefore.NextCursor)
	})
}
