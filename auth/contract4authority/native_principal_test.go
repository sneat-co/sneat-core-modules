// Copyright 2026 Sneat.app

package contract4authority

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeTrustedPrincipal struct {
	id     string
	gate   string
	marker string
	err    error
}

func (f *fakeTrustedPrincipal) AuthorityID() string                                  { return f.id }
func (f *fakeTrustedPrincipal) Gate() string                                         { return f.gate }
func (f *fakeTrustedPrincipal) Marker() string                                       { return f.marker }
func (f *fakeTrustedPrincipal) VerifyCurrent(context.Context, dal.ReadSession) error { return f.err }

func TestTrustedPrincipalContextTransport(t *testing.T) {
	tests := []struct {
		name string
		ctx  context.Context
	}{
		{name: "nil context", ctx: nil},
		{name: "empty background context", ctx: context.Background()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, ok := TrustedPrincipalFromContext(tt.ctx)
			assert.False(t, ok)
			assert.Nil(t, p)
		})
	}

	ctx := context.Background()
	fake := &fakeTrustedPrincipal{id: "system-1", gate: "cm.system", marker: "committed"}
	withP := WithTrustedPrincipal(ctx, fake)

	got, ok := TrustedPrincipalFromContext(withP)
	require.True(t, ok)
	assert.Equal(t, "system-1", got.AuthorityID())
	assert.Equal(t, "cm.system", got.Gate())
	assert.Equal(t, "committed", got.Marker())

	var nilPtr *fakeTrustedPrincipal
	withNil := WithTrustedPrincipal(ctx, nilPtr)
	gotNil, okNil := TrustedPrincipalFromContext(withNil)
	assert.False(t, okNil)
	assert.Nil(t, gotNil)
}

func TestReservedPrincipalClaimKey(t *testing.T) {
	key := ReservedPrincipalClaimKey("sys-uid-123")
	require.NotNil(t, key)
	assert.Equal(t, "reservedPrincipals", key.Collection())
	assert.Equal(t, "sys-uid-123", key.ID)
	assert.Equal(t, "ext/auth/reservedPrincipals/sys-uid-123", key.String())
}
