package facade4mergeus

import (
	"context"
	"testing"
	"time"

	"github.com/sneat-co/sneat-core-modules/userus/mergeus/dbo4mergeus"
	"github.com/strongo/validation"
)

// TestProposalID verifies the deterministic, order-independent ID.
func TestProposalID(t *testing.T) {
	id1 := dbo4mergeus.ProposalID("userA", "userB")
	id2 := dbo4mergeus.ProposalID("userB", "userA")
	if id1 != id2 {
		t.Errorf("ProposalID is not symmetric: got %q and %q", id1, id2)
	}
	want := "userA:userB"
	if id1 != want {
		t.Errorf("ProposalID(\"userA\",\"userB\") = %q, want %q", id1, want)
	}
}

// TestMergeProposalDbo_Validate exercises the Validate method.
func TestMergeProposalDbo_Validate(t *testing.T) {
	now := time.Now()

	t.Run("valid", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			UserB:     "bbb",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		if err := p.Validate(); err != nil {
			t.Errorf("Validate() unexpected error: %v", err)
		}
	})

	t.Run("missing_userA", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserB:     "bbb",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for missing userA, got nil")
		}
	})

	t.Run("missing_userB", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for missing userB, got nil")
		}
	})

	t.Run("same_user", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			UserB:     "aaa",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for userA==userB, got nil")
		}
	})

	t.Run("userA_greater_than_userB", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "zzz",
			UserB:     "aaa",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for userA > userB, got nil")
		}
	})

	t.Run("unknown_evidence", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			UserB:     "bbb",
			Evidence:  "unknown-evidence",
			Status:    dbo4mergeus.MergeStatusProposed,
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for unknown evidence, got nil")
		}
	})

	t.Run("unknown_status", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			UserB:     "bbb",
			Evidence:  dbo4mergeus.EvidenceUserInitiated,
			Status:    "unknown-status",
			CreatedAt: now,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for unknown status, got nil")
		}
	})

	t.Run("zero_createdAt", func(t *testing.T) {
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:    "aaa",
			UserB:    "bbb",
			Evidence: dbo4mergeus.EvidenceWebSession,
			Status:   dbo4mergeus.MergeStatusProposed,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for zero createdAt, got nil")
		}
	})

	t.Run("decidedAt_before_createdAt", func(t *testing.T) {
		earlier := now.Add(-time.Hour)
		p := &dbo4mergeus.MergeProposalDbo{
			UserA:     "aaa",
			UserB:     "bbb",
			Evidence:  dbo4mergeus.EvidenceVerifiedPhoneMatch,
			Status:    dbo4mergeus.MergeStatusConfirmed,
			CreatedAt: now,
			DecidedAt: &earlier,
		}
		err := p.Validate()
		if err == nil {
			t.Error("Validate() expected error for decidedAt before createdAt, got nil")
		}
	})
}

// TestMergeAuditDbo_Validate exercises the MergeAuditDbo.Validate method.
func TestMergeAuditDbo_Validate(t *testing.T) {
	now := time.Now()

	t.Run("valid", func(t *testing.T) {
		a := &dbo4mergeus.MergeAuditDbo{
			SurvivorID: "survivor1",
			MergedID:   "merged1",
			ExecutedAt: now,
		}
		if err := a.Validate(); err != nil {
			t.Errorf("Validate() unexpected error: %v", err)
		}
	})

	t.Run("missing_survivorID", func(t *testing.T) {
		a := &dbo4mergeus.MergeAuditDbo{
			MergedID:   "merged1",
			ExecutedAt: now,
		}
		if err := a.Validate(); err == nil {
			t.Error("Validate() expected error for missing survivorID, got nil")
		}
	})

	t.Run("missing_mergedID", func(t *testing.T) {
		a := &dbo4mergeus.MergeAuditDbo{
			SurvivorID: "survivor1",
			ExecutedAt: now,
		}
		if err := a.Validate(); err == nil {
			t.Error("Validate() expected error for missing mergedID, got nil")
		}
	})

	t.Run("same_ids", func(t *testing.T) {
		a := &dbo4mergeus.MergeAuditDbo{
			SurvivorID: "user1",
			MergedID:   "user1",
			ExecutedAt: now,
		}
		if err := a.Validate(); err == nil {
			t.Error("Validate() expected error for survivorID==mergedID, got nil")
		}
	})

	t.Run("zero_executedAt", func(t *testing.T) {
		a := &dbo4mergeus.MergeAuditDbo{
			SurvivorID: "survivor1",
			MergedID:   "merged1",
		}
		if err := a.Validate(); err == nil {
			t.Error("Validate() expected error for zero executedAt, got nil")
		}
	})
}

// TestProposeMerge_SelfMergeRejection verifies that proposing a merge of a
// user with themselves fails at the validation layer (before any DB call).
func TestProposeMerge_SelfMergeRejection(t *testing.T) {
	_, err := ProposeMerge(context.TODO(), nil, "u1", "u1", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
	if err == nil {
		t.Error("ProposeMerge(\"u1\",\"u1\",...) expected error, got nil")
	}
	if !validation.IsBadRequestError(err) {
		t.Errorf("ProposeMerge self-merge error should be a bad request error, got: %T %v", err, err)
	}
}

// TestProposeMerge_EmptyUserID verifies that missing userID1 fails early.
func TestProposeMerge_EmptyUserID(t *testing.T) {
	t.Run("empty_userID1", func(t *testing.T) {
		_, err := ProposeMerge(context.TODO(), nil, "", "u2", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err == nil {
			t.Error("ProposeMerge(\"\",\"u2\",...) expected error, got nil")
		}
	})

	t.Run("empty_userID2", func(t *testing.T) {
		_, err := ProposeMerge(context.TODO(), nil, "u1", "", dbo4mergeus.EvidenceVerifiedPhoneMatch, "")
		if err == nil {
			t.Error("ProposeMerge(\"u1\",\"\",...) expected error, got nil")
		}
	})
}
