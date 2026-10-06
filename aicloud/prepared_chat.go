// Copyright 2026 Sneat.app

package aicloud

import (
	"context"
	"encoding/hex"
	"errors"
	"iter"
	"reflect"
	"strings"

	"github.com/strongo/aichat/ai"
)

// PreparedCallRef is server-only, non-content metadata for the exact outbound
// chat body. It identifies what a separate trusted guard priced; it is not a
// monetary bound or permission to invoke a model.
type PreparedCallRef struct {
	Version          int    `json:"version" firestore:"version"`
	ProviderID       string `json:"providerId" firestore:"providerId"`
	ModelID          string `json:"modelId" firestore:"modelId"`
	Protocol         string `json:"protocol" firestore:"protocol"`
	BodySHA256       string `json:"bodySha256" firestore:"bodySha256"`
	OutputTokenField string `json:"outputTokenField" firestore:"outputTokenField"`
	MaxOutputTokens  int    `json:"maxOutputTokens" firestore:"maxOutputTokens"`
	WireRevision     int    `json:"wireRevision" firestore:"wireRevision"`
}

// Validate rejects an incomplete or unsupported prepared identity. It does
// not infer a price from a token count or a body digest.
func (p PreparedCallRef) Validate() error {
	if p.Version != 1 || p.ProviderID == "" || p.ModelID == "" || !preparedProtocolFieldValid(p.Protocol, p.OutputTokenField) ||
		p.WireRevision != 1 || p.MaxOutputTokens <= 0 ||
		len(p.BodySHA256) != 64 || strings.ToLower(p.BodySHA256) != p.BodySHA256 {
		return errors.New("aicloud: invalid prepared chat identity")
	}
	decoded, err := hex.DecodeString(p.BodySHA256)
	if err != nil || len(decoded) != 32 || p.BodySHA256 == strings.Repeat("0", 64) {
		return errors.New("aicloud: invalid prepared chat digest")
	}
	return nil
}

func preparedProtocolFieldValid(protocol, field string) bool {
	switch protocol {
	case "chat-completions":
		return field == "max_tokens" || field == "max_completion_tokens"
	case "anthropic-messages":
		return field == "max_tokens"
	default:
		return false
	}
}

// PreparedChatCall owns the already-finalized, one-use upstream invocation.
// Its Info is a value copy; callers must never rebuild a fresh invocation from
// that metadata after an admission replay.
type PreparedChatCall interface {
	Info() PreparedCallRef
	Stream(context.Context) iter.Seq2[ai.Event, error]
}

type routedPreparedChat struct {
	ref     PreparedCallRef
	request ai.PreparedChatCall
}

func (p *routedPreparedChat) Info() PreparedCallRef { return p.ref }

func (p *routedPreparedChat) Stream(ctx context.Context) iter.Seq2[ai.Event, error] {
	return p.request.Stream(ctx)
}

// PrepareGuardedChat resolves the trusted table row and product ceilings once
// before the money guard sees the final body digest. Single-upstream legacy
// routers have no table-owned provider identity and cannot use this route.
func (r *Router) PrepareGuardedChat(req ai.ChatRequest) (PreparedChatCall, error) {
	if r == nil || r.table == nil {
		return nil, errors.New("aicloud: guarded chat requires a provider table")
	}
	rt, routeErr := r.route(req.Product, req.Model)
	if routeErr != nil {
		return nil, routeErr
	}
	if rt.info.Provider == "" {
		return nil, errors.New("aicloud: guarded chat provider identity is missing")
	}
	req.Model = rt.info.ID
	if err := rt.ceilings.apply(&req); err != nil {
		return nil, err
	}
	upstream, ok := rt.upstream.(ai.GuardedChatPreparer)
	if !ok {
		return nil, errors.New("aicloud: selected provider cannot prepare guarded chat")
	}
	prepared, err := upstream.PrepareGuardedChat(req)
	if err != nil {
		return nil, err
	}
	if prepared == nil || nilPreparedChatCall(prepared) {
		return nil, errors.New("aicloud: selected provider returned no prepared chat")
	}
	info := prepared.PreparedInfo()
	ref := PreparedCallRef{
		Version: 1, ProviderID: rt.info.Provider, ModelID: info.Model,
		Protocol: info.Protocol, BodySHA256: hex.EncodeToString(info.BodySHA256[:]),
		OutputTokenField: info.OutputTokenField, MaxOutputTokens: info.MaxOutputTokens,
		WireRevision: info.WireRevision,
	}
	if info.Model != rt.info.ID || info.MaxOutputTokens != req.MaxTokens {
		return nil, errors.New("aicloud: prepared chat differs from selected route")
	}
	if err := ref.Validate(); err != nil {
		return nil, err
	}
	return &routedPreparedChat{ref: ref, request: prepared}, nil
}

func nilPreparedChatCall(prepared ai.PreparedChatCall) bool {
	v := reflect.ValueOf(prepared)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	default:
		return false
	}
}
