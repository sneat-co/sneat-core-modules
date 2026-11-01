// Copyright 2026 Sneat.app

package contract4authority

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/stretchr/testify/require"
)

type testAdmission struct{}

func (testAdmission) AuthorityID() string                                  { return "fixture-authority" }
func (testAdmission) InviteGate() string                                   { return "fixture-gate" }
func (testAdmission) VerifyCurrent(context.Context, dal.ReadSession) error { return nil }
func TestAuthorityContextPreservesOnlyExplicitTrustedAdmission(t *testing.T) {
	for _, ctx := range []context.Context{nil, context.Background()} {
		a, ok := FromContext(ctx)
		require.False(t, ok)
		require.Nil(t, a)
	}
	ctx := WithAdmission(context.Background(), testAdmission{})
	a, ok := FromContext(ctx)
	require.True(t, ok)
	require.Equal(t, "fixture-authority", a.AuthorityID())
	var absent *testAdmission
	ctx = WithAdmission(context.Background(), absent)
	_, ok = FromContext(ctx)
	require.False(t, ok)
	require.Equal(t, "ext/auth/authorityPrincipals/fixture-authority", PrincipalClaimKey("fixture-authority").String())
}
