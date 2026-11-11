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
	"github.com/stretchr/testify/require"
)

// Extend the admitted real-transaction decorator used by R6. Keep the latest
// owner record handed to Get (the verifier can read the same user earlier).
type historyR7RetainedOwnerTx struct {
	*historyR6RetainedSpaceTx
	ownerKey, anchorKey string
	ownerData           *dbo4userus.UserDbo
	onAnchor            func()
	anchorReads         int
}

func (p *historyR7RetainedOwnerTx) Get(ctx context.Context, rec r.Record) error {
	err := p.historyR6RetainedSpaceTx.Get(ctx, rec)
	if err == nil && rec.Key().String() == p.ownerKey {
		p.ownerData = rec.Data().(*dbo4userus.UserDbo)
	}
	if rec.Key().String() == p.anchorKey {
		p.anchorReads++
		if p.onAnchor != nil {
			p.onAnchor()
		}
	}
	return err
}
func historyR7ChangeRetainedIdentity(t *testing.T, tx *historyR7RetainedOwnerTx, kind, original string) {
	t.Helper()
	require.NotNil(t, tx.ownerData)
	require.NotNil(t, tx.loaded)
	switch kind {
	case "owner_blank":
		tx.ownerData.AccountContinuityID = ""
	case "owner_other":
		tx.ownerData.AccountContinuityID = "0123456789abcdef0123456789abcdef"
	case "creator_blank":
		tx.loaded.CreatedByAccountContinuityID = ""
	case "creator_other":
		tx.loaded.CreatedByAccountContinuityID = "0123456789abcdef0123456789abcdef"
	case "creator_uid":
		tx.loaded.CreatedBy = "foreign_owner"
	case "same":
		tx.ownerData.AccountContinuityID = original
		tx.loaded.CreatedByAccountContinuityID = original
	default:
		t.Fatalf("unknown identity mutation %s", kind)
	}
}

func TestHistoryR7LegacyOwnerIdentitySurvivesLateReadAndApplyBoundaries(t *testing.T) {
	for _, stage := range []string{"gate", "missing_anchor", "existing_anchor", "before_apply"} {
		for _, mutation := range []string{"owner_blank", "owner_other", "creator_blank", "creator_other", "creator_uid", "same"} {
			t.Run(stage+"_"+mutation, func(t *testing.T) {
				db := newProtectedMemoryDB(t)
				h := newHistoryTestHarness(t, db, "r7owner")
				if stage == "existing_anchor" {
					h.admitMemberAtomically("alice", "c_alice", "ma", "ba", time.Now().UTC(), c.PrivateMembershipSubjectMember, []string{"member"})
				}
				owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
				require.NoError(t, db.Get(context.Background(), owner.Record))
				originalCID := owner.Data.AccountContinuityID
				require.NotEqual(t, "0123456789abcdef0123456789abcdef", originalCID)
				child := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), child.Record))
				child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
				child.Data.LifecycleEpoch = ""
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
				anchorKey := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
				var priorAnchor dbo4spaceus.HistoryLineageDbo
				anchorExisted := stage == "existing_anchor"
				if anchorExisted {
					require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(anchorKey, &priorAnchor)))
				}
				req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: originalCID, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
				a := *NewChildSpaceLifecycleAuthority()
				epochCalls := 0
				a.newEpoch = func() (string, error) { epochCalls++; return "abcdef0123456789abcdef0123456789", nil }
				calls := 0
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					retained := &historyR7RetainedOwnerTx{historyR6RetainedSpaceTx: &historyR6RetainedSpaceTx{ReadwriteTransaction: tx, key: child.Key.String()}, ownerKey: owner.Key.String(), anchorKey: anchorKey.String()}
					mutate := func() { calls++; historyR7ChangeRetainedIdentity(t, retained, mutation, originalCID) }
					if stage == "gate" {
						ctx = WithOptedInGate(ctx, h.gate, GatedWriteAuthorizerFunc(func(_ context.Context, _ dal.ReadSession, p GatedWriteParams) error {
							require.Equal(t, WriteActionEnrollSpaceLegacyLineage, p.Action)
							mutate()
							return nil
						}))
					} else if stage != "before_apply" {
						retained.onAnchor = mutate
					}
					plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, retained, req)
					if stage == "before_apply" {
						require.NoError(t, err)
						require.Equal(t, originalCID, plan.Snapshot().CreatedByAccountContinuityID)
						mutate()
						require.Equal(t, originalCID, plan.Snapshot().CreatedByAccountContinuityID, "retained owner cannot rebind immutable snapshot")
						err = plan.Apply(ctx, retained)
					} else if mutation == "same" {
						require.NoError(t, err)
						require.Equal(t, originalCID, plan.Snapshot().CreatedByAccountContinuityID)
						err = plan.Apply(ctx, retained)
					}
					if mutation == "same" {
						require.NoError(t, err)
					} else {
						require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
						if stage != "before_apply" {
							require.Nil(t, plan)
						}
						require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
					}
					return nil
				}))
				require.Equal(t, 1, calls)
				if stage == "gate" && mutation != "same" {
					require.Zero(t, epochCalls)
				} else {
					require.Equal(t, 1, epochCalls)
				}
				after := dbo4spaceus.NewSpaceEntry(h.spaceID)
				require.NoError(t, db.Get(context.Background(), after.Record))
				afterOwner := dbo4userus.NewUserEntry(owner.ID)
				require.NoError(t, db.Get(context.Background(), afterOwner.Record))
				require.Equal(t, *owner.Data, *afterOwner.Data)
				var anchor dbo4spaceus.HistoryLineageDbo
				err := db.Get(context.Background(), r.NewRecordWithData(anchorKey, &anchor))
				if mutation == "same" {
					require.Equal(t, originalCID, after.Data.CreatedByAccountContinuityID)
					require.Equal(t, "abcdef0123456789abcdef0123456789", after.Data.LifecycleEpoch)
					require.NoError(t, err)
					require.Equal(t, originalCID, anchor.OriginOwnerAccountContinuityID)
					require.Equal(t, owner.ID, anchor.OriginOwnerUID)
				} else {
					require.Equal(t, *child.Data, *after.Data)
					if anchorExisted {
						require.NoError(t, err)
						require.Equal(t, priorAnchor, anchor)
					} else {
						require.True(t, r.IsNotFound(err))
					}
				}
			})
		}
	}
}

func TestHistoryR7LegacyLineageFactoryCannotRebindProvedOwner(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r7factory")
	owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
	require.NoError(t, db.Get(context.Background(), owner.Record))
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
	child.Data.LifecycleEpoch = ""
	child.Data.LineageID = ""
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
	calls := 0
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		retained := &historyR7RetainedOwnerTx{historyR6RetainedSpaceTx: &historyR6RetainedSpaceTx{ReadwriteTransaction: tx, key: child.Key.String()}, ownerKey: owner.Key.String()}
		a := *NewChildSpaceLifecycleAuthority()
		a.newLineage = func() (string, error) {
			calls++
			historyR7ChangeRetainedIdentity(t, retained, "owner_other", owner.Data.AccountContinuityID)
			return "0123456789abcdef0123456789abcdef", nil
		}
		plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, retained, req)
		require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
		require.Nil(t, plan)
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return nil
	}))
	require.Equal(t, 1, calls)
	after := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), after.Record))
	require.Equal(t, *child.Data, *after.Data)
}
