// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/sneat-co/sneat-core-modules/aicloud/telemetry"
	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/sneat-co/sneat-go-core/apicore/verify"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/logus"
)

const maxInteractionBodyBytes = 32 * verify.KB

var interactionVerify = verify.Request(
	verify.AuthenticationRequired(true),
	verify.MinimumContentLength(verify.MinJSONRequestSize),
	verify.MaximumContentLength(maxInteractionBodyBytes),
)

type InteractionReport = cloudproto.InteractionReport

type aiCallObservation struct {
	ID                  string            `json:"ai_call_id"`
	Provider            string            `json:"provider,omitempty"`
	Adapter             string            `json:"adapter,omitempty"`
	Model               string            `json:"model,omitempty"`
	ModelTier           string            `json:"model_tier,omitempty"`
	RouteReason         string            `json:"route_reason,omitempty"`
	StartedAt           time.Time         `json:"started_at"`
	FirstTokenAt        *time.Time        `json:"first_token_at,omitempty"`
	CompletedAt         time.Time         `json:"completed_at"`
	DurationMS          int64             `json:"duration_ms"`
	TimeToFirstTokenMS  *int64            `json:"time_to_first_token_ms,omitempty"`
	Status              string            `json:"status"`
	FinishReason        string            `json:"finish_reason,omitempty"`
	ErrorCode           string            `json:"error_code,omitempty"`
	Usage               *usageObservation `json:"usage,omitempty"`
	UserMessageChars    int               `json:"user_message_chars"`
	UserMessageWords    int               `json:"user_message_words"`
	ContextMessageCount int               `json:"context_message_count"`
	ContextChars        int               `json:"context_chars"`
}

// Input/output are present whenever the provider reported a Usage object,
// including a genuine zero. Optional provider-specific categories stay null
// when the adapter cannot distinguish absent from zero.
type usageObservation struct {
	InputTokens      int64  `json:"inputTokens"`
	OutputTokens     int64  `json:"outputTokens"`
	CacheReadTokens  *int64 `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens *int64 `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens  *int64 `json:"reasoningTokens,omitempty"`
}

func newAICall(now time.Time) aiCallObservation {
	return aiCallObservation{ID: uuid.NewString(), StartedAt: now, Status: "incomplete"}
}

func (o *aiCallObservation) observe(ev ai.Event, err error, now time.Time) {
	if ev.Type == ai.EventStarted {
		o.Provider, o.Model = ev.Provider, ev.Model
	}
	if ev.Type == ai.EventTextDelta && o.FirstTokenAt == nil {
		o.FirstTokenAt = &now
	}
	if ev.Usage != nil {
		usage := &usageObservation{InputTokens: ev.Usage.InputTokens, OutputTokens: ev.Usage.OutputTokens}
		if ev.Usage.CacheReadTokens != 0 {
			usage.CacheReadTokens = &ev.Usage.CacheReadTokens
		}
		if ev.Usage.CacheWriteTokens != 0 {
			usage.CacheWriteTokens = &ev.Usage.CacheWriteTokens
		}
		if ev.Usage.ReasoningTokens != 0 {
			usage.ReasoningTokens = &ev.Usage.ReasoningTokens
		}
		o.Usage = usage
	}
	if ev.Type == ai.EventCompleted {
		o.Status = "completed"
		o.FinishReason = ev.StopReason
		o.CompletedAt = now
	}
	if ev.Type == ai.EventError || err != nil {
		o.Status = "provider_error"
		o.CompletedAt = now
		if errors.Is(err, context.DeadlineExceeded) {
			o.Status = "timeout"
		} else if errors.Is(err, context.Canceled) {
			o.Status = "cancelled"
		}
		if ev.Error != nil {
			o.ErrorCode = ev.Error.Code
			switch ev.Error.Code {
			case "timeout", "deadline_exceeded":
				o.Status = "timeout"
			case ai.ErrCodeCanceled:
				o.Status = "cancelled"
			}
		}
	}
}

func (h *Handler) emitAICall(ctx context.Context, o aiCallObservation, interactionID, userID, product string, client *ai.ClientContext) {
	if h.cfg.ProviderName != "" {
		o.Adapter, o.Provider = o.Provider, h.cfg.ProviderName
	}
	o.Provider = safeDimension(o.Provider)
	o.Adapter = safeDimension(o.Adapter)
	o.Model = safeDimension(o.Model)
	o.RouteReason = safeDimension(o.RouteReason)
	o.ErrorCode = safeDimension(o.ErrorCode)
	o.FinishReason = safeDimension(o.FinishReason)
	if o.Status != "completed" && ctx.Err() != nil {
		o.Status, o.ErrorCode = "cancelled", "cancelled"
	}
	if o.CompletedAt.IsZero() {
		o.CompletedAt = h.cfg.Now().UTC()
	}
	o.DurationMS = o.CompletedAt.Sub(o.StartedAt).Milliseconds()
	if o.FirstTokenAt != nil {
		ms := o.FirstTokenAt.Sub(o.StartedAt).Milliseconds()
		o.TimeToFirstTokenMS = &ms
	}
	payload, _ := json.Marshal(o, jsonv1.DefaultOptionsV1())
	h.emit(ctx, telemetry.Event{
		EventID: uuid.NewString(), InteractionID: interactionID,
		EventType: "ai_call", OccurredAt: o.CompletedAt, UserID: userID,
		Product: product, Payload: string(payload),
	}, client)
}

func interactionIDOf(id string) string {
	if _, err := uuid.Parse(id); err == nil {
		return id
	}
	return uuid.NewString()
}

// Interaction accepts a bounded client report even when no AI call was made.
func (h *Handler) Interaction(w http.ResponseWriter, r *http.Request) {
	ctx, err := apicore.VerifyRequestAndCreateUserContext(w, r, interactionVerify)
	if err != nil {
		return
	}
	body, err := readLimitedBody(r, maxInteractionBodyBytes)
	if err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "failed to read request body")
		return
	}
	var report InteractionReport
	if err := json.UnmarshalDecode(jsontext.NewDecoder(strings.NewReader(string(body))), &report, jsonv1.DefaultOptionsV1(), json.RejectUnknownMembers(true)); err != nil || !validReport(report) {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "the request is invalid")
		return
	}
	product := productOf(r, report.Product)
	if !h.allowedProduct(product) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, "product is not allowed")
		return
	}
	report.Product = product // bind the stored report to the authenticated product policy
	data, _ := json.Marshal(report, jsonv1.DefaultOptionsV1())
	h.emit(ctx, telemetry.Event{
		EventID: uuid.NewString(), InteractionID: report.InteractionID,
		EventType: "interaction", OccurredAt: h.cfg.Now().UTC(),
		UserID: ctx.User().GetUserID(), Product: product,
		Payload: string(data),
	}, report.ClientContext)
	w.WriteHeader(http.StatusAccepted)
}

func validReport(r InteractionReport) bool {
	if _, err := uuid.Parse(r.InteractionID); err != nil {
		return false
	}
	if r.RetryOfInteraction != "" {
		if _, err := uuid.Parse(r.RetryOfInteraction); err != nil {
			return false
		}
	}
	if r.UserMessageChars < 0 || r.UserMessageWords < 0 || r.UserMessageChars > 1_000_000 || r.UserMessageWords > 1_000_000 ||
		(r.UserMessageTokens != nil && (*r.UserMessageTokens < 0 || *r.UserMessageTokens > 1_000_000)) ||
		len(r.DetectionSteps) > 16 || len(r.ActionExecutions) > 32 || r.Status == "" || !validDimension(r.Status, 32) || !validDimension(r.Outcome, 64) {
		return false
	}
	for _, s := range r.DetectionSteps {
		if s.Method == "" || !validDimension(s.Method, 32) || !validDimension(s.Detector, 64) || !validDimension(s.Version, 64) || !validDimension(s.Result, 128) || len(s.Actions) > 16 || len(s.Domains) > 16 {
			return false
		}
		for _, value := range append(append([]string{}, s.Actions...), s.Domains...) {
			if !validDimension(value, 128) {
				return false
			}
		}
		if s.Confidence != nil && (*s.Confidence < 0 || *s.Confidence > 1) {
			return false
		}
	}
	for _, a := range r.ActionExecutions {
		if a.Action == "" || a.Status == "" || !validDimension(a.Action, 128) || !validDimension(a.Status, 32) || !validDimension(a.Code, 64) {
			return false
		}
	}
	return validClientContext(r.ClientContext)
}

func validClientContext(c *ai.ClientContext) bool {
	if c == nil {
		return true
	}
	fields := []string{c.InstallationID, c.SessionID, c.ConversationID, c.Feature, c.Client.Type, c.Client.Name, c.Client.Version, c.Platform.OS, c.Platform.Arch, c.Locale}
	for _, s := range fields {
		if !validDimension(s, 128) {
			return false
		}
	}
	if c.InstallationID != "" {
		if _, err := uuid.Parse(c.InstallationID); err != nil {
			return false
		}
	}
	return true
}

// Telemetry dimensions must be short identifiers, never free-form user text.
// Existing chat and decision requests still succeed if context is invalid;
// emit simply omits those untrusted dimensions.
func validDimension(s string, max int) bool {
	if len(s) > max {
		return false
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		switch r {
		case '-', '_', '.', ':', '/', '+', '=':
			continue
		}
		return false
	}
	return true
}

func safeDimension(s string) string {
	if validDimension(s, 128) {
		return s
	}
	return ""
}

// messageMeasures counts the new user message, rather than all historical
// messages and context blocks sent to the provider.
func messageMeasures(messages []ai.Message) (chars, words int) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == ai.RoleUser {
			return utf8.RuneCountInString(messages[i].Text), len(strings.Fields(messages[i].Text))
		}
	}
	return 0, 0
}

func (h *Handler) emit(ctx context.Context, event telemetry.Event, client *ai.ClientContext) {
	if h.cfg.Telemetry == nil {
		return
	}
	if client != nil && validClientContext(client) {
		event.Feature = client.Feature
		event.InstallationID = client.InstallationID
		event.SessionID = client.SessionID
		event.ConversationID = client.ConversationID
		event.ClientType = client.Client.Type
		event.ClientName = client.Client.Name
		event.ClientVersion = client.Client.Version
		event.OS = client.Platform.OS
		event.Arch = client.Platform.Arch
		event.Locale = client.Locale
	}
	// A disconnected stream can still publish its final outcome. Bound the
	// transport and keep its failure out of the user-visible result.
	pubCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 300*time.Millisecond)
	defer cancel()
	if err := h.cfg.Telemetry.Publish(pubCtx, event); err != nil {
		logus.Warningf(ctx, "aicloud: telemetry publish failed: %v", err)
	}
}
