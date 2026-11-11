package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6CleanupRefusesAllOwnedNativeData(t *testing.T) {
	request := c.SpaceDataCleanupRequest{SpaceID: "r6_cleanup", ModuleID: "spaceus", ActorUserID: "alice"}
	for _, kind := range []string{"empty", "extension", "lineage", "receipt"} {
		t.Run(kind, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			if kind != "empty" {
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					var record dalrecord.Record
					switch kind {
					case "extension":
						record = dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleKey(request.SpaceID, "spaceus"), &map[string]any{"retained": true})
					case "lineage":
						record = dalrecord.NewRecordWithData(dbo4spaceus.NewHistoryLineageKey(request.SpaceID, "0123456789abcdef0123456789abcdef"), &dbo4spaceus.HistoryLineageDbo{Version: 1, SpaceID: request.SpaceID, LineageID: "0123456789abcdef0123456789abcdef", OriginOwnerUID: "alice", EnrollmentMode: "created", CreatedAt: time.Now().UTC()})
					case "receipt":
						record = dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKey(request.SpaceID, "spaceus", "systemChildReceipts", "receipt"), &map[string]any{"retained": true})
					}
					return tx.Set(ctx, record)
				}))
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				plan, err := SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(ctx, tx, request)
				require.NoError(t, err)
				require.Equal(t, kind == "empty", plan.IsEmpty())
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	db := newProtectedMemoryDB(t)
	failure := errors.New("r6 cleanup read unavailable")
	for _, at := range []int{1, 2, 3} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
			plan, err := SpaceDataCleanupParticipant().PrepareSpaceDataCleanup(ctx, fault, request)
			require.True(t, fault.hit)
			require.ErrorIs(t, err, failure)
			require.Nil(t, plan)
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
}
