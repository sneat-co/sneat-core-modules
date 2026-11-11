// Copyright 2026 Sneat.app

package contract4authority

import (
	"context"
	"errors"
	"reflect"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
)

var (
	// ErrTrustedPrincipalDenied indicates that a trusted principal check failed.
	ErrTrustedPrincipalDenied = errors.New("trusted principal verification denied")
)

// ReservedPrincipalClaim holds atomic registration metadata for a reserved/system principal.
type ReservedPrincipalClaim struct {
	Version              int      `json:"version" firestore:"version"`
	UID                  string   `json:"uid" firestore:"uid"`
	SpaceID              string   `json:"spaceId" firestore:"spaceId"`
	Gate                 string   `json:"gate" firestore:"gate"`
	Marker               string   `json:"marker" firestore:"marker"`
	ContactID            string   `json:"contactId" firestore:"contactId"`
	Role                 string   `json:"role" firestore:"role"`
	Roles                []string `json:"roles" firestore:"roles"`
	MembershipGeneration string   `json:"membershipGeneration" firestore:"membershipGeneration"`
	BindingGeneration    string   `json:"bindingGeneration" firestore:"bindingGeneration"`
}

// ReservedPrincipalClaimKey returns the record key for a reserved principal claim.
func ReservedPrincipalClaimKey(authorityID string) *record.Key {
	return record.NewKeyWithParentAndID(record.NewKeyWithID("ext", "auth"), "reservedPrincipals", authorityID)
}

// TrustedPrincipal represents an in-process verified system actor.
// Client DTOs, headers, tokens, or configuration-selected values never grant this.
type TrustedPrincipal interface {
	AuthorityID() string
	Gate() string
	Marker() string
	VerifyCurrent(context.Context, dal.ReadSession) error
}

type trustedPrincipalKey struct{}

// WithTrustedPrincipal carries a verified trusted principal through context.
func WithTrustedPrincipal(ctx context.Context, principal TrustedPrincipal) context.Context {
	return context.WithValue(ctx, trustedPrincipalKey{}, principal)
}

// TrustedPrincipalFromContext retrieves the trusted principal from context, if present.
func TrustedPrincipalFromContext(ctx context.Context) (TrustedPrincipal, bool) {
	if ctx == nil {
		return nil, false
	}
	p, ok := ctx.Value(trustedPrincipalKey{}).(TrustedPrincipal)
	if !ok || p == nil {
		return nil, false
	}
	v := reflect.ValueOf(p)
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, false
	}
	return p, true
}
