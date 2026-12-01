package aigateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"math/big"
)

// TextMessagesOneDispatchV1 describes a direct, synchronous text-only Messages
// request with thinking disabled, standard service, no tools/media/batch/extra
// pricing modifiers, no automatic retry and no redirects. The provider adapter
// must enforce this entire profile on the wire before claiming bounded support.
const TextMessagesOneDispatchV1 = "text-messages-standard-thinking-disabled-one-dispatch-v1"

var (
	ErrUnknownTariff      = errors.New("unknown inference tariff")
	ErrRetiredTariff      = errors.New("inference tariff retired for new admission")
	ErrUnsupportedRequest = errors.New("unsupported bounded inference request")
	ErrInvalidUsage       = errors.New("invalid inference usage")
	ErrCeilingOverflow    = errors.New("inference ceiling overflow")
	ErrSnapshotMismatch   = errors.New("inference snapshot mismatch")
)

// TariffSnapshot is an immutable historical registry value, not a caller price
// override. Rates are integer microUSD per million tokens. ContextInputUpperTokens
// is a deliberately conservative technical envelope, NOT an exact vendor limit.
// Only exact archived values are accepted for historical reconciliation. Retiring
// admission must preserve their archive entries unchanged; never reprice history.
type TariffSnapshot struct {
	Revision                    string
	Provider                    ProviderID
	RequestModel                string
	ModelFamilyRevision         string
	WireProfile                 string
	Currency                    string
	SourceCheckedUTCDate        string
	SourceURL                   string
	ContextInputUpperTokens     int64
	MaxOutputUpperTokens        int64
	InputMicroUSDPerMTok        int64
	CacheReadMicroUSDPerMTok    int64
	CacheWrite5mMicroUSDPerMTok int64
	CacheWrite1hMicroUSDPerMTok int64
	OutputMicroUSDPerMTok       int64
}

type tariffRecord struct {
	snapshot TariffSnapshot
	retired  bool
}

// tariffArchive is append-only. Retirement changes only the admission flag;
// new pricing/model facts get a NEW revision, never an overwritten snapshot.
// Entries are exact choices, deliberately independent of legacy prefix pricing.
var tariffArchive = [...]tariffRecord{
	{snapshot: TariffSnapshot{
		Revision: "deepseek-flash-1017-2026-10-26-peak-v1", Provider: ProviderDeepSeek,
		RequestModel: "deepseek-flash", ModelFamilyRevision: "DeepSeek-V4.1-Flash-1017",
		WireProfile: TextMessagesOneDispatchV1, Currency: "USD", SourceCheckedUTCDate: "2026-10-26",
		SourceURL: "https://api-docs.deepseek.com/quick_start/pricing/",
		// Official formatted limit1M; 2^20 is an upper envelope, not an exact claim.
		// Output384K similarly uses384*1024. Neither is a tokenizer approximation.
		ContextInputUpperTokens: 1048576, MaxOutputUpperTokens: 393216,
		InputMicroUSDPerMTok: 300000, CacheReadMicroUSDPerMTok: 6000,
		OutputMicroUSDPerMTok: 1200000,
	}},
	{snapshot: TariffSnapshot{
		Revision: "anthropic-haiku-4-5-20251001-2026-10-26-v1", Provider: ProviderAnthropic,
		RequestModel: "claude-haiku-4-5-20251001", ModelFamilyRevision: "claude-haiku-4-5-20251001",
		WireProfile: TextMessagesOneDispatchV1, Currency: "USD", SourceCheckedUTCDate: "2026-10-26",
		SourceURL: "https://platform.claude.com/docs/en/models/haiku-4-5/overview",
		// Official formatted200K/64K. These are conservative binary upper envelopes.
		ContextInputUpperTokens: 204800, MaxOutputUpperTokens: 65536,
		InputMicroUSDPerMTok: 1000000, CacheReadMicroUSDPerMTok: 100000,
		CacheWrite5mMicroUSDPerMTok: 1250000, CacheWrite1hMicroUSDPerMTok: 2000000,
		OutputMicroUSDPerMTok: 5000000,
	}},
}

// LookupTariff resolves an exact currently admitted choice; unknown aliases,
// endpoint identities, profiles and retired choices fail closed. Returned values
// are copies. The host must independently enforce the registered wire profile.
func LookupTariff(provider ProviderID, model, profile string) (TariffSnapshot, error) {
	return lookupTariff(tariffArchive[:], provider, model, profile)
}
func lookupTariff(archive []tariffRecord, provider ProviderID, model, profile string) (TariffSnapshot, error) {
	// Latest entry wins NEW admission; earlier entries remain historical proof.
	for i := len(archive) - 1; i >= 0; i-- {
		r := archive[i]
		s := r.snapshot
		if s.Provider == provider && s.RequestModel == model && s.WireProfile == profile {
			if r.retired {
				return TariffSnapshot{}, ErrRetiredTariff
			}
			return s, nil
		}
	}
	return TariffSnapshot{}, ErrUnknownTariff
}
func historicalTariff(archive []tariffRecord, s TariffSnapshot) error {
	for _, r := range archive {
		if r.snapshot == s {
			return nil
		}
	}
	return ErrSnapshotMismatch
}

// CeilingBasis identifies a conservative admission estimate, not actual billing
// evidence, a tokenizer count, a provider invoice guarantee or a financial grant.
const CeilingBasis = "context-envelope-max-input-rate"

// RequestCeiling is safe durable evidence; it contains no request text or key.
// Digest binds the adopted Request and entire registered snapshot/profile. The
// product adds its own scope/credential/authorization/lease claim separately.
type RequestCeiling struct {
	Version           int
	RequestDigest     string
	Tariff            TariffSnapshot
	InputUpperTokens  int64
	OutputUpperTokens int64
	Basis             string
	PeakMicroUSD      int64
}

// BuildRequestCeiling is for NEW admission: require the current exact snapshot,
// not merely any archived price. Normalize defaults (including MaxTokens/model)
// BEFORE this call, then send exactly that adopted request. No implied defaults.
func BuildRequestCeiling(req Request, s TariffSnapshot) (RequestCeiling, error) {
	return buildRequestCeiling(tariffArchive[:], req, s)
}
func buildRequestCeiling(archive []tariffRecord, req Request, s TariffSnapshot) (RequestCeiling, error) {
	current, e := lookupTariff(archive, s.Provider, s.RequestModel, s.WireProfile)
	if e != nil {
		return RequestCeiling{}, e
	}
	if s != current {
		return RequestCeiling{}, ErrSnapshotMismatch
	}
	if req.Model != s.RequestModel || req.MaxTokens <= 0 || int64(req.MaxTokens) > s.MaxOutputUpperTokens || len(req.Messages) == 0 {
		return RequestCeiling{}, ErrUnsupportedRequest
	}
	for _, m := range req.Messages {
		if m.Role != RoleUser && m.Role != RoleAssistant {
			return RequestCeiling{}, ErrUnsupportedRequest
		}
	}
	// Marshal the ENTIRE adopted request, not a hand-picked subset. Attribution
	// also binds the attempt. Profile binds host-side options absent from Request.
	// This closed DTO contains only strings, integers, slices and structs; JSON
	// encoding cannot fail. A future unsupported field must change this contract.
	raw, _ := json.Marshal(struct {
		Version int
		Request Request
		Tariff  TariffSnapshot
	}{1, req, s}, jsonv1.DefaultOptionsV1(), json.Deterministic(true))
	digest := sha256.Sum256(raw)
	rate := max(s.InputMicroUSDPerMTok, s.CacheReadMicroUSDPerMTok, s.CacheWrite5mMicroUSDPerMTok, s.CacheWrite1hMicroUSDPerMTok)
	peak, e := priceParts(tokenRate{s.ContextInputUpperTokens, rate}, tokenRate{int64(req.MaxTokens), s.OutputMicroUSDPerMTok})
	if e != nil {
		return RequestCeiling{}, e
	}
	return RequestCeiling{1, hex.EncodeToString(digest[:]), s, s.ContextInputUpperTokens, int64(req.MaxTokens), CeilingBasis, peak}, nil
}

type tokenRate struct{ tokens, rate int64 }

func priceParts(parts ...tokenRate) (int64, error) {
	total := new(big.Int)
	for _, p := range parts {
		if p.tokens < 0 || p.rate < 0 {
			return 0, ErrInvalidUsage
		}
		total.Add(total, new(big.Int).Mul(big.NewInt(p.tokens), big.NewInt(p.rate)))
	}
	total.Add(total, big.NewInt(999999))
	total.Div(total, big.NewInt(1000000))
	if !total.IsInt64() {
		return 0, ErrCeilingOverflow
	}
	return total.Int64(), nil
}

// CacheWriteBreakdown distinguishes absent TTL detail from reported zero. Counts
// must partition Usage.CacheWriteInputTokens. Aggregate usage presence remains
// UsageKnown in the response; this DTO never upgrades missing aggregate counts.
type CacheWriteBreakdown struct {
	Known                           bool
	FiveMinuteTokens, OneHourTokens int64
}

// UsageEstimate remains estimated USD. Unknown TTL writes use the greatest
// registered write rate and say so explicitly; they never become base-input cost.
type UsageEstimate struct {
	Cost  Cost
	Basis string
}

const (
	UsageTariffEstimate  = "tariff-estimate"
	UsageCacheUpperBound = "cache-upper-bound"
)

// EstimateUsageAtTariff reconciles trusted persisted HISTORICAL snapshots,
// including retired ones. It deliberately does not look up today's prices.
// Caller must pass usageKnown=false when aggregate fields were absent/invalid.
func EstimateUsageAtTariff(s TariffSnapshot, u Usage, usageKnown bool, b CacheWriteBreakdown) (UsageEstimate, error) {
	return estimateUsageAtTariff(tariffArchive[:], s, u, usageKnown, b)
}
func estimateUsageAtTariff(archive []tariffRecord, s TariffSnapshot, u Usage, known bool, b CacheWriteBreakdown) (UsageEstimate, error) {
	unknown := UsageEstimate{Cost: Cost{Kind: CostUnknown}}
	if e := historicalTariff(archive, s); e != nil {
		return unknown, e
	}
	if !known || u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadInputTokens < 0 || u.CacheWriteInputTokens < 0 ||
		u.CacheReadInputTokens > u.InputTokens || u.CacheWriteInputTokens > u.InputTokens-u.CacheReadInputTokens ||
		b.FiveMinuteTokens < 0 || b.OneHourTokens < 0 {
		return unknown, ErrInvalidUsage
	}
	if b.Known {
		// Subtraction comparison avoids signed overflow from malformed huge sums.
		if b.FiveMinuteTokens > u.CacheWriteInputTokens || b.OneHourTokens != u.CacheWriteInputTokens-b.FiveMinuteTokens {
			return unknown, ErrInvalidUsage
		}
	} else if b.FiveMinuteTokens != 0 || b.OneHourTokens != 0 {
		return unknown, ErrInvalidUsage
	}
	if s.Provider == ProviderDeepSeek && (u.CacheWriteInputTokens != 0 || b.FiveMinuteTokens != 0 || b.OneHourTokens != 0) {
		return unknown, ErrInvalidUsage
	}
	parts := []tokenRate{{u.InputTokens - u.CacheReadInputTokens - u.CacheWriteInputTokens, s.InputMicroUSDPerMTok},
		{u.CacheReadInputTokens, s.CacheReadMicroUSDPerMTok}, {u.OutputTokens, s.OutputMicroUSDPerMTok}}
	basis := UsageTariffEstimate
	if b.Known {
		parts = append(parts, tokenRate{b.FiveMinuteTokens, s.CacheWrite5mMicroUSDPerMTok}, tokenRate{b.OneHourTokens, s.CacheWrite1hMicroUSDPerMTok})
	} else if u.CacheWriteInputTokens > 0 {
		basis = UsageCacheUpperBound
		parts = append(parts, tokenRate{u.CacheWriteInputTokens, max(s.CacheWrite5mMicroUSDPerMTok, s.CacheWrite1hMicroUSDPerMTok)})
	}
	amount, e := priceParts(parts...)
	if e != nil {
		return unknown, e
	}
	return UsageEstimate{Cost: Cost{Kind: CostEstimate, TariffRevision: s.Revision, MicroUSD: amount}, Basis: basis}, nil
}

// DispatchEvidence describes transport evidence, NOT a provider charge decision.
// The conservative zero value is unknown. Only proved local failure before any
// transport invocation is not-dispatched. Timeout/HTTP/SDK error/expired lease
// cannot establish that. Bounded hosts must prohibit retries and redirects.
type DispatchEvidence string

const (
	DispatchUnknown           DispatchEvidence = ""
	DispatchNotDispatched     DispatchEvidence = "not-dispatched"
	DispatchMayHaveDispatched DispatchEvidence = "may-have-dispatched"
	DispatchResponseReceived  DispatchEvidence = "response-received"
)

var ErrModelIdentityMismatch = errors.New("inference served model identity mismatch")

// ModelIdentityEvidence never claims that a mutable provider alias proves the
// dated family in a tariff snapshot. Alias-only evidence must remain observable
// in the attempt; an unexpected identity is drift, never silently repriced.
type ModelIdentityEvidence string

const (
	ModelIdentityPinned    ModelIdentityEvidence = "pinned-identity"
	ModelIdentityAliasOnly ModelIdentityEvidence = "alias-only"
)

// MatchServedModel checks a historical snapshot without converting an alias
// into proof of a pinned vendor version. Missing/unexpected IDs fail closed.
func MatchServedModel(s TariffSnapshot, served string) (ModelIdentityEvidence, error) {
	if e := historicalTariff(tariffArchive[:], s); e != nil {
		return "", e
	}
	if served == s.ModelFamilyRevision {
		return ModelIdentityPinned, nil
	}
	if served == s.RequestModel {
		return ModelIdentityAliasOnly, nil
	}
	return "", ErrModelIdentityMismatch
}

// CompletionOutcome preserves transport evidence even when Complete returns an
// error. FailureCode is sanitized and must never contain a vendor error/body,
// endpoint, credential or request. Usage presence remains Response.UsageKnown.
type CompletionOutcome struct {
	// CacheWrite preserves observed TTL detail, even when invalid. Known is false
	// when absent/partial; it never changes aggregate Response.UsageKnown.
	// Consumers validate it against aggregate usage with EstimateUsageAtTariff.
	CacheWrite  CacheWriteBreakdown
	Response    Response
	Dispatch    DispatchEvidence
	FailureCode string
}

// BoundedClient is an OPTIONAL capability; existing Client behavior is unchanged.
// Prepare performs no inference dispatch. The adapter must deep-copy the adopted
// request/config and expose only the immutable value ceiling for durable claims.
type BoundedClient interface {
	Prepare(ctx context.Context, req Request) (PreparedCompletion, error)
}

// PreparedCompletion is an opaque, locally single-use provider call. Persist the
// product attempt/dispatch intent/reservation BEFORE Complete, and enforce current
// authority separately. The implementation must enforce the registered profile,
// no redirects/retries and conservative error evidence. A process/lease failure
// must not recreate this object as proof that its old attempt never dispatched.
type PreparedCompletion interface {
	Ceiling() RequestCeiling
	Complete(ctx context.Context) (CompletionOutcome, error)
}
