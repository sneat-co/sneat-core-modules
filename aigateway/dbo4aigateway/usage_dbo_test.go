package dbo4aigateway

import (
	"testing"
	"time"
)

func validUsage() *UsageDbo {
	return &UsageDbo{
		Product:      "sourcer",
		UserID:       "u1",
		SpaceID:      "s1",
		Purpose:      "qualify",
		Model:        "claude-haiku-4-5",
		InputTokens:  100,
		OutputTokens: 20,
		CostMicroUSD: 200,
		At:           time.Unix(1_700_000_000, 0),
	}
}

func TestUsageDbo_Validate_ok(t *testing.T) {
	if err := validUsage().Validate(); err != nil {
		t.Fatalf("valid record rejected: %v", err)
	}
	// UserID/SpaceID/Purpose are optional (system calls).
	v := validUsage()
	v.UserID, v.SpaceID, v.Purpose = "", "", ""
	if err := v.Validate(); err != nil {
		t.Fatalf("record without user/space/purpose rejected: %v", err)
	}
}

func TestUsageDbo_Validate_errors(t *testing.T) {
	cases := map[string]func(*UsageDbo){
		"missing product": func(v *UsageDbo) { v.Product = "  " },
		"missing model":   func(v *UsageDbo) { v.Model = "" },
		"negative input":  func(v *UsageDbo) { v.InputTokens = -1 },
		"negative output": func(v *UsageDbo) { v.OutputTokens = -1 },
		"negative cost":   func(v *UsageDbo) { v.CostMicroUSD = -1 },
		"zero time":       func(v *UsageDbo) { v.At = time.Time{} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			v := validUsage()
			mutate(v)
			if err := v.Validate(); err == nil {
				t.Fatalf("expected validation error for %q", name)
			}
		})
	}
}

func TestUsageDboInvalidCacheUsage(t *testing.T) {
	for _, v := range []UsageDbo{
		{Product: "p", Model: "m", InputTokens: 1, CacheReadInputTokens: -1},
		{Product: "p", Model: "m", InputTokens: 1, CacheWriteInputTokens: -1},
		{Product: "p", Model: "m", InputTokens: 1, CacheReadInputTokens: 2},
		{Product: "p", Model: "m", InputTokens: 2, CacheReadInputTokens: 1, CacheWriteInputTokens: 2},
	} {
		if err := v.Validate(); err == nil {
			t.Fatal("invalid cache accepted")
		}
	}
}
