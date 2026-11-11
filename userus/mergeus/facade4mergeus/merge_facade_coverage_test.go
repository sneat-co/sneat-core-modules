package facade4mergeus

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/mergeus/dbo4mergeus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"github.com/strongo/validation"
	"time"
)

func createValidUserEntry(id string) dbo4userus.UserEntry {
	entry := dbo4userus.NewUserEntry(id)
	now := time.Now()
	entry.Data.CreatedFields = with.CreatedFields{
		CreatedAtField: with.CreatedAtField{CreatedAt: now},
		CreatedByField: with.CreatedByField{CreatedBy: "test"},
	}
	entry.Data.ContactBase = briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:   briefs4contactus.ContactTypePerson,
			Gender: "unknown",
			Names: &person.NameFields{
				FirstName: "First",
				LastName:  "Last",
			},
			AgeGroup: "unknown",
		},
		Status: "active",
	}
	entry.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{
			HostOrApp:  "unit-test",
			RemoteAddr: "127.0.0.1",
		},
	}
	entry.Data.CountryID = with.UnknownCountryID
	return entry
}

type testRekeyer struct {
	extID string
}

func (r *testRekeyer) ExtensionID() string {
	return r.extID
}

func (r *testRekeyer) RekeyUser(ctx context.Context, survivorUserID, mergedUserID string) (map[string]map[string]string, error) {
	return map[string]map[string]string{
		"test_col": {mergedUserID: survivorUserID},
	}, nil
}

type mockDB struct {
	dal.DB
	runTxErr  error
	txWrapper func(dal.ReadwriteTransaction) dal.ReadwriteTransaction
}

func (m *mockDB) RunReadwriteTransaction(ctx context.Context, f func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	if m.runTxErr != nil {
		return m.runTxErr
	}
	return m.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if m.txWrapper != nil {
			tx = m.txWrapper(tx)
		}
		return f(ctx, tx)
	}, options...)
}

type mockTx struct {
	dal.ReadwriteTransaction
	getFunc    func(ctx context.Context, record dalrecord.Record) error
	setFunc    func(ctx context.Context, record dalrecord.Record) error
	insertFunc func(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error
}

func (m *mockTx) Get(ctx context.Context, record dalrecord.Record) error {
	if m.getFunc != nil {
		return m.getFunc(ctx, record)
	}
	return m.ReadwriteTransaction.Get(ctx, record)
}

func (m *mockTx) Set(ctx context.Context, record dalrecord.Record) error {
	if m.setFunc != nil {
		return m.setFunc(ctx, record)
	}
	return m.ReadwriteTransaction.Set(ctx, record)
}

func (m *mockTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	if m.insertFunc != nil {
		return m.insertFunc(ctx, record, opts...)
	}
	return m.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func TestRegisterMergeRekeyer_And_Key(t *testing.T) {
	r := &testRekeyer{extID: "test_ext"}
	countBefore := len(rekeyers)
	RegisterMergeRekeyer(r)
	if len(rekeyers) != countBefore+1 {
		t.Fatalf("expected rekeyers count to increase by 1, got %d", len(rekeyers))
	}

	key := mergeProposalKey("u1", "u2")
	if key == nil || key.ID != "u1:u2" {
		t.Fatalf("unexpected key: %+v", key)
	}
}

func TestProposeMerge_Execution(t *testing.T) {
	ctx := context.Background()

	t.Run("success_and_idempotent", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		pid, err := ProposeMerge(ctx, db, "u2", "u1", dbo4mergeus.EvidenceVerifiedPhoneMatch, "test summary")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pid != "u1:u2" {
			t.Fatalf("expected proposalID u1:u2, got %s", pid)
		}

		// Propose again (idempotent, existing record)
		pid2, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "test summary")
		if err != nil {
			t.Fatalf("unexpected error on second call: %v", err)
		}
		if pid2 != "u1:u2" {
			t.Fatalf("expected proposalID u1:u2, got %s", pid2)
		}
	})

	t.Run("db_tx_error", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		db := &mockDB{
			DB:       rawDB,
			runTxErr: errors.New("db connection lost"),
		}
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err == nil || !strings.Contains(err.Error(), "ProposeMerge failed") {
			t.Fatalf("expected ProposeMerge failed error, got %v", err)
		}
	})

	t.Run("get_error_not_not_found", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		db := &mockDB{
			DB: rawDB,
			txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &mockTx{
					ReadwriteTransaction: tx,
					getFunc: func(ctx context.Context, record dalrecord.Record) error {
						return errors.New("underlying get failed")
					},
				}
			},
		}
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err == nil || !strings.Contains(err.Error(), "failed to check for existing merge proposal") {
			t.Fatalf("expected check error, got %v", err)
		}
	})

	t.Run("proposal_validation_fails", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", "invalid_evidence", "")
		if err == nil || !strings.Contains(err.Error(), "merge proposal failed validation") {
			t.Fatalf("expected validation error, got %v", err)
		}
	})
}

func TestConfirmMerge_Execution(t *testing.T) {
	ctx := context.Background()

	t.Run("load_fails_not_found", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		err := ConfirmMerge(ctx, db, "u1", "u2")
		if err == nil || !strings.Contains(err.Error(), "failed to load proposal") {
			t.Fatalf("expected failed to load proposal error, got %v", err)
		}
	})

	t.Run("status_not_proposed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		// Confirm once
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("first confirm failed: %v", err)
		}
		// Confirm again when already confirmed
		err = ConfirmMerge(ctx, db, "u1", "u2")
		if err == nil || !validation.IsBadRequestError(err) {
			t.Fatalf("expected bad request error when confirming already confirmed proposal, got %v", err)
		}
	})

	t.Run("success", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
	})
}

func TestAbortMerge_Execution(t *testing.T) {
	ctx := context.Background()

	t.Run("load_fails_not_found", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		err := AbortMerge(ctx, db, "u1", "u2")
		if err == nil || !strings.Contains(err.Error(), "failed to load proposal") {
			t.Fatalf("expected load error, got %v", err)
		}
	})

	t.Run("abort_from_proposed_and_idempotent_aborted", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}

		if err := AbortMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("abort failed: %v", err)
		}

		// Idempotent abort on already aborted
		if err := AbortMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("idempotent abort failed: %v", err)
		}
	})

	t.Run("abort_from_confirmed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		if err := AbortMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("abort failed: %v", err)
		}
	})

	t.Run("abort_invalid_status", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		// Manually set status to executing
		key := mergeProposalKey("u1", "u2")
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			p := new(dbo4mergeus.MergeProposalDbo)
			rec := dalrecord.NewRecordWithData(key, p)
			if err := tx.Get(ctx, rec); err != nil {
				return err
			}
			p.Status = dbo4mergeus.MergeStatusExecuting
			return tx.Set(ctx, rec)
		})
		if err != nil {
			t.Fatalf("setup status executing failed: %v", err)
		}

		err = AbortMerge(ctx, db, "u1", "u2")
		if err == nil || !validation.IsBadRequestError(err) {
			t.Fatalf("expected validation error when aborting executing proposal, got %v", err)
		}
	})
}

func TestExecuteMerge_Execution(t *testing.T) {
	ctx := context.Background()

	t.Run("survivor_same_as_merged", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		err := ExecuteMerge(ctx, db, "u1", "u1", nil)
		if err == nil || !validation.IsBadRequestError(err) {
			t.Fatalf("expected bad request error for same user, got %v", err)
		}
	})

	t.Run("proposal_load_failed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		err := ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to load proposal") {
			t.Fatalf("expected failed to load proposal error, got %v", err)
		}
	})

	t.Run("proposal_not_confirmed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !validation.IsBadRequestError(err) {
			t.Fatalf("expected bad request error for unconfirmed proposal, got %v", err)
		}
	})

	t.Run("survivor_load_failed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to load survivor user") {
			t.Fatalf("expected failed to load survivor user error, got %v", err)
		}
	})

	t.Run("merged_load_failed", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}

		// Insert survivor user only
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			return tx.Insert(ctx, survivor.Record)
		})
		if err != nil {
			t.Fatalf("insert survivor failed: %v", err)
		}

		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to load merged user") {
			t.Fatalf("expected failed to load merged user error, got %v", err)
		}
	})

	t.Run("merged_account_parse_error", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}

		// Insert survivor and merged users (merged user has bad account)
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			if err := tx.Insert(ctx, survivor.Record); err != nil {
				return err
			}
			merged := createValidUserEntry("u2")
			merged.Data.Accounts = []string{"invalid_no_colon_account"}
			return tx.Insert(ctx, merged.Record)
		})
		if err != nil {
			t.Fatalf("insert users failed: %v", err)
		}

		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to parse account") {
			t.Fatalf("expected failed to parse account error, got %v", err)
		}
	})

	t.Run("save_survivor_error", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, rawDB, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, rawDB, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		err = rawDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			if err := tx.Insert(ctx, survivor.Record); err != nil {
				return err
			}
			merged := createValidUserEntry("u2")
			return tx.Insert(ctx, merged.Record)
		})
		if err != nil {
			t.Fatalf("insert users failed: %v", err)
		}

		setCount := 0
		db := &mockDB{
			DB: rawDB,
			txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &mockTx{
					ReadwriteTransaction: tx,
					setFunc: func(ctx context.Context, record dalrecord.Record) error {
						setCount++
						if setCount == 1 {
							return errors.New("failed saving survivor")
						}
						return tx.Set(ctx, record)
					},
				}
			},
		}

		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to save survivor user") {
			t.Fatalf("expected failed to save survivor user error, got %v", err)
		}
	})

	t.Run("save_merged_error", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, rawDB, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, rawDB, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		err = rawDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			if err := tx.Insert(ctx, survivor.Record); err != nil {
				return err
			}
			merged := createValidUserEntry("u2")
			return tx.Insert(ctx, merged.Record)
		})
		if err != nil {
			t.Fatalf("insert users failed: %v", err)
		}

		setCount := 0
		db := &mockDB{
			DB: rawDB,
			txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &mockTx{
					ReadwriteTransaction: tx,
					setFunc: func(ctx context.Context, record dalrecord.Record) error {
						setCount++
						if setCount == 2 {
							return errors.New("failed saving merged")
						}
						return tx.Set(ctx, record)
					},
				}
			},
		}

		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to save merged user") {
			t.Fatalf("expected failed to save merged user error, got %v", err)
		}
	})

	t.Run("save_proposal_error", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, rawDB, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, rawDB, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}
		err = rawDB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			if err := tx.Insert(ctx, survivor.Record); err != nil {
				return err
			}
			merged := createValidUserEntry("u2")
			return tx.Insert(ctx, merged.Record)
		})
		if err != nil {
			t.Fatalf("insert users failed: %v", err)
		}

		setCount := 0
		db := &mockDB{
			DB: rawDB,
			txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &mockTx{
					ReadwriteTransaction: tx,
					setFunc: func(ctx context.Context, record dalrecord.Record) error {
						setCount++
						if setCount == 3 {
							return errors.New("failed updating proposal")
						}
						return tx.Set(ctx, record)
					},
				}
			},
		}

		err = ExecuteMerge(ctx, db, "u1", "u2", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to update proposal status") {
			t.Fatalf("expected failed to update proposal status error, got %v", err)
		}
	})

	t.Run("success_full_flow", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		_, err := ProposeMerge(ctx, db, "u1", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err != nil {
			t.Fatalf("propose failed: %v", err)
		}
		if err := ConfirmMerge(ctx, db, "u1", "u2"); err != nil {
			t.Fatalf("confirm failed: %v", err)
		}

		// Insert survivor and merged users with accounts
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			survivor.Data.Accounts = []string{"telegram:app1:111"}
			if err := tx.Insert(ctx, survivor.Record); err != nil {
				return err
			}
			merged := createValidUserEntry("u2")
			merged.Data.Accounts = []string{"telegram:app1:222"}
			return tx.Insert(ctx, merged.Record)
		})
		if err != nil {
			t.Fatalf("insert users failed: %v", err)
		}

		rekeyersList := []dbo4mergeus.MergeRekeyer{&testRekeyer{extID: "test_rekeyer"}}
		err = ExecuteMerge(ctx, db, "u1", "u2", rekeyersList)
		if err != nil {
			t.Fatalf("ExecuteMerge failed: %v", err)
		}

		// Verify survivor has both accounts, merged has nil accounts and tombstone
		err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			survivor := createValidUserEntry("u1")
			if err := tx.Get(ctx, survivor.Record); err != nil {
				return err
			}
			if len(survivor.Data.Accounts) != 2 {
				t.Errorf("expected 2 accounts on survivor, got %d", len(survivor.Data.Accounts))
			}

			merged := createValidUserEntry("u2")
			if err := tx.Get(ctx, merged.Record); err != nil {
				return err
			}
			if len(merged.Data.Accounts) != 0 {
				t.Errorf("expected 0 accounts on merged, got %d", len(merged.Data.Accounts))
			}
			if merged.Data.MergedIntoUserID != "u1" {
				t.Errorf("expected MergedIntoUserID u1, got %s", merged.Data.MergedIntoUserID)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("verification read failed: %v", err)
		}
	})
}

func TestWriteMergeAudit_Execution(t *testing.T) {
	ctx := context.Background()

	t.Run("validation_fails", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		// Ordinary identities reach audit validation with or without the UID policy.
		err := WriteMergeAudit(ctx, db, "u1", "u1", nil)
		if err == nil || !strings.Contains(err.Error(), "invalid audit record") {
			t.Fatalf("expected invalid audit record error, got %v", err)
		}
	})

	t.Run("insert_fails", func(t *testing.T) {
		rawDB := sneatcoretesting.NewMemoryDB()
		db := &mockDB{
			DB: rawDB,
			txWrapper: func(tx dal.ReadwriteTransaction) dal.ReadwriteTransaction {
				return &mockTx{
					ReadwriteTransaction: tx,
					insertFunc: func(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
						return errors.New("insert failed")
					},
				}
			},
		}
		err := WriteMergeAudit(ctx, db, "u1", "u2", map[string]map[string]string{
			"col": {"u2": "u1"},
		})
		if err == nil || !strings.Contains(err.Error(), "insert failed") {
			t.Fatalf("expected insert error, got %v", err)
		}
	})

	t.Run("success", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		err := WriteMergeAudit(ctx, db, "u1", "u2", map[string]map[string]string{
			"col": {"u2": "u1"},
		})
		if err != nil {
			t.Fatalf("WriteMergeAudit failed: %v", err)
		}
	})
}
