// Copyright 2026 Sneat.app
package contract4spaceus

import (
	"context"
	"fmt"
	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExplicitGatedWritePolicyResolution(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		p := GatedWriteParams{Gate: "explicit.context", SpaceID: "parent", Action: WriteActionCreateChildSpace, ActorUserID: "system"}
		allow := GatedWriteAuthorizerFunc(func(context.Context, dal.ReadSession, GatedWriteParams) error { return nil })
		require.NoError(t, CheckGatedWrite(ctx, tx, p), "ordinary unconfigured gate remains legacy compatible")
		require.ErrorIs(t, CheckExplicitGatedWrite(ctx, tx, p), ErrGatedWriteDenied)
		require.ErrorIs(t, CheckExplicitGatedWrite(WithGatedWriteAuthorizer(ctx, allow), tx, p), ErrGatedWriteDenied)
		require.ErrorIs(t, CheckExplicitGatedWrite(WithGatedWriteAuthorizer(WithOptedInGate(ctx, p.Gate, nil), allow), tx, p), ErrGatedWriteDenied)
		require.ErrorIs(t, CheckExplicitGatedWrite(WithOptedInGate(ctx, p.Gate, GatedWriteAuthorizerFunc(nil)), tx, p), ErrGatedWriteDenied)
		require.NoError(t, CheckExplicitGatedWrite(WithOptedInGate(ctx, p.Gate, allow), tx, p))
		p.Gate = ""
		require.ErrorIs(t, CheckExplicitGatedWrite(ctx, tx, p), ErrGatedWriteDenied)
		// Unique immutable registry policies survive test count2 without resetting
		// application state; registered denial/nil remains authoritative over context.
		for _, nilPolicy := range []bool{false, true} {
			p.Gate = fmt.Sprintf("explicit.registered.%s.%t", t.Name(), nilPolicy)
			if !IsGateOptedIn(p.Gate) {
				var auth GatedWriteAuthorizer
				if !nilPolicy {
					auth = GatedWriteAuthorizerFunc(func(context.Context, dal.ReadSession, GatedWriteParams) error { return ErrGatedWriteDenied })
				}
				require.NoError(t, OptInGateWritePolicy(p.Gate, auth))
			}
			require.ErrorIs(t, CheckExplicitGatedWrite(WithOptedInGate(ctx, p.Gate, allow), tx, p), ErrGatedWriteDenied)
		}
		return nil
	}))
}
