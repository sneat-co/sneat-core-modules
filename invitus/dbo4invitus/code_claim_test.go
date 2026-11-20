package dbo4invitus

import (
	"testing"
	"time"
)

func TestCodeClaim_Validate(t *testing.T) {
	at := claimT0
	valid := CodeClaim{DiscountClaim: validClaim(DiscountKindCode)}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid code claim refused: %v", err)
	}
	counted := valid
	counted.Counted, counted.CountedStatus, counted.CountedAt = true, DiscountClaimReserved, &at
	if err := counted.Validate(); err != nil {
		t.Fatalf("counted code claim refused: %v", err)
	}
	cases := map[string]func(*CodeClaim){
		"voucher kind":    func(c *CodeClaim) { c.Kind = DiscountKindVoucher },
		"invalid claim":   func(c *CodeClaim) { c.Units = 0 },
		"counted status":  func(c *CodeClaim) { c.CountedStatus = "used" },
		"counted stale":   func(c *CodeClaim) { c.Counted, c.CountedStatus, c.CountedAt = true, "", &at },
		"counted no time": func(c *CodeClaim) { c.Counted, c.CountedStatus = true, DiscountClaimReserved },
		"counted zero time": func(c *CodeClaim) {
			c.Counted, c.CountedStatus, c.CountedAt = true, DiscountClaimReserved, &time.Time{}
		},
		"voucher ID":         func(c *CodeClaim) { c.CodeID = "V7K2QX9MPA" },
		"consumed regressed": func(c *CodeClaim) { c.CountedStatus = DiscountClaimConsumed },
		"zero countedAt":     func(c *CodeClaim) { c.CountedAt = &time.Time{} },
	}
	for name, mutate := range cases {
		c := valid
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected refusal", name)
		}
	}
}

func TestCounterContribution(t *testing.T) {
	for status, want := range map[string][2]int{
		DiscountClaimReserved: {1, 0}, DiscountClaimConsumed: {0, 1}, DiscountClaimReleased: {0, 0}, "": {0, 0},
	} {
		if r, a := CounterContribution(status); r != want[0] || a != want[1] {
			t.Errorf("%q: got (%d, %d)", status, r, a)
		}
	}
}
