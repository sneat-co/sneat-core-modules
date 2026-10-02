// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"errors"
	"testing"

	"github.com/strongo/aichat/ai/decision"
)

func TestReserveSpend(t *testing.T) {
	if err := ReserveSpend(context.Background()); err != nil {
		t.Fatalf("with no reserver attached everything is admitted, got %v", err)
	}
	p := &spendProbe{}
	ctx := WithSpendReserver(context.Background(), p)
	if err := ReserveSpend(ctx); err != nil || p.n.Load() != 1 {
		t.Fatalf("err=%v calls=%d", err, p.n.Load())
	}
	p.refuse = ErrSpendRefused
	if err := ReserveSpend(ctx); !errors.Is(err, ErrSpendRefused) {
		t.Fatalf("err=%v", err)
	}
}

func TestErrSpendRefused_stopsAChain(t *testing.T) {
	if !errors.Is(ErrSpendRefused, decision.ErrBudget) {
		t.Fatal("a refusal must match decision.ErrBudget so a chain stops instead of falling through to a paid provider")
	}
}
