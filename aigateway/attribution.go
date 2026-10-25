package aigateway

import "context"

// Attribution identifies who and what an AI call is for, so usage can be metered
// per product and per user. It can be carried on a context so a caller deep in a
// stack — e.g. a product's LLM port whose signature has no attribution
// parameter — still meters correctly without threading extra parameters.
type Attribution struct {
	Product  string
	UserID   string
	SpaceID  string
	Purpose  string
	Resource InferenceAttribution
}

type attributionCtxKey struct{}

// WithAttribution returns a context carrying a. Explicit Request fields still
// take precedence over what is carried here (see ResolveAttribution).
func WithAttribution(ctx context.Context, a Attribution) context.Context {
	return context.WithValue(ctx, attributionCtxKey{}, a)
}

// AttributionFromContext returns the Attribution carried on ctx, if any.
func AttributionFromContext(ctx context.Context) (Attribution, bool) {
	a, ok := ctx.Value(attributionCtxKey{}).(Attribution)
	return a, ok
}

// ResolveAttribution merges a request's explicit attribution fields (which win)
// over any Attribution carried on ctx, yielding the final metering keys. Used by
// the host metering implementation.
func ResolveAttribution(ctx context.Context, r Request) Attribution {
	a, _ := AttributionFromContext(ctx)
	if r.Product != "" {
		a.Product = r.Product
	}
	if r.UserID != "" {
		a.UserID = r.UserID
	}
	if r.SpaceID != "" {
		a.SpaceID = r.SpaceID
	}
	if r.Purpose != "" {
		a.Purpose = r.Purpose
	}
	a.Resource = mergeInferenceAttribution(a.Resource, r.Resource)
	return a
}
