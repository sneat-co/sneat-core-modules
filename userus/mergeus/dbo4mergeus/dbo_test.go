package dbo4mergeus

import (
	"testing"
	"time"
)

func TestMergeAuditDbo_Validate(t *testing.T) {
	now := time.Now()
	valid := MergeAuditDbo{
		SurvivorID: "user-1",
		MergedID:   "user-2",
		ExecutedAt: now,
		RekeyMap: map[string]map[string]string{
			"col1": {"old": "new"},
		},
		BeforeStateHashes: map[string]string{
			"col1": "hash1",
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid audit dbo, got: %v", err)
	}

	// Missing survivor ID
	{
		a := valid
		a.SurvivorID = ""
		if err := a.Validate(); err == nil {
			t.Fatal("expected error on missing survivorID")
		}
	}

	// Missing merged ID
	{
		a := valid
		a.MergedID = ""
		if err := a.Validate(); err == nil {
			t.Fatal("expected error on missing mergedID")
		}
	}

	// SurvivorID == MergedID
	{
		a := valid
		a.MergedID = a.SurvivorID
		if err := a.Validate(); err == nil {
			t.Fatal("expected error when survivorID == mergedID")
		}
	}

	// ExecutedAt is zero
	{
		a := valid
		a.ExecutedAt = time.Time{}
		if err := a.Validate(); err == nil {
			t.Fatal("expected error on zero executedAt")
		}
	}
}

func TestProposalID(t *testing.T) {
	id1 := ProposalID("user-b", "user-a")
	id2 := ProposalID("user-a", "user-b")
	if id1 != "user-a:user-b" || id2 != "user-a:user-b" {
		t.Fatalf("expected user-a:user-b, got id1=%q, id2=%q", id1, id2)
	}
}

func TestMergeProposalDbo_Validate(t *testing.T) {
	now := time.Now()
	decided := now.Add(time.Minute)
	valid := MergeProposalDbo{
		UserA:     "user-a",
		UserB:     "user-b",
		Evidence:  EvidenceVerifiedPhoneMatch,
		Status:    MergeStatusProposed,
		CreatedAt: now,
		DecidedAt: &decided,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid proposal, got: %v", err)
	}

	// Missing userA
	{
		p := valid
		p.UserA = ""
		if err := p.Validate(); err == nil {
			t.Fatal("expected error on missing userA")
		}
	}

	// Missing userB
	{
		p := valid
		p.UserB = ""
		if err := p.Validate(); err == nil {
			t.Fatal("expected error on missing userB")
		}
	}

	// UserA == UserB
	{
		p := valid
		p.UserB = p.UserA
		if err := p.Validate(); err == nil {
			t.Fatal("expected error when userA == userB")
		}
	}

	// UserA > UserB
	{
		p := valid
		p.UserA = "user-z"
		p.UserB = "user-a"
		if err := p.Validate(); err == nil {
			t.Fatal("expected error when userA > userB")
		}
	}

	// Evidence kinds
	for _, ev := range []MergeEvidenceKind{
		EvidenceVerifiedPhoneMatch,
		EvidenceUserInitiated,
		EvidenceWebSession,
	} {
		p := valid
		p.Evidence = ev
		if err := p.Validate(); err != nil {
			t.Fatalf("expected evidence %s to be valid, got: %v", ev, err)
		}
	}
	// Invalid evidence
	{
		p := valid
		p.Evidence = "unknown-evidence"
		if err := p.Validate(); err == nil {
			t.Fatal("expected error on unknown evidence")
		}
	}

	// Status kinds
	for _, st := range []MergeProposalStatus{
		MergeStatusProposed,
		MergeStatusConfirmed,
		MergeStatusExecuting,
		MergeStatusExecuted,
		MergeStatusAborted,
	} {
		p := valid
		p.Status = st
		if err := p.Validate(); err != nil {
			t.Fatalf("expected status %s to be valid, got: %v", st, err)
		}
	}
	// Invalid status
	{
		p := valid
		p.Status = "unknown-status"
		if err := p.Validate(); err == nil {
			t.Fatal("expected error on unknown status")
		}
	}

	// CreatedAt is zero
	{
		p := valid
		p.CreatedAt = time.Time{}
		if err := p.Validate(); err == nil {
			t.Fatal("expected error on zero createdAt")
		}
	}

	// DecidedAt nil is valid
	{
		p := valid
		p.DecidedAt = nil
		if err := p.Validate(); err != nil {
			t.Fatalf("expected nil decidedAt to be valid, got: %v", err)
		}
	}

	// DecidedAt before CreatedAt
	{
		p := valid
		before := now.Add(-time.Minute)
		p.DecidedAt = &before
		if err := p.Validate(); err == nil {
			t.Fatal("expected error when decidedAt before createdAt")
		}
	}
}
