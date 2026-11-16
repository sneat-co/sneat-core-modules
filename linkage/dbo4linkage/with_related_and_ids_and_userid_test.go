package dbo4linkage

import "testing"

func TestNewWithRelatedAndIDsAndUserID_AllocatesEmbeddedGraphOnly(t *testing.T) {
	v := NewWithRelatedAndIDsAndUserID()
	if v == nil || v.WithRelatedAndIDs == nil {
		t.Fatal("embedded WithRelatedAndIDs must be allocated")
	}
	if v.UserID != "" {
		t.Errorf("allocation must not supply a user id, got %q", v.UserID)
	}
	if v.ACL != nil {
		t.Error("allocation must not supply an ACL")
	}
	if len(v.Related) != 0 {
		t.Errorf("allocation must not supply relationships, got %v", v.Related)
	}
}
