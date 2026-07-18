package aigateway

import (
	"context"
	"testing"
)

func TestAttributionContextRoundTrip(t *testing.T) {
	ctx := context.Background()
	if _, ok := AttributionFromContext(ctx); ok {
		t.Fatal("empty context should carry no attribution")
	}
	a := Attribution{Product: "sourcer", UserID: "u1", SpaceID: "s1", Purpose: "qualify"}
	ctx = WithAttribution(ctx, a)
	got, ok := AttributionFromContext(ctx)
	if !ok || got != a {
		t.Fatalf("AttributionFromContext = %+v, %v; want %+v, true", got, ok, a)
	}
}

func TestResolveAttribution(t *testing.T) {
	base := Attribution{Product: "sourcer", UserID: "owner", SpaceID: "space", Purpose: "qualify"}
	ctx := WithAttribution(context.Background(), base)

	// Empty request fields fall back to the context attribution.
	if got := ResolveAttribution(ctx, Request{}); got != base {
		t.Errorf("fallback: got %+v, want %+v", got, base)
	}

	// Explicit request fields win field-by-field over the context (each of the
	// four fields overridden here to exercise every override branch).
	req := Request{Product: "commitius", UserID: "u2", SpaceID: "space2", Purpose: "summarise"}
	got := ResolveAttribution(ctx, req)
	want := Attribution{Product: "commitius", UserID: "u2", SpaceID: "space2", Purpose: "summarise"}
	if got != want {
		t.Errorf("override: got %+v, want %+v", got, want)
	}

	// With no context attribution, request fields stand alone.
	got = ResolveAttribution(context.Background(), Request{Product: "sourcer", UserID: "u"})
	if want := (Attribution{Product: "sourcer", UserID: "u"}); got != want {
		t.Errorf("no-ctx: got %+v, want %+v", got, want)
	}
}
