// Copyright 2026 Sneat.app

// Package contract4authority exposes transaction admission without coupling
// Space and invitation domains to an authentication implementation.
package contract4authority

import (
	"context"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

// Admission is supplied by trusted composition from a verified native actor,
// never from a request DTO, product credential, email or operator boolean.
// VerifyCurrent performs reads only on the mutation's own session.
type Admission interface {
	AuthorityID() string
	InviteGate() string
	VerifyCurrent(context.Context, dal.ReadSession) error
}

type admissionKey struct{}

// WithAdmission carries trusted admission through existing facade contexts.
// It neither verifies a credential nor grants any Space membership or role.
func WithAdmission(ctx context.Context, admission Admission) context.Context {
	return context.WithValue(ctx, admissionKey{}, admission)
}

func FromContext(ctx context.Context) (Admission, bool) {
	if ctx == nil {
		return nil, false
	}
	a, ok := ctx.Value(admissionKey{}).(Admission)
	if !ok || a == nil {
		return nil, false
	}
	v := reflect.ValueOf(a)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, false
	}
	return a, true
}

// PrincipalClaimKey is the auth-owned reverse claim created atomically with a
// new product principal. Existence is a routing fence, never authority proof.
func PrincipalClaimKey(authorityID string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), "authorityPrincipals", authorityID)
}
