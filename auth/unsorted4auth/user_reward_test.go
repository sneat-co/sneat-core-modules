package unsorted4auth

import "testing"

func TestUserRewardBalance_AddRewardPoints(t *testing.T) {
	b := &UserRewardBalance{}

	// Add first reward
	changed := b.AddRewardPoints(1, 10)
	if !changed || b.RewardPoints != 10 || len(b.RewardIDs) != 1 || b.RewardIDs[0] != 1 {
		t.Fatalf("first AddRewardPoints failed: changed=%v, b=%+v", changed, b)
	}

	// Add same reward again (should return changed=false)
	changed = b.AddRewardPoints(1, 10)
	if changed || b.RewardPoints != 10 {
		t.Fatalf("duplicate AddRewardPoints should not change: changed=%v, b=%+v", changed, b)
	}

	// Add second reward
	changed = b.AddRewardPoints(2, 5)
	if !changed || b.RewardPoints != 15 || len(b.RewardIDs) != 2 || b.RewardIDs[0] != 2 {
		t.Fatalf("second AddRewardPoints failed: changed=%v, b=%+v", changed, b)
	}
}
