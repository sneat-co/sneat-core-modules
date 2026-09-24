// Copyright 2026 Sneat.app

package api4aicloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/sneat-co/sneat-go-core/apicore"
	"github.com/strongo/aichat/ai"
	"github.com/strongo/aichat/ai/cloudproto"
	"github.com/strongo/logus"
)

// Chat serves POST /v0/ai/chat: authenticated, allowance-checked, streamed
// chat completion. See package doc for the full behaviour contract.
func (h *Handler) Chat(w http.ResponseWriter, r *http.Request) {
	ctxWithUser, err := apicore.VerifyRequestAndCreateUserContext(w, r, chatVerify)
	if err != nil {
		return // response already written
	}

	body, err := readLimitedBody(r, maxChatBodyBytes)
	if err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "failed to read request body")
		return
	}
	var req ai.ChatRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "invalid JSON body")
		return
	}
	if len(req.Messages) == 0 {
		writeErrorResponse(w, http.StatusBadRequest, ai.ErrCodeInvalid, "messages must not be empty")
		return
	}

	product := productOf(r, req.Product)
	if !h.allowedProduct(product) {
		writeErrorResponse(w, http.StatusForbidden, ai.ErrCodeInvalid, fmt.Sprintf("product %q is not allowed", product))
		return
	}
	req.Product = product

	userID := ctxWithUser.User().GetUserID()
	now := h.cfg.Now()
	limit := h.cfg.Limits.DailyTokensFor(product)

	if h.cfg.Usage != nil {
		allowance, aerr := h.cfg.Usage.Allowance(ctxWithUser, userID, product, limit, now)
		if aerr != nil {
			logf(r, "aicloud: chat allowance read failed for product=%s user=%s: %v", product, userID, aerr)
		} else if limit > 0 && allowance.Used >= limit {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeQuota, "daily AI allowance exhausted")
			return
		}
	}

	var release func()
	if h.cfg.RateLimiter != nil {
		rel, ok := h.cfg.RateLimiter.Acquire(userID, now)
		if !ok {
			writeErrorResponse(w, http.StatusTooManyRequests, ai.ErrCodeRateLimited, "too many concurrent or per-minute AI requests")
			return
		}
		release = rel
	}
	if release != nil {
		defer release()
	}

	if h.cfg.LLM == nil {
		writeErrorResponse(w, http.StatusServiceUnavailable, ai.ErrCodeUpstream, "AI is not configured")
		return
	}

	h.streamChat(w, r, ctxWithUser, req, userID, product, limit, now)
}

// evOrErr pumps one iter.Seq2[ai.Event, error] item.
type evOrErr struct {
	ev  ai.Event
	err error
}

// streamChat writes the SSE response. It never buffers the full response:
// each upstream event is written and flushed as soon as it arrives, with an
// idle ": ping" comment every PingInterval. ctx (derived from the request's
// context) is what cancels the upstream call on client disconnect.
func (h *Handler) streamChat(w http.ResponseWriter, r *http.Request, ctx context.Context, req ai.ChatRequest, userID, product string, limit int64, now time.Time) {
	w.Header().Set("Content-Type", cloudproto.ContentTypeSSE)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	ch := make(chan evOrErr)
	go func() {
		defer close(ch)
		for ev, err := range h.cfg.LLM.Stream(ctx, req) {
			select {
			case ch <- evOrErr{ev: ev, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	ticker := time.NewTicker(h.cfg.PingInterval)
	defer ticker.Stop()

	var lastUsage *ai.Usage
	for {
		select {
		case item, ok := <-ch:
			if !ok {
				return
			}
			if item.err != nil {
				// A fatal upstream error is yielded as exactly one final
				// (ai.Event{Type: EventError, Error: e}, e): the event
				// already carries the error, so it is forwarded as-is
				// rather than synthesized. (An EventError with a nil Go
				// error is non-fatal and falls through the normal forward
				// path below, since item.err is nil in that case.)
				ev := item.ev
				if ev.Type != ai.EventError || ev.Error == nil {
					ev = ai.Event{Type: ai.EventError, Error: toAIError(item.err)}
				}
				_ = cloudproto.WriteEvent(w, ev)
				_ = rc.Flush()
				return
			}
			ev := item.ev
			if ev.Usage != nil {
				lastUsage = ev.Usage
			}
			if ev.Type == ai.EventCompleted {
				ev.Usage = h.meterCompletion(ctx, userID, product, limit, now, ev.Usage, lastUsage)
			}
			_ = cloudproto.WriteEvent(w, ev)
			_ = rc.Flush()
			if ev.Type == ai.EventCompleted {
				return
			}
		case <-ticker.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			_ = rc.Flush()
		case <-ctx.Done():
			return
		}
	}
}

// meterCompletion records the final token usage (best-effort — a metering
// failure is logged, never surfaced to the client) and returns a Usage
// carrying the resulting ai.Allowance, for the response.completed event.
func (h *Handler) meterCompletion(ctx context.Context, userID, product string, limit int64, now time.Time, completedUsage, lastUsage *ai.Usage) *ai.Usage {
	usage := completedUsage
	if usage == nil {
		usage = lastUsage
	}
	if usage == nil || h.cfg.Usage == nil {
		return completedUsage
	}
	tokens := usage.InputTokens + usage.OutputTokens + usage.CacheReadTokens + usage.CacheWriteTokens
	// Metering must survive a client disconnect (ctx already cancelled), so
	// it runs on a context that keeps auth/trace values but drops
	// cancellation.
	meterCtx := context.WithoutCancel(ctx)
	allowance, err := h.cfg.Usage.Consume(meterCtx, userID, product, tokens, limit, now)
	if err != nil {
		logus.Errorf(meterCtx, "aicloud: chat usage record failed for product=%s user=%s: %v", product, userID, err)
		return completedUsage
	}
	out := *usage
	out.Allowance = &allowance
	return &out
}

func toAIError(err error) *ai.Error {
	if aerr, ok := err.(*ai.Error); ok {
		return aerr
	}
	return &ai.Error{Code: ai.ErrCodeUpstream, Message: err.Error(), Retryable: true}
}
