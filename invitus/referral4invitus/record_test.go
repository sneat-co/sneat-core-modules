package referral4invitus

import (
	"strings"
	"testing"
	"time"
)

func joinCandidate(referrer string, at time.Time) Candidate {
	return Candidate{Kind: CandidateJoin, ReferrerID: referrer, Source: JoinSource, At: at}
}

func TestCandidate_Validate(t *testing.T) {
	ref := Candidate{Kind: CandidateReferral, Code: testCode(1).Code, ReferrerID: "r", At: t0}
	for name, c := range map[string]Candidate{"referral": ref, "join": joinCandidate("r", t0)} {
		if err := c.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, tc := range []struct {
		name, want string
		c          Candidate
	}{
		{"unknown kind", "kind", Candidate{Kind: "x", ReferrerID: "r", At: t0}},
		{"referral bad code", "code", Candidate{Kind: CandidateReferral, Code: "bad", ReferrerID: "r", At: t0}},
		{"join with invite ID", "invite ID", Candidate{Kind: CandidateJoin, Code: "mi_x", ReferrerID: "r", At: t0}},
		{"join without time", "time", Candidate{Kind: CandidateJoin, ReferrerID: "r"}},
		{"join bad source", "source", Candidate{Kind: CandidateJoin, ReferrerID: "r", Source: "Bad!", At: t0}},
		{"no referrer", "referrerID", Candidate{Kind: CandidateJoin, At: t0}},
	} {
		if err := tc.c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error naming %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestRecord_Validate(t *testing.T) {
	var list []Candidate
	for i := 0; i < MaxCandidates; i++ {
		list = append(list, joinCandidate("r", t0.Add(time.Duration(i)*time.Minute)))
	}
	fixed := list[0]
	if err := (Record{FixedAt: t0, Fixed: &fixed, Candidates: list}).Validate(); err != nil {
		t.Fatalf("a full record must be valid: %v", err)
	}
	if err := (Record{Candidates: append(list, joinCandidate("r", t0))}).Validate(); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("too many candidates: %v", err)
	}
	if err := (Record{Candidates: []Candidate{{Kind: "x"}}}).Validate(); err == nil || !strings.Contains(err.Error(), "candidates[0]") {
		t.Errorf("bad candidate: %v", err)
	}
	if err := (Record{FixedAt: t0, Fixed: &Candidate{Kind: "x"}}).Validate(); err == nil || !strings.Contains(err.Error(), "fixed") {
		t.Errorf("bad fixed: %v", err)
	}
	if err := (Record{Fixed: &fixed}).Validate(); err == nil || !strings.Contains(err.Error(), "fixedAt") {
		t.Errorf("fixed without fixedAt: %v", err)
	}
}

func TestWithCandidates_KeepsNewestMax(t *testing.T) {
	var list []Candidate
	for i := 0; i < MaxCandidates+3; i++ {
		list = withCandidates(list, joinCandidate("r", t0.Add(time.Duration(i)*time.Minute)))
	}
	if len(list) != MaxCandidates || !list[0].At.Equal(t0.Add(3*time.Minute)) {
		t.Fatalf("want the newest %d, got %d starting %v", MaxCandidates, len(list), list[0].At)
	}
}

func TestLastValid(t *testing.T) {
	if lastValid(nil) != nil {
		t.Fatal("no candidates, no winner")
	}
	a, b, c := joinCandidate("a", t0), joinCandidate("b", t0), joinCandidate("c", t0.Add(-time.Hour))
	if got := lastValid([]Candidate{a, b, c}); got.ReferrerID != "b" {
		t.Fatalf("latest time wins, later on a tie: got %s", got.ReferrerID)
	}
}
