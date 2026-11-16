package dto4userus

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func testReferralCode(i int) ReferralCode {
	return ReferralCode{Code: fmt.Sprintf("mi_%032d", i), Source: "whatsapp", At: time.Date(2026, 11, 18, 9, i, 0, 0, time.UTC)}
}

func TestReferralCode_Validate(t *testing.T) {
	if err := testReferralCode(1).Validate(); err != nil {
		t.Fatalf("valid code refused: %v", err)
	}
	noSource := testReferralCode(1)
	noSource.Source = ""
	if err := noSource.Validate(); err != nil {
		t.Fatalf("a code without a source must be valid: %v", err)
	}
	for _, tc := range []struct {
		name, field string
		mutate      func(*ReferralCode)
	}{
		{"empty code", "code", func(c *ReferralCode) { c.Code = "" }},
		{"short code", "code", func(c *ReferralCode) { c.Code = "mi_abc" }},
		{"wrong prefix", "code", func(c *ReferralCode) { c.Code = "xx_" + strings.Repeat("a", 32) }},
		{"code with PIN appended", "code", func(c *ReferralCode) { c.Code = "mi_" + strings.Repeat("a", 28) + "&pin" }},
		{"bad source", "source", func(c *ReferralCode) { c.Source = "WhatsApp!" }},
		{"long source", "source", func(c *ReferralCode) { c.Source = strings.Repeat("a", MaxReferralSourceLength+1) }},
		{"zero time", "at", func(c *ReferralCode) { c.At = time.Time{} }},
	} {
		c := testReferralCode(1)
		tc.mutate(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.field) {
			t.Errorf("%s: want an error naming %q, got %v", tc.name, tc.field, err)
		}
	}
}

func TestReferralCodes_Validate(t *testing.T) {
	var codes ReferralCodes
	for i := 0; i < MaxReferralCodes; i++ {
		codes = append(codes, testReferralCode(i))
	}
	if err := codes.Validate(); err != nil {
		t.Fatalf("%d codes must be valid: %v", MaxReferralCodes, err)
	}
	if err := append(codes, testReferralCode(MaxReferralCodes)).Validate(); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("more than %d codes must be refused, got %v", MaxReferralCodes, err)
	}
	if err := (ReferralCodes{testReferralCode(1), testReferralCode(1)}).Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("a duplicate code must be refused, got %v", err)
	}
	if err := (ReferralCodes{{Code: "bad"}}).Validate(); err == nil || !strings.Contains(err.Error(), "referralCodes[0]") {
		t.Errorf("an invalid code must be refused with its index, got %v", err)
	}
	if err := (ReferralCodes(nil)).Validate(); err != nil {
		t.Errorf("no codes must be valid: %v", err)
	}
}

func TestInitUserRecordRequest_Validate_ReferralCodes(t *testing.T) {
	r := InitUserRecordRequest{ReferralCodes: ReferralCodes{testReferralCode(1)}}
	if err := r.Validate(); err != nil {
		t.Fatalf("valid referral codes refused: %v", err)
	}
	r.ReferralCodes = ReferralCodes{{Code: "bad"}}
	if err := r.Validate(); err == nil {
		t.Fatal("invalid referral codes must fail the request")
	}
}
