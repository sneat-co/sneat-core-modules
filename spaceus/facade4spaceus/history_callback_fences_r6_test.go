package facade4spaceus

import (
	"context"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	r "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

type historyR6RetainedSpaceTx struct {
	dal.ReadwriteTransaction
	key    string
	loaded *dbo4spaceus.SpaceDbo
}

func (p *historyR6RetainedSpaceTx) Get(ctx context.Context, rec r.Record) error {
	err := p.ReadwriteTransaction.Get(ctx, rec)
	if err == nil && rec.Key().String() == p.key && p.loaded == nil {
		p.loaded = rec.Data().(*dbo4spaceus.SpaceDbo)
	}
	return err
}
func TestHistoryR6LateGateCallbackCannotBypassStatusOrPreparedSpaceValidation(t *testing.T) {
	for _, operation := range []string{"transition", "legacy"} {
		t.Run(operation, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6callback")
			owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
			require.NoError(t, db.Get(context.Background(), owner.Record))
			child := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), child.Record))
			child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
			if operation == "legacy" {
				child.Data.LifecycleEpoch = ""
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
			sys := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
			called := 0
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				retained := &historyR6RetainedSpaceTx{ReadwriteTransaction: tx, key: child.Key.String()}
				ctx = WithOptedInGate(ctx, h.gate, GatedWriteAuthorizerFunc(func(_ context.Context, _ dal.ReadSession, p GatedWriteParams) error {
					require.NotNil(t, retained.loaded)
					called++
					if operation == "transition" {
						require.Equal(t, WriteActionTransitionChildSpaceStatus, p.Action)
						retained.loaded.Status = dbmodels.StatusDeleted
					} else {
						require.Equal(t, WriteActionEnrollSpaceLegacyLineage, p.Action)
						retained.loaded.UserIDs = append(retained.loaded.UserIDs, "")
					}
					return nil
				}))
				a := NewChildSpaceLifecycleAuthority()
				if operation == "transition" {
					out, err := a.TransitionChildSpaceStatusInTransaction(ctx, retained, h.reservedSystemUID, time.Now().UTC(), c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: sys})
					require.ErrorIs(t, err, facade.ErrBadRequest)
					require.Empty(t, out)
				} else {
					plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, retained, c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID, SystemPrincipal: sys})
					require.NoError(t, err)
					require.ErrorContains(t, plan.Apply(ctx, retained), "space is invalid before legacy lineage enrollment")
				}
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			require.Equal(t, 1, called)
			after := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), after.Record))
			require.Equal(t, *child.Data, *after.Data)
		})
	}
}

func TestHistoryR6LegacyCallbackCannotClearOrReplaceProvedCreatorIncarnation(t *testing.T) {
	for _, mutation := range []string{"blank", "different", "same"} {
		t.Run(mutation, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6callbackcid")
			owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
			require.NoError(t, db.Get(context.Background(), owner.Record))
			child := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), child.Record))
			child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
			child.Data.LifecycleEpoch = ""
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
			a := *NewChildSpaceLifecycleAuthority()
			mints := 0
			a.newEpoch = func() (string, error) { mints++; return "0123456789abcdef0123456789abcdef", nil }
			req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
			called := 0
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				retained := &historyR6RetainedSpaceTx{ReadwriteTransaction: tx, key: child.Key.String()}
				ctx = WithOptedInGate(ctx, h.gate, GatedWriteAuthorizerFunc(func(_ context.Context, _ dal.ReadSession, p GatedWriteParams) error {
					require.Equal(t, WriteActionEnrollSpaceLegacyLineage, p.Action)
					require.NotNil(t, retained.loaded)
					called++
					switch mutation {
					case "blank":
						retained.loaded.CreatedByAccountContinuityID = ""
					case "different":
						retained.loaded.CreatedByAccountContinuityID = "0123456789abcdef0123456789abcdef"
					case "same":
						retained.loaded.CreatedByAccountContinuityID = owner.Data.AccountContinuityID
					}
					return nil
				}))
				plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, retained, req)
				if mutation == "same" {
					require.NoError(t, err)
					require.Equal(t, owner.Data.AccountContinuityID, plan.Snapshot().CreatedByAccountContinuityID)
					require.NoError(t, plan.Apply(ctx, retained))
				} else {
					require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
					require.ErrorContains(t, err, "changed during legacy enrollment")
					require.Nil(t, plan)
					require.Zero(t, mints)
					require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				}
				return nil
			}))
			require.Equal(t, 1, called)
			after := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), after.Record))
			require.Equal(t, owner.Data.AccountContinuityID, after.Data.CreatedByAccountContinuityID)
			require.Equal(t, h.lineageID, after.Data.LineageID)
			if mutation == "same" {
				require.Equal(t, 1, mints)
				require.Equal(t, "0123456789abcdef0123456789abcdef", after.Data.LifecycleEpoch)
			} else {
				require.Equal(t, *child.Data, *after.Data)
			}
		})
	}
}
