// Copyright 2026 Sneat.co

package facade4mergeus

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/mergeus/dbo4mergeus"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/validation"
)

var initMergePolicyOnce sync.Once

func ensureMergeTestPolicy(t *testing.T) {
	t.Helper()
	var installErr error
	initMergePolicyOnce.Do(func() {
		p, err := sneatauth.NewReservedExternalUIDPolicy([]string{
			"reserved-merge-uid-1",
			"reserved-merge-uid-2",
			"reserved-stored-a",
			"reserved-stored-b",
		})
		if err != nil {
			installErr = err
			return
		}
		installErr = accountguard.InstallPolicy(p)
	})
	if installErr != nil {
		t.Fatalf("failed to install test policy: %v", installErr)
	}
}

func TestProposeMerge_AccountGuard(t *testing.T) {
	ensureMergeTestPolicy(t)
	ctx := context.Background()

	t.Run("both_uid_orders_reserved_rejected_early", func(t *testing.T) {
		// Order 1: userID1 reserved
		_, err := ProposeMerge(ctx, nil, "reserved-merge-uid-1", "ordinary-user-2", dbo4mergeus.EvidenceWebSession, "test")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID1, got: %v", err)
		}

		// Order 2: userID2 reserved
		_, err = ProposeMerge(ctx, nil, "ordinary-user-1", "reserved-merge-uid-2", dbo4mergeus.EvidenceWebSession, "test")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID2, got: %v", err)
		}
	})

	t.Run("equal_id_with_reserved_uid_fails_with_reserved_error_before_bad_request", func(t *testing.T) {
		_, err := ProposeMerge(ctx, nil, "reserved-merge-uid-1", "reserved-merge-uid-1", dbo4mergeus.EvidenceWebSession, "test")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID before self-merge bad request, got: %v", err)
		}
	})

	t.Run("stored_proposal_with_reserved_uid_fails_on_idempotent_recheck_with_ordinary_inputs", func(t *testing.T) {
		// M5 requirement: inputs must be ORDINARY, unreserved IDs
		user1, user2 := "ordinary-u1", "ordinary-u2"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     user1,
			UserB:     "reserved-stored-b", // seeded reserved field ("ordinary-u1" < "reserved-stored-b")
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		// ProposeMerge with ordinary inputs passes early checks, loads proposal, and fails on stored UserA
		_, err := ProposeMerge(ctx, db, user1, user2, dbo4mergeus.EvidenceWebSession, "test")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID from stored proposal recheck, got: %v", err)
		}
	})

	t.Run("stored_proposal_with_reserved_user_a_fails_on_idempotent_recheck", func(t *testing.T) {
		user1, user2 := "ordinary-u1", "user-z"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     "reserved-stored-a", // seeded reserved UserA ("reserved-stored-a" < "user-z")
			UserB:     "user-z",
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		_, err := ProposeMerge(ctx, db, user1, user2, dbo4mergeus.EvidenceWebSession, "test")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID from stored UserA recheck, got: %v", err)
		}
	})
}

func TestConfirmMerge_AccountGuard(t *testing.T) {
	ensureMergeTestPolicy(t)
	ctx := context.Background()

	t.Run("both_uid_orders_reserved_rejected_early", func(t *testing.T) {
		err := ConfirmMerge(ctx, nil, "reserved-merge-uid-1", "ordinary-user-2")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID1, got: %v", err)
		}

		err = ConfirmMerge(ctx, nil, "ordinary-user-1", "reserved-merge-uid-2")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID2, got: %v", err)
		}
	})

	t.Run("stored_proposal_with_reserved_uid_fails_on_recheck_with_ordinary_inputs", func(t *testing.T) {
		user1, user2 := "ordinary-u1", "ordinary-u2"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     user1,
			UserB:     "reserved-stored-b", // seeded reserved field
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := ConfirmMerge(ctx, db, user1, user2)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal recheck, got: %v", err)
		}
	})

	t.Run("empty_or_whitespace_uids_rejected_with_missing_field", func(t *testing.T) {
		err := ConfirmMerge(ctx, nil, "", "ordinary-user-2")
		validation.MustBeFieldError(t, err, "userID1")
		err = ConfirmMerge(ctx, nil, "   ", "ordinary-user-2")
		validation.MustBeFieldError(t, err, "userID1")

		err = ConfirmMerge(ctx, nil, "ordinary-user-1", "")
		validation.MustBeFieldError(t, err, "userID2")
		err = ConfirmMerge(ctx, nil, "ordinary-user-1", "   ")
		validation.MustBeFieldError(t, err, "userID2")
	})

	t.Run("stored_proposal_with_reserved_user_a_fails_on_recheck", func(t *testing.T) {
		user1, user2 := "ordinary-u1", "user-z"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     "reserved-stored-a",
			UserB:     "user-z",
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := ConfirmMerge(ctx, db, user1, user2)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal UserA recheck, got: %v", err)
		}
	})
}

func TestAbortMerge_AccountGuard(t *testing.T) {
	ensureMergeTestPolicy(t)
	ctx := context.Background()

	t.Run("both_uid_orders_reserved_rejected_early", func(t *testing.T) {
		err := AbortMerge(ctx, nil, "reserved-merge-uid-1", "ordinary-user-2")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID1, got: %v", err)
		}

		err = AbortMerge(ctx, nil, "ordinary-user-1", "reserved-merge-uid-2")
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for userID2, got: %v", err)
		}
	})

	t.Run("stored_proposal_with_reserved_uid_fails_on_recheck_with_ordinary_inputs", func(t *testing.T) {
		user1, user2 := "ordinary-u1", "ordinary-u2"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     user1,
			UserB:     "reserved-stored-b",
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := AbortMerge(ctx, db, user1, user2)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal recheck, got: %v", err)
		}
	})

	t.Run("empty_or_whitespace_uids_rejected_with_missing_field", func(t *testing.T) {
		err := AbortMerge(ctx, nil, "", "ordinary-user-2")
		validation.MustBeFieldError(t, err, "userID1")
		err = AbortMerge(ctx, nil, "   ", "ordinary-user-2")
		validation.MustBeFieldError(t, err, "userID1")

		err = AbortMerge(ctx, nil, "ordinary-user-1", "")
		validation.MustBeFieldError(t, err, "userID2")
		err = AbortMerge(ctx, nil, "ordinary-user-1", "   ")
		validation.MustBeFieldError(t, err, "userID2")
	})

	t.Run("stored_proposal_with_reserved_user_a_fails_on_recheck", func(t *testing.T) {
		user1, user2 := "ordinary-u1", "user-z"
		key := mergeProposalKey(user1, user2)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     "reserved-stored-a",
			UserB:     "user-z",
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := AbortMerge(ctx, db, user1, user2)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal UserA recheck, got: %v", err)
		}
	})
}

func TestExecuteMerge_AccountGuard(t *testing.T) {
	ensureMergeTestPolicy(t)
	ctx := context.Background()

	t.Run("both_uid_orders_reserved_rejected_early", func(t *testing.T) {
		err := ExecuteMerge(ctx, nil, "reserved-merge-uid-1", "ordinary-user-2", nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for survivorID, got: %v", err)
		}

		err = ExecuteMerge(ctx, nil, "ordinary-user-1", "reserved-merge-uid-2", nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for mergedID, got: %v", err)
		}
	})

	t.Run("equal_id_with_reserved_uid_fails_with_reserved_error_before_bad_request", func(t *testing.T) {
		err := ExecuteMerge(ctx, nil, "reserved-merge-uid-1", "reserved-merge-uid-1", nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID before self-merge bad request, got: %v", err)
		}
	})

	t.Run("stored_proposal_with_reserved_uid_fails_on_recheck_with_ordinary_inputs", func(t *testing.T) {
		survivorID, mergedID := "ordinary-a", "ordinary-b"
		key := mergeProposalKey(survivorID, mergedID)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     survivorID,
			UserB:     "reserved-stored-b",
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusConfirmed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := ExecuteMerge(ctx, db, survivorID, mergedID, nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal recheck, got: %v", err)
		}
	})

	t.Run("empty_or_whitespace_uids_rejected_with_missing_field", func(t *testing.T) {
		err := ExecuteMerge(ctx, nil, "", "ordinary-user-2", nil)
		validation.MustBeFieldError(t, err, "survivorID")
		err = ExecuteMerge(ctx, nil, "   ", "ordinary-user-2", nil)
		validation.MustBeFieldError(t, err, "survivorID")

		err = ExecuteMerge(ctx, nil, "ordinary-user-1", "", nil)
		validation.MustBeFieldError(t, err, "mergedID")
		err = ExecuteMerge(ctx, nil, "ordinary-user-1", "   ", nil)
		validation.MustBeFieldError(t, err, "mergedID")
	})

	t.Run("stored_proposal_with_reserved_user_a_fails_on_recheck", func(t *testing.T) {
		survivorID, mergedID := "ordinary-a", "user-z"
		key := mergeProposalKey(survivorID, mergedID)

		db := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     "reserved-stored-a",
			UserB:     mergedID,
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusConfirmed,
			CreatedAt: time.Now(),
		}
		rec := dalrecord.NewRecordWithData(key, rawProposal)
		if insertErr := db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, rec)
		}); insertErr != nil {
			t.Fatalf("fixture insert failed: %v", insertErr)
		}

		err := ExecuteMerge(ctx, db, survivorID, mergedID, nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on proposal UserA recheck, got: %v", err)
		}
	})

	t.Run("retry_with_changed_stored_identity_fails", func(t *testing.T) {
		survivorID, mergedID := "ordinary-a", "ordinary-b"
		proposalKey := mergeProposalKey(survivorID, mergedID)

		baseDB := sneatcoretesting.NewMemoryDB()
		rawProposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     survivorID,
			UserB:     mergedID,
			Evidence:  dbo4mergeus.EvidenceWebSession,
			Status:    dbo4mergeus.MergeStatusConfirmed,
			CreatedAt: time.Now(),
		}
		proposalRec := dalrecord.NewRecordWithData(proposalKey, rawProposal)

		// Seed initial proposal and both user entries
		survivorEntry := createValidUserEntry(survivorID)
		survivorEntry.Data.Accounts = []string{"google.com::acct1"}
		mergedEntry := createValidUserEntry(mergedID)
		mergedEntry.Data.Accounts = []string{"github.com::acct2"}

		if initErr := baseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Insert(ctx, proposalRec); err != nil {
				return err
			}
			if err := tx.Insert(ctx, survivorEntry.Record); err != nil {
				return err
			}
			return tx.Insert(ctx, mergedEntry.Record)
		}); initErr != nil {
			t.Fatalf("fixture seeding failed: %v", initErr)
		}

		retryDB := &retryingMergeDB{
			DB: baseDB,
			beforeRetryInspect: func() error {
				// 1. Proposal was NOT accepted or transitioned to Executing
				checkProposal := new(dbo4mergeus.MergeProposalDbo)
				checkProposalRec := dalrecord.NewRecordWithData(proposalKey, checkProposal)
				if err := baseDB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
					return tx.Get(ctx, checkProposalRec)
				}); err != nil {
					return err
				}
				if checkProposal.Status != dbo4mergeus.MergeStatusConfirmed {
					return fmt.Errorf("proposal status mutated prematurely: %s", checkProposal.Status)
				}
				// 2. Survivor user accounts were NOT modified
				checkSurvivor := dbo4userus.NewUserEntry(survivorID)
				if err := baseDB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
					return tx.Get(ctx, checkSurvivor.Record)
				}); err != nil {
					return err
				}
				if len(checkSurvivor.Data.Accounts) != 1 || checkSurvivor.Data.Accounts[0] != "google.com::acct1" {
					return fmt.Errorf("survivor accounts mutated prematurely: %+v", checkSurvivor.Data.Accounts)
				}
				return nil
			},
			onRetry: func() {
				// Concurrent write between attempt 1 and 2 changes ONLY stored UserB to reserved UID
				updateErr := baseDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					existing := new(dbo4mergeus.MergeProposalDbo)
					existingRec := dalrecord.NewRecordWithData(proposalKey, existing)
					if err := tx.Get(ctx, existingRec); err != nil {
						return err
					}
					existing.UserB = "reserved-stored-b"
					return tx.Set(ctx, existingRec)
				})
				if updateErr != nil {
					t.Fatalf("simulated concurrent update failed: %v", updateErr)
				}
			},
		}

		// Invoke the REAL facade ONCE with ordinary requested identities
		err := ExecuteMerge(ctx, retryDB, survivorID, mergedID, nil)

		// Assertions:
		// 1. Owning transaction callback invoked TWICE
		if retryDB.attempts != 2 {
			t.Fatalf("expected 2 transaction attempts, got %d", retryDB.attempts)
		}
		// 2. Both attempts performed reads
		if retryDB.attempt1Reads == 0 || retryDB.attempt2Reads == 0 {
			t.Fatalf("expected reads on both attempts: attempt1=%d, attempt2=%d", retryDB.attempt1Reads, retryDB.attempt2Reads)
		}
		// 3. Attempt 2 failed with reserved cause
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID on attempt 2, got: %v", err)
		}
		// 4. Zero second-attempt writes
		if retryDB.attempt2Writes != 0 {
			t.Fatalf("expected 0 writes on attempt 2, got %d", retryDB.attempt2Writes)
		}
		// 5. Model rollback/no committed first-attempt effects:
		// Proposal was NEVER accepted/committed to executing
		checkProposal := new(dbo4mergeus.MergeProposalDbo)
		checkProposalRec := dalrecord.NewRecordWithData(proposalKey, checkProposal)
		if err := baseDB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			return tx.Get(ctx, checkProposalRec)
		}); err != nil {
			t.Fatalf("failed to reload proposal from DB: %v", err)
		}
		if checkProposal.Status != dbo4mergeus.MergeStatusConfirmed {
			t.Fatalf("expected proposal status to remain Confirmed, got: %s", checkProposal.Status)
		}
		// Survivor user accounts were NOT mutated by attempt 1 rollback
		checkSurvivor := dbo4userus.NewUserEntry(survivorID)
		if err := baseDB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
			return tx.Get(ctx, checkSurvivor.Record)
		}); err != nil {
			t.Fatalf("failed to reload survivor user: %v", err)
		}
		if len(checkSurvivor.Data.Accounts) != 1 || checkSurvivor.Data.Accounts[0] != "google.com::acct1" {
			t.Fatalf("survivor user unexpectedly mutated: %+v", checkSurvivor.Data.Accounts)
		}
	})
}

type countedMergeTx struct {
	dal.ReadwriteTransaction
	reads  int
	writes int
}

func (t *countedMergeTx) Get(ctx context.Context, record dalrecord.Record) error {
	t.reads++
	return t.ReadwriteTransaction.Get(ctx, record)
}

func (t *countedMergeTx) Set(ctx context.Context, record dalrecord.Record) error {
	t.writes++
	return t.ReadwriteTransaction.Set(ctx, record)
}

func (t *countedMergeTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	t.writes++
	return t.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (t *countedMergeTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	t.writes++
	return t.ReadwriteTransaction.Delete(ctx, key)
}

var errSimulatedMergeAbort = errors.New("simulated retryable rollback: abort attempt 1")

type retryingMergeDB struct {
	dal.DB
	attempts           int
	attempt1Reads      int
	attempt1Writes     int
	attempt2Reads      int
	attempt2Writes     int
	beforeRetryInspect func() error
	onRetry            func()
}

func (r *retryingMergeDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	// Attempt 1: invokes transaction callback, requires success and expected mutations, then aborts
	r.attempts++
	var attempt1Err error
	abortErr := r.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cTx := &countedMergeTx{ReadwriteTransaction: tx}
		attempt1Err = f(ctx, cTx)
		r.attempt1Reads = cTx.reads
		r.attempt1Writes = cTx.writes
		if attempt1Err != nil {
			return attempt1Err
		}
		return errSimulatedMergeAbort
	})
	if attempt1Err != nil {
		return fmt.Errorf("attempt 1 callback unexpectedly failed: %w", attempt1Err)
	}
	if r.attempt1Writes == 0 {
		return errors.New("attempt 1 staged 0 writes")
	}
	if !errors.Is(abortErr, errSimulatedMergeAbort) {
		return fmt.Errorf("expected transaction abort error, got: %w", abortErr)
	}

	// Inspect unchanged storage immediately after abort and BEFORE the concurrent mutation
	if r.beforeRetryInspect != nil {
		if err := r.beforeRetryInspect(); err != nil {
			return fmt.Errorf("before-retry storage check failed: %w", err)
		}
	}

	// Invoke onRetry hook between attempts (concurrent UID-only mutation)
	if r.onRetry != nil {
		r.onRetry()
	}

	// Attempt 2: invokes transaction callback a second time on mutated storage
	r.attempts++
	return r.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		cTx := &countedMergeTx{ReadwriteTransaction: tx}
		err := f(ctx, cTx)
		r.attempt2Reads = cTx.reads
		r.attempt2Writes = cTx.writes
		return err
	}, options...)
}

func TestWriteMergeAudit_AccountGuard(t *testing.T) {
	ensureMergeTestPolicy(t)
	ctx := context.Background()

	t.Run("both_uid_orders_reserved_rejected_early", func(t *testing.T) {
		err := WriteMergeAudit(ctx, nil, "reserved-merge-uid-1", "ordinary-user-2", nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for survivorID, got: %v", err)
		}

		err = WriteMergeAudit(ctx, nil, "ordinary-user-1", "reserved-merge-uid-2", nil)
		if !errors.Is(err, sneatauth.ErrReservedExternalUID) {
			t.Fatalf("expected ErrReservedExternalUID for mergedID, got: %v", err)
		}
	})
}
