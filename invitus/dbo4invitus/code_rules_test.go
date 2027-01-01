package dbo4invitus

import (
	"strings"
	"testing"
)

// These kinds are valid with a PIN and without one, whatever CodeRules says now.
func TestInviteDbo_Validate_WithAndWithoutPIN(t *testing.T) {
	targets := map[string][]string{
		TargetTypeCMReferral: {"u-host"}, TargetTypeCMGroup: {"g1", "u-host"},
		TargetTypeCommitment: {"c1", "r1", "accept"},
		TargetTypeCMVoucher:  {"v1", "1"}, TargetTypeQnAStageGuest: {"space1", "show1", "u-host"},
	}
	for targetType, ids := range targets {
		for _, pin := range []string{"abcdefghjk", ""} {
			v := qnaStageGuestInvite()
			v.TargetType, v.TargetIDs, v.Pin = targetType, ids, pin
			if err := v.Validate(); err != nil || !MayLackPIN(targetType) {
				t.Errorf("%s with PIN %q: %v", targetType, pin, err)
			}
		}
	}
	for _, targetType := range []string{"tracker"} {
		v := qnaStageGuestInvite()
		v.TargetType, v.Pin = targetType, ""
		if err := v.Validate(); err == nil || !strings.Contains(err.Error(), "pin") || MayLackPIN(targetType) {
			t.Errorf("%q needs a PIN: %v", targetType, err)
		}
	}
}

func TestCodeRuleOf(t *testing.T) {
	for _, tc := range []struct {
		product, targetType string
		want                CodeRule
	}{
		{"hextlers", "hextlers_room", CodeRule{PINNone, 6, 0}},
		{"committedme", "cm_referral", CodeRule{PINNone, 7, 35}},
		{"committedme", "cm_group", CodeRule{PINNone, 9, 35}},
		{"committedme", "cm_voucher", CodeRule{PINNone, 9, 35}},
		{"ibetican", "commitment", CodeRule{PINNone, 9, 35}},
		{"qnastage", "qnastage_guest", CodeRule{PINNone, 9, 35}},
		{"onedollarspot", "referral", CodeRule{PINNone, 7, 35}},
		{"qnastage", "referral", CodeRule{PINNone, 35, 0}},
		// Anything else needs a PIN.
		{"committedme", "referral", CodeRule{PINRequired, 9, 0}},
		{"qnastage", "cm_voucher", CodeRule{PINRequired, 9, 0}},
		{"committedme", "commitment", CodeRule{PINRequired, 9, 0}},
		{"", "", CodeRule{PINRequired, 9, 0}},
	} {
		if got := CodeRuleOf(tc.product, tc.targetType); got != tc.want {
			t.Errorf("%s %s: %+v", tc.product, tc.targetType, got)
		}
	}
	if NeedsPIN(TargetTypeReferral) || !NeedsPIN("tracker") || !NeedsPIN("") {
		t.Error("NeedsPIN does not follow the rules")
	}
	CodeRules()[CodeKind{}] = CodeRule{PIN: PINNone, Length: 1}
	if CodeRuleOf("", "").PIN != PINRequired {
		t.Error("CodeRules must return a copy")
	}
}

func TestIsMassInviteCode(t *testing.T) {
	for id, want := range map[string]bool{
		"K7M4PXQ": true, "K7M4PXQ2R": true, "mi_" + strings.Repeat("a", 32): true,
		"": false, "K7M4PX": false, "K7M4PXQ2": false, "K7M4PXQ2R4": false, "k7m4pxq": false, "K7M4/XQ": false, "mi_a": false,
	} {
		if IsMassInviteCode(id) != want {
			t.Errorf("%q: want %v", id, want)
		}
	}
}

func TestIsShortCodeOf(t *testing.T) {
	long := "mi_" + strings.Repeat("a", 32)
	for _, tt := range []struct {
		targetType, id string
		want           bool
	}{
		{TargetTypeCMGroup, "K7M4PXQ2R", true},
		{TargetTypeCMGroup, "K7M4PXQ", false},
		{TargetTypeCMReferral, "K7M4PXQ", true},
		{TargetTypeReferral, "K7M4PXQ", true},
		{TargetTypeQnAStageGuest, "K7M4PXQ2R", true},
		{TargetTypeReferral, long, false},
		{TargetTypeQnAStageVoucher, "K7M4PXQ2RT", false},
		{TargetTypeHextlersRoom, "K7M4PX", false},
		{"other", "K7M4PXQ2R", false},
	} {
		if got := IsShortCodeOf(tt.targetType, tt.id); got != tt.want {
			t.Errorf("%s %s: %v", tt.targetType, tt.id, got)
		}
	}
}
