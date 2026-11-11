package facade4mergeus

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-core-modules/userus/mergeus/dbo4mergeus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/strongo/strongoapp/appuser"
	"github.com/strongo/validation"
)

// rekeyers holds the registered MergeRekeyer implementations.
// Extensions register themselves via RegisterMergeRekeyer at init time.
var rekeyers []dbo4mergeus.MergeRekeyer

// RegisterMergeRekeyer registers an extension-level rekeyer that will be
// called during ExecuteMerge. Safe to call from init() functions.
func RegisterMergeRekeyer(r dbo4mergeus.MergeRekeyer) {
	rekeyers = append(rekeyers, r)
}

// mergeProposalKey returns the record.Key for a merge proposal document.
func mergeProposalKey(userID1, userID2 string) *dalrecord.Key {
	return dalrecord.NewKeyWithID(dbo4mergeus.MergeProposalsCollection, dbo4mergeus.ProposalID(userID1, userID2))
}

// ProposeMerge creates or retrieves a merge proposal for the given pair.
// The function is idempotent: calling it again for the same pair returns the
// existing proposal without modification.
//
// Returns validation.ValidationError if userID1 == userID2 (self-merge).
// Returns the proposal document ID that callers can surface in the UI.
func ProposeMerge(
	ctx context.Context,
	db dal.DB,
	userID1, userID2 string,
	evidence dbo4mergeus.MergeEvidenceKind,
	summary string,
) (proposalID string, err error) {
	if strings.TrimSpace(userID1) == "" {
		return "", validation.NewErrRecordIsMissingRequiredField("userID1")
	}
	if strings.TrimSpace(userID2) == "" {
		return "", validation.NewErrRecordIsMissingRequiredField("userID2")
	}
	if err = accountguard.CheckUID(userID1); err != nil {
		return "", err
	}
	if err = accountguard.CheckUID(userID2); err != nil {
		return "", err
	}
	if userID1 == userID2 {
		return "", validation.NewErrBadRequestFieldValue("userID2", "cannot propose a merge of a user with themselves")
	}

	// Sort so the ID is deterministic.
	ids := []string{userID1, userID2}
	sort.Strings(ids)
	proposalID = strings.Join(ids, ":")
	key := dalrecord.NewKeyWithID(dbo4mergeus.MergeProposalsCollection, proposalID)

	err = db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		existing := new(dbo4mergeus.MergeProposalDbo)
		record := dalrecord.NewRecordWithData(key, existing)
		if getErr := tx.Get(ctx, record); getErr == nil {
			// Already exists — idempotent, no-op.
			// Recheck stored proposal identity fields in the owning transaction before returning
			if err = accountguard.CheckUID(existing.UserA); err != nil {
				return err
			}
			if err = accountguard.CheckUID(existing.UserB); err != nil {
				return err
			}
			return nil
		} else if !dalrecord.IsNotFound(getErr) {
			return fmt.Errorf("failed to check for existing merge proposal: %w", getErr)
		}

		// Sort the pair so UserA < UserB always.
		userA, userB := ids[0], ids[1]
		now := time.Now()
		proposal := &dbo4mergeus.MergeProposalDbo{
			UserA:     userA,
			UserB:     userB,
			Evidence:  evidence,
			Status:    dbo4mergeus.MergeStatusProposed,
			Summary:   summary,
			CreatedAt: now,
		}
		if valErr := proposal.Validate(); valErr != nil {
			return fmt.Errorf("merge proposal failed validation: %w", valErr)
		}
		record = dalrecord.NewRecordWithData(key, proposal)
		return tx.Insert(ctx, record)
	})
	if err != nil {
		return "", fmt.Errorf("ProposeMerge failed: %w", err)
	}
	return proposalID, nil
}

// ConfirmMerge transitions a proposal from "proposed" → "confirmed".
// It enforces the status guard: only a proposal in state "proposed" may be
// confirmed. Any other state returns a validation error.
func ConfirmMerge(
	ctx context.Context,
	db dal.DB,
	userID1, userID2 string,
) error {
	if strings.TrimSpace(userID1) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID1")
	}
	if strings.TrimSpace(userID2) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID2")
	}
	if err := accountguard.CheckUID(userID1); err != nil {
		return err
	}
	if err := accountguard.CheckUID(userID2); err != nil {
		return err
	}
	key := mergeProposalKey(userID1, userID2)
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proposal := new(dbo4mergeus.MergeProposalDbo)
		record := dalrecord.NewRecordWithData(key, proposal)
		if err := tx.Get(ctx, record); err != nil {
			return fmt.Errorf("ConfirmMerge: failed to load proposal: %w", err)
		}
		if err := accountguard.CheckUID(proposal.UserA); err != nil {
			return err
		}
		if err := accountguard.CheckUID(proposal.UserB); err != nil {
			return err
		}
		if proposal.Status != dbo4mergeus.MergeStatusProposed {
			return validation.NewErrBadRequestFieldValue("status",
				fmt.Sprintf("can only confirm a proposal in state 'proposed'; current state: %q", proposal.Status))
		}
		now := time.Now()
		proposal.Status = dbo4mergeus.MergeStatusConfirmed
		proposal.DecidedAt = &now
		return tx.Set(ctx, record)
	})
}

// AbortMerge transitions a proposal to "aborted" from any live state
// (proposed or confirmed). Aborted proposals are kept for audit.
func AbortMerge(
	ctx context.Context,
	db dal.DB,
	userID1, userID2 string,
) error {
	if strings.TrimSpace(userID1) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID1")
	}
	if strings.TrimSpace(userID2) == "" {
		return validation.NewErrRecordIsMissingRequiredField("userID2")
	}
	if err := accountguard.CheckUID(userID1); err != nil {
		return err
	}
	if err := accountguard.CheckUID(userID2); err != nil {
		return err
	}
	key := mergeProposalKey(userID1, userID2)
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proposal := new(dbo4mergeus.MergeProposalDbo)
		record := dalrecord.NewRecordWithData(key, proposal)
		if err := tx.Get(ctx, record); err != nil {
			return fmt.Errorf("AbortMerge: failed to load proposal: %w", err)
		}
		if err := accountguard.CheckUID(proposal.UserA); err != nil {
			return err
		}
		if err := accountguard.CheckUID(proposal.UserB); err != nil {
			return err
		}
		switch proposal.Status {
		case dbo4mergeus.MergeStatusProposed, dbo4mergeus.MergeStatusConfirmed:
			// ok — abort from either live state
		case dbo4mergeus.MergeStatusAborted:
			return nil // idempotent
		default:
			return validation.NewErrBadRequestFieldValue("status",
				fmt.Sprintf("cannot abort a proposal in state %q", proposal.Status))
		}
		now := time.Now()
		proposal.Status = dbo4mergeus.MergeStatusAborted
		proposal.DecidedAt = &now
		return tx.Set(ctx, record)
	})
}

// ExecuteMerge moves the provider accounts from the losing user to the
// survivor and tombstones the losing AppUser with a forward pointer.
//
// Per-extension record re-keying (intents, subscriptions, follows,
// UserTogethered, linkage edges) is OUT of scope for this function and rides
// the MergeRekeyer interface — each extension registers itself via
// RegisterMergeRekeyer.
//
// Privacy conflicts (e.g. conflicting visibility settings) MUST be resolved
// most-restrictively by each MergeRekeyer implementation; the resolution rule
// is documented on the MergeRekeyer interface. The merge receipt (MergeAuditDbo)
// records a summary line per extension for the user to review.
//
// External dependencies: moving the accounts between AppUser records is fully
// possible with the current appuser.AccountsOfUser API (AddAccount +
// RemoveAccount per account key) — no change to strongo/strongoapp is needed.
// The tombstone forward pointer lives on dbo4userus.UserDbo.MergedIntoUserID.
//
// The survivor is determined by the proposal's UserA/UserB order after
// choosing the older account with more data; callers pass survivorID and
// mergedID explicitly to avoid re-deriving this heuristic here.
func ExecuteMerge(
	ctx context.Context,
	db dal.DB,
	survivorID, mergedID string,
	mergeRekeyers []dbo4mergeus.MergeRekeyer,
) error {
	if strings.TrimSpace(survivorID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("survivorID")
	}
	if strings.TrimSpace(mergedID) == "" {
		return validation.NewErrRecordIsMissingRequiredField("mergedID")
	}
	if err := accountguard.CheckUID(survivorID); err != nil {
		return err
	}
	if err := accountguard.CheckUID(mergedID); err != nil {
		return err
	}
	if survivorID == mergedID {
		return validation.NewErrBadRequestFieldValue("mergedID", "survivor and merged user must be different")
	}

	// Step 1: load the proposal and guard that it is in "confirmed" state.
	proposalKey := mergeProposalKey(survivorID, mergedID)

	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proposal := new(dbo4mergeus.MergeProposalDbo)
		proposalRecord := dalrecord.NewRecordWithData(proposalKey, proposal)
		if err := tx.Get(ctx, proposalRecord); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to load proposal: %w", err)
		}
		if err := accountguard.CheckUID(proposal.UserA); err != nil {
			return err
		}
		if err := accountguard.CheckUID(proposal.UserB); err != nil {
			return err
		}
		if proposal.Status != dbo4mergeus.MergeStatusConfirmed {
			return validation.NewErrBadRequestFieldValue("status",
				fmt.Sprintf("ExecuteMerge requires proposal in state 'confirmed'; got %q", proposal.Status))
		}

		// New product principals never inherit provider links or legacy powers
		// through a generic merge. Check both protected routing claims in this
		// transaction before reading or mutating user accounts. Even malformed
		// claims and unavailable proof fail closed; claim contents grant nothing.
		for _, id := range []string{survivorID, mergedID} {
			protected, err := tx.Exists(ctx, contract4authority.PrincipalClaimKey(id))
			if err != nil || protected {
				return facade.ErrForbidden
			}
		}

		// Step 2: load both user records.
		survivorEntry := dbo4userus.NewUserEntry(survivorID)
		mergedEntry := dbo4userus.NewUserEntry(mergedID)
		if err := tx.Get(ctx, survivorEntry.Record); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to load survivor user %s: %w", survivorID, err)
		}
		if err := tx.Get(ctx, mergedEntry.Record); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to load merged user %s: %w", mergedID, err)
		}

		// Step 3: move all provider accounts from the losing user to the survivor.
		// External API (appuser.AccountsOfUser) is sufficient: no change to
		// strongo/strongoapp required.
		for _, accountStr := range mergedEntry.Data.Accounts {
			acct, parseErr := appuser.ParseUserAccount(accountStr)
			if parseErr != nil {
				return fmt.Errorf("ExecuteMerge: failed to parse account %q on merged user: %w", accountStr, parseErr)
			}
			survivorEntry.Data.AddAccount(acct)
		}
		mergedEntry.Data.Accounts = nil

		// Step 4: tombstone the losing user with a forward pointer.
		// MergedIntoUserID stores the survivorID so late-arriving webhooks and
		// stale channel identities resolve through the tombstone (SYS-ID-030).
		mergedEntry.Data.MergedIntoUserID = survivorID

		// Step 5: persist both users.
		if err := tx.Set(ctx, survivorEntry.Record); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to save survivor user: %w", err)
		}
		if err := tx.Set(ctx, mergedEntry.Record); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to save merged user: %w", err)
		}

		// Step 6: mark proposal as executing.
		proposal.Status = dbo4mergeus.MergeStatusExecuting
		if err := tx.Set(ctx, proposalRecord); err != nil {
			return fmt.Errorf("ExecuteMerge: failed to update proposal status: %w", err)
		}
		return nil
	})
}

// WriteMergeAudit writes the MergeAuditDbo after the merge job completes.
// It is called outside the main transaction so that per-extension rekeyers
// can populate their rekeyEntries first.
func WriteMergeAudit(
	ctx context.Context,
	db dal.DB,
	survivorID, mergedID string,
	rekeyMap map[string]map[string]string,
) error {
	if err := accountguard.CheckUID(survivorID); err != nil {
		return err
	}
	if err := accountguard.CheckUID(mergedID); err != nil {
		return err
	}
	auditKey := dalrecord.NewKeyWithID(dbo4mergeus.MergeAuditsCollection,
		fmt.Sprintf("%s-into-%s-%d", mergedID, survivorID, time.Now().UnixNano()))
	audit := &dbo4mergeus.MergeAuditDbo{
		SurvivorID: survivorID,
		MergedID:   mergedID,
		RekeyMap:   rekeyMap,
		ExecutedAt: time.Now(),
	}
	if err := audit.Validate(); err != nil {
		return fmt.Errorf("WriteMergeAudit: invalid audit record: %w", err)
	}
	record := dalrecord.NewRecordWithData(auditKey, audit)
	return db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, record)
	})
}
