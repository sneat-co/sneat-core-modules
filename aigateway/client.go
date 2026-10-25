// Package aigateway is the SDK-free interface product backends call for AI
// completions. The concrete implementation (a provider adapter plus usage
// metering) is wired in the host, so backends depend only on this package and
// never pull in a vendor SDK.
//
// Every call is metered: the tokens the provider reports and the cost computed
// from the model price table are attributed to a product and, where known, a
// user and space, then recorded via facade4aigateway. That is the whole point
// of routing AI calls through here rather than calling a vendor SDK directly —
// usage and cost become queryable per product and per user.
package aigateway

import "context"

// Client is the narrow completion interface product backends depend on.
type Client interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// Role of a chat message.
type Role string

const (
	// RoleUser is a message from the user/caller.
	RoleUser Role = "user"
	// RoleAssistant is a message from the model.
	RoleAssistant Role = "assistant"
)

// Message is one turn in a completion request.
type Message struct {
	Role Role
	Text string
}

// Request is one completion call plus its metering attribution. Attribution
// fields left empty fall back to any Attribution carried on the context (see
// WithAttribution); an explicitly-set field always wins.
type Request struct {
	// Attribution — the metering keys for this call.
	Product  string               // owning product, e.g. "sourcer"
	UserID   string               // acting user; for background runs, the owner
	SpaceID  string               // optional tenant/space
	Purpose  string               // fine-grained tag, e.g. "qualify", "price-estimate"
	Resource InferenceAttribution // optional per-attempt resource linkage

	// Prompt.
	Model     string // optional; the host default is used when empty
	System    string
	Messages  []Message
	MaxTokens int
}

// Usage is the token count reported by the provider for a call.
type Usage struct {
	// InputTokens includes cache reads/writes. Provider adapters normalize vendors
	// whose input count excludes cached tokens into this common total.
	InputTokens           int64
	OutputTokens          int64
	CacheReadInputTokens  int64
	CacheWriteInputTokens int64
}

// Response is the completion result plus the metered usage and computed cost.
type Response struct {
	Text     string
	Provider ProviderID // configured provider that actually handled the request
	Cost     Cost       // explicit evidence and tariff; zero unknown is never actual zero
	Model    string     // the model the provider actually served
	Usage    Usage
	// CostMicroUSD is the cost in micro-USD (1e-6 USD) from the model price
	// table; 0 when the served model has no price entry (the usage is still
	// recorded with its token counts so cost can be backfilled).
	CostMicroUSD int64
}
