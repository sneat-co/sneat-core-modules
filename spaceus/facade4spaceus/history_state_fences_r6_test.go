package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6NativeCommandsFenceLineageArchiveAndMissingAuthority(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6fences")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, uid := range []string{"bob", "charlie"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	h.admitMemberAtomically("eve", "c_eve", "me", "be", now, c.PrivateMembershipSubjectMember, []string{"member"})
	seedPrivateUser(t, db, "fresh")
	res := h.registerContribution("shared", c.HistoryResourceKindCheckIn, "alice", old, c.HistoryVisibilityShared, "original source", nil)
	for _, uid := range []string{"bob", "charlie"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "req_" + uid, ViewerUID: uid, ContributorUID: "alice", Now: now})
			return err
		}))
	}
	var grant c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		grant, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "req_charlie", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	type command struct {
		call     func(*NativeHistoryService, context.Context, dal.ReadwriteTransaction, string) error
		archived error
	}
	commands := map[string]command{
		"register": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, ResourceID: res.ResourceID, Kind: res.Kind, ActorUID: "alice", ContributorUID: "alice", SourceRef: res.SourceRef, SourceVersion: res.SourceVersion, CreatedAt: old})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"begin": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, ViewerUID: "fresh", ContactID: "c_fresh", MembershipGeneration: "mf", BindingGeneration: "bf", AdmittedAt: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"visibility": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"request": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, RequestID: "req_eve", ViewerUID: "eve", ContributorUID: "alice", Now: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"resolve": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, ExpectedLineageID: lineage, RequestID: "req_bob", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"revoke": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.RevokeHistoryGrant(ctx, tx, c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, GrantID: grant.Grant.GrantID, ActorUID: "alice", Now: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
		"requests": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.ReadHistoryRequests(ctx, tx, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ExpectedLineageID: lineage, ActorUID: "alice", Role: c.HistoryRequestRoleContributor, Now: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryForbidden},
		"delete": {func(s *NativeHistoryService, ctx context.Context, tx dal.ReadwriteTransaction, lineage string) error {
			out, err := s.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ExpectedLineageID: lineage, ResourceID: res.ResourceID, ActorUID: "alice", Now: now})
			if err != nil {
				require.Empty(t, out)
			}
			return err
		}, c.ErrHistoryInvalidState},
	}
	abort := errors.New("r6 valid command baseline rollback")
	for name, cmd := range commands {
		t.Run(name, func(t *testing.T) {
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				require.NoError(t, cmd.call(h.svc, ctx, tx, ""))
				return abort
			})
			require.ErrorIs(t, err, abort)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				require.ErrorIs(t, cmd.call(h.svc, ctx, tx, "0123456789abcdef0123456789abcdef"), c.ErrSpaceLineageMismatch)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
			if name != "begin" {
				svc := *h.svc
				svc.membershipAuthority = nil
				require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					require.ErrorIs(t, cmd.call(&svc, ctx, tx, ""), c.ErrPrivateMembershipUnavailable)
					require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
					return nil
				}))
			}
		})
	}
	sysCtx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), h.reservedSystemUID)
	principal := &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
	_, err := h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusArchived, SystemPrincipal: principal})
	require.NoError(t, err)
	for name, cmd := range commands {
		t.Run("archived_"+name, func(t *testing.T) {
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				require.ErrorIs(t, cmd.call(h.svc, ctx, tx, ""), cmd.archived)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	_, err = h.lifecycleAuth.TransitionChildSpaceStatus(sysCtx, c.ChildSpaceStatusTransitionRequest{SpaceID: h.spaceID, TargetStatus: dbmodels.StatusActive, SystemPrincipal: principal})
	require.NoError(t, err)
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
}
