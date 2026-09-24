// Copyright 2026 Sneat.app

package dbo4aicloud

import (
	"testing"
	"time"
)

func valid() *AllowanceDbo {
	return &AllowanceDbo{Product: "sneat", UserID: "u1", Day: "2026-09-24", TokensUsed: 10, UpdatedAt: time.Now()}
}

func TestAllowanceDbo_Validate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid record should pass: %v", err)
	}

	t.Run("missing product", func(t *testing.T) {
		v := valid()
		v.Product = ""
		if err := v.Validate(); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("missing userID", func(t *testing.T) {
		v := valid()
		v.UserID = ""
		if err := v.Validate(); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("missing day", func(t *testing.T) {
		v := valid()
		v.Day = ""
		if err := v.Validate(); err == nil {
			t.Error("expected an error")
		}
	})
	t.Run("negative tokens", func(t *testing.T) {
		v := valid()
		v.TokensUsed = -1
		if err := v.Validate(); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestDocID(t *testing.T) {
	if got, want := DocID("sneat", "u1", "2026-09-24"), "sneat_u1_2026-09-24"; got != want {
		t.Errorf("DocID = %q, want %q", got, want)
	}
}
