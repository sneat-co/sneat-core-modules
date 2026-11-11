package facade4spaceus

import (
	"context"
	"errors"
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

func TestHistoryR6LegacyEnrollmentChecksLiveOwnerAndParentBeforeMetadata(t *testing.T) {
	for _, name := range []string{"bad_request", "bad_space", "deleted_space", "root_disallowed", "child_disallowed", "wrong_parent", "parent_deleted", "wrong_creator", "wrong_system", "system_not_bound", "system_generation", "owner_missing", "owner_bad", "owner_merged", "owner_no_incarnation", "wrong_incarnation", "creator_incarnation", "creator_unproven", "creator_time", "unauthenticated", "wrong_authenticated_actor"} {
		t.Run(name, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6legacy")
			space := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), space.Record))
			parent := dbo4spaceus.NewSpaceEntry(h.parentID)
			require.NoError(t, db.Get(context.Background(), parent.Record))
			owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
			require.NoError(t, db.Get(context.Background(), owner.Record))
			space.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
			space.Data.LifecycleEpoch = ""
			space.Data.LineageID = ""
			a := NewChildSpaceLifecycleAuthority()
			req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ExpectedParentSpaceID: h.parentID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
			want := error(nil)
			switch name {
			case "bad_request":
				req.ExpectedOwnerAccountContinuityID = ""
			case "bad_space":
				space.Data.Version = 0
				want = c.ErrChildSpaceLifecycleUnavailable
			case "deleted_space":
				space.Data.Status = dbmodels.StatusDeleted
				want = c.ErrChildSpaceLifecycleUnavailable
			case "root_disallowed":
				space.Data.ParentSpaceID = ""
				want = c.ErrChildSpaceLifecycleUnavailable
			case "child_disallowed":
				req.AllowRootSpace = true
				req.ExpectedParentSpaceID = ""
				want = c.ErrChildSpaceLifecycleUnavailable
			case "wrong_parent":
				req.ExpectedParentSpaceID = "other_parent"
				want = c.ErrMismatchedParent
			case "parent_deleted":
				parent.Data.Status = dbmodels.StatusDeleted
				want = facade.ErrForbidden
			case "wrong_creator":
				req.ExpectedOwnerUID = "somebody"
				want = facade.ErrForbidden
			case "wrong_system":
				req.SystemPrincipal.ExpectedUserID = "somebody"
				want = facade.ErrForbidden
			case "system_not_bound":
				space.Data.CreatedBy = "human"
				req.ExpectedOwnerUID = "human"
				space.Data.UserIDs = []string{"human"}
				parent.Data.UserIDs = nil
				want = facade.ErrForbidden
			case "system_generation":
				req.SystemPrincipal.ExpectedBindingGeneration = "rotated"
				want = c.ErrGenerationProofLost
			case "owner_missing":
				req.ExpectedOwnerUID = "missing"
				space.Data.CreatedBy = "missing"
				space.Data.UserIDs = append(space.Data.UserIDs, "missing")
				want = facade.ErrForbidden
			case "owner_bad":
				owner.Data.AccountContinuityID = "bad"
				want = c.ErrSpaceLineageUnavailable
			case "owner_merged":
				owner.Data.MergedIntoUserID = "next_owner"
				want = c.ErrPrivateMembershipMerged
			case "owner_no_incarnation":
				owner.Data.AccountContinuityID = ""
				want = c.ErrSpaceLineageUnavailable
			case "wrong_incarnation":
				req.ExpectedOwnerAccountContinuityID = "0123456789abcdef0123456789abcdef"
				want = facade.ErrForbidden
			case "creator_incarnation":
				space.Data.CreatedByAccountContinuityID = "0123456789abcdef0123456789abcdef"
				want = facade.ErrForbidden
			case "creator_unproven":
				space.Data.CreatedByAccountContinuityID = ""
				want = c.ErrSpaceLineageUnavailable
			case "creator_time":
				space.Data.CreatedAt = owner.Data.CreatedAt.Add(-time.Hour)
				want = facade.ErrForbidden
			case "unauthenticated":
				req.SystemPrincipal = nil
				want = facade.ErrUnauthorized
			case "wrong_authenticated_actor":
				req.SystemPrincipal = nil
				want = facade.ErrUnauthorized
			}
			// The system verifier reads owner before legacy owner validation. For tests
			// of human owner corruption keep the system principal's own account intact.
			if name == "owner_bad" || name == "owner_no_incarnation" || name == "owner_merged" {
				human := dbo4userus.NewUserEntry("human")
				*human.Data = *owner.Data
				human.Data.BootstrapMarker = ""
				human.Data.CreatedAt = space.Data.CreatedAt.Add(-time.Hour)
				historyR6StoreCorruptRecord(t, db, human.Record)
				req.ExpectedOwnerUID = "human"
				space.Data.CreatedBy = "human"
				space.Data.UserIDs = append(space.Data.UserIDs, "human")
			}
			historyR6StoreCorruptRecord(t, db, space.Record)
			historyR6StoreCorruptRecord(t, db, parent.Record)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if name == "wrong_authenticated_actor" {
					ctx = facade.NewContextWithUserID(ctx, "stranger")
				}
				plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, req)
				if want != nil {
					require.ErrorIs(t, err, want)
				} else {
					require.ErrorContains(t, err, "expectedOwnerAccountContinuityId")
				}
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			after := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), after.Record))
			require.Empty(t, after.Data.LineageID)
			require.Empty(t, after.Data.LifecycleEpoch)
		})
	}
}

func TestHistoryR6LegacyExistingAnchorAndClockMustRemainCanonical(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6oldanchor")
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", time.Now().UTC(), c.PrivateMembershipSubjectMember, []string{"member"})
	owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
	require.NoError(t, db.Get(context.Background(), owner.Record))
	child := dbo4spaceus.NewSpaceEntry(h.spaceID)
	require.NoError(t, db.Get(context.Background(), child.Record))
	child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
	req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ExpectedParentSpaceID: h.parentID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID, SystemPrincipal: &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}}
	key := dbo4spaceus.NewHistoryLineageKey(h.spaceID, h.lineageID)
	var original dbo4spaceus.HistoryLineageDbo
	require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &original)))
	failure := errors.New("r6 legacy anchor read failed")
	for _, name := range []string{"read_error", "invalid", "missing_anchor", "zero_clock", "version_overflow"} {
		t.Run(name, func(t *testing.T) {
			a := *NewChildSpaceLifecycleAuthority()
			changed := *child.Data
			switch name {
			case "invalid":
				bad := original
				bad.OriginOwnerUID = "foreign"
				historyR6StoreCorruptRecord(t, db, r.NewRecordWithData(key, &bad))
			case "missing_anchor", "zero_clock":
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Delete(ctx, key) }))
				if name == "zero_clock" {
					a.now = func() time.Time { return time.Time{} }
				}
			case "version_overflow":
				changed.Version = int(^uint(0) >> 1)
				changed.LifecycleEpoch = ""
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					return tx.Set(ctx, dbo4spaceus.NewSpaceEntryWithDbo(h.spaceID, &changed).Record)
				}))
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				use := tx
				if name == "read_error" {
					use = historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key.String(), mode: "get_error", err: failure}
				}
				plan, err := a.PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, use, req)
				switch name {
				case "missing_anchor":
					require.NoError(t, err)
					require.Equal(t, h.lineageID, plan.Snapshot().LineageID)
					require.NoError(t, plan.Apply(ctx, use))
					return nil
				case "read_error", "invalid":
					require.ErrorIs(t, err, c.ErrSpaceLineageUnavailable)
				case "zero_clock":
					require.ErrorContains(t, err, "createdAt")
				case "version_overflow":
					require.ErrorContains(t, err, "version")
				}
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				if err := tx.Set(ctx, child.Record); err != nil {
					return err
				}
				return tx.Set(ctx, r.NewRecordWithData(key, &original))
			}))
		})
	}
}

func TestHistoryR6LegacyBareOwnerAndRootSystemAssertionsDoNotGrantAuthority(t *testing.T) {
	for _, mode := range []string{"child_manager_absent", "root_manager_absent", "different_actor", "root_system"} {
		t.Run(mode, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			h := newHistoryTestHarness(t, db, "r6bareowner")
			owner := dbo4userus.NewUserEntry(h.reservedSystemUID)
			require.NoError(t, db.Get(context.Background(), owner.Record))
			child := dbo4spaceus.NewSpaceEntry(h.spaceID)
			require.NoError(t, db.Get(context.Background(), child.Record))
			child.Data.CreatedAt = owner.Data.CreatedAt.Add(time.Hour)
			child.Data.LifecycleEpoch = ""
			req := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: h.spaceID, ActorUID: h.reservedSystemUID, ExpectedOwnerUID: h.reservedSystemUID, ExpectedOwnerAccountContinuityID: owner.Data.AccountContinuityID}
			if mode == "root_manager_absent" || mode == "root_system" {
				child.Data.ParentSpaceID = ""
				req.AllowRootSpace = true
			}
			if mode == "different_actor" {
				req.ActorUID = "stranger"
			}
			if mode == "root_system" {
				req.SystemPrincipal = &c.VerifySystemPrincipalParams{SpaceID: h.spaceID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error { return tx.Set(ctx, child.Record) }))
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				ctx = facade.NewContextWithUserID(ctx, req.ActorUID)
				plan, err := NewChildSpaceLifecycleAuthority().PrepareSpaceLegacyLineageEnrollmentInTransaction(ctx, tx, req)
				if mode == "root_system" {
					require.Error(t, err)
				} else {
					require.ErrorIs(t, err, facade.ErrForbidden)
				}
				require.Nil(t, plan)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
}
