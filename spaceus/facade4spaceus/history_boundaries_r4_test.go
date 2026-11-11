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
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR4NativeWriteAndReadEntrypointsRequireTransaction(t *testing.T) {
	svc, err := NewNativeHistoryService(NativeHistoryServiceConfig{})
	require.NoError(t, err)
	// These are public entrypoints; a missing transaction must not become a
	// global DB lookup or an unbound publication/admission capability.
	for name, call := range map[string]func() error{
		"register": func() error {
			_, e := svc.RegisterHistoryResource(context.Background(), nil, c.RegisterHistoryResourceRequest{SpaceID: "group_1"})
			return e
		},
		"begin": func() error {
			_, e := svc.BeginHistoryAdmission(context.Background(), nil, c.BeginHistoryAdmissionRequest{SpaceID: "group_1"})
			return e
		},
		"end": func() error {
			_, e := svc.EndHistoryAdmission(context.Background(), nil, c.EndHistoryAdmissionRequest{SpaceID: "group_1"})
			return e
		},
		"visibility": func() error {
			_, e := svc.SetItemVisibility(context.Background(), nil, c.SetHistoryVisibilityRequest{SpaceID: "group_1"})
			return e
		},
		"request": func() error {
			_, e := svc.RequestHistoryAccess(context.Background(), nil, c.RequestHistoryAccessRequest{SpaceID: "group_1"})
			return e
		},
		"resolve": func() error {
			_, e := svc.ResolveHistoryRequest(context.Background(), nil, c.ResolveHistoryRequestInput{SpaceID: "group_1"})
			return e
		},
		"revoke": func() error {
			_, e := svc.RevokeHistoryGrant(context.Background(), nil, c.RevokeHistoryGrantRequest{SpaceID: "group_1"})
			return e
		},
		"read": func() error {
			out, e := svc.ReadHistory(context.Background(), nil, c.ReadHistoryRequest{SpaceID: "group_1"})
			require.Empty(t, out)
			return e
		},
		"read_requests": func() error {
			out, e := svc.ReadHistoryRequests(context.Background(), nil, c.ReadHistoryRequestsQuery{SpaceID: "group_1"})
			require.Empty(t, out)
			return e
		},
		"publication": func() error {
			proof, e := svc.AuthorizeHistoryPublication(context.Background(), nil, c.AuthorizeHistoryPublicationRequest{SpaceID: "group_1"})
			require.False(t, proof.IsVerifiedByCore())
			return e
		},
		"delete": func() error {
			out, e := svc.DeleteHistoryResource(context.Background(), nil, c.DeleteHistoryResourceRequest{SpaceID: "group_1"})
			require.False(t, out.Tombstoned)
			return e
		},
		"erase": func() error {
			out, e := svc.EraseHistoryContributor(context.Background(), nil, c.EraseHistoryContributorRequest{SpaceID: "group_1"})
			require.False(t, out.Complete)
			return e
		},
	} {
		t.Run(name, func(t *testing.T) { require.ErrorIs(t, call(), c.ErrHistoryUnauthorized) })
	}
}

func TestHistoryR4MalformedPublicCommandsHaveNoWrites(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4commands")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("r4_owned", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityPrivate, "private original", nil)
	type command func(context.Context, dal.ReadwriteTransaction) error
	commands := map[string]command{
		"register_bad_id": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "bad/id"})
			return e
		},
		"register_bad_kind": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "other", Kind: "unregistered"})
			return e
		},
		"register_bad_visibility": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "other", Kind: res.Kind, InitialVisibility: "unknown"})
			return e
		},
		"register_no_source": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RegisterHistoryResource(ctx, tx, c.RegisterHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "other", Kind: res.Kind})
			return e
		},
		"begin_no_viewer": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID})
			return e
		},
		"begin_no_contact": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
			return e
		},
		"begin_no_generation": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice"})
			return e
		},
		"begin_no_time": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice", MembershipGeneration: "m2", BindingGeneration: "b2"})
			return e
		},
		"begin_bad_admission": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice", ContactID: "c_alice", MembershipGeneration: "m2", BindingGeneration: "b2", AdmittedAt: now, AdmissionID: "bad/id"})
			return e
		},
		"end_no_viewer": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.EndHistoryAdmission(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID})
			return e
		},
		"end_no_time": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.EndHistoryAdmission(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
			return e
		},
		"visibility_bad_id": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: "bad/id"})
			return e
		},
		"visibility_no_actor": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID})
			return e
		},
		"visibility_bad_value": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: "unknown"})
			return e
		},
		"request_no_viewer": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID})
			return e
		},
		"request_no_contributor": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, ViewerUID: "alice"})
			return e
		},
		"resolve_bad_id": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "bad/id"})
			return e
		},
		"resolve_no_actor": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "r1"})
			return e
		},
		"resolve_bad_action": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "r1", ActorUID: "alice", Action: "unknown"})
			return e
		},
		"delete_bad_id": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: "bad/id"})
			return e
		},
		"delete_no_actor": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID})
			return e
		},
		"delete_bad_limit": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", CleanupBatchLimit: -1})
			return e
		},
		"erase_bad_id": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "bad/id"})
			return e
		},
		"erase_no_actor": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice"})
			return e
		},
		"erase_bad_limit": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, e := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", BatchLimit: c.MaxHistoryCleanupBatchLimit + 1})
			return e
		},
	}
	for name, call := range commands {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				want := facade.ErrBadRequest
				if name == "visibility_no_actor" || name == "resolve_no_actor" || name == "delete_no_actor" || name == "erase_no_actor" {
					want = c.ErrHistoryUnauthorized
				}
				require.ErrorIs(t, call(ctx, tx), want)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	var stored dbo4spaceus.HistoryResourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID), &stored)))
	require.Equal(t, res, stored.ToContract())
}

type historyR4VisibilityParticipant struct {
	c.HistorySourceParticipant
	mode string
	err  error
}

func (p historyR4VisibilityParticipant) PrepareVisibilityChangeInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, space coretypes.SpaceID, lineage string, resource c.HistoryResource, target c.HistoryVisibility) (c.PreparedHistoryContentMutation, error) {
	if p.mode == "prepare_error" {
		return nil, p.err
	}
	plan, err := p.HistorySourceParticipant.PrepareVisibilityChangeInTransaction(ctx, tx, space, lineage, resource, target)
	if err != nil {
		return nil, err
	}
	if p.mode == "nil_plan" {
		return nil, nil
	}
	return historyR4VisibilityPlan{PreparedHistoryContentMutation: plan, mode: p.mode, err: p.err}, nil
}

type historyR4VisibilityPlan struct {
	c.PreparedHistoryContentMutation
	mode string
	err  error
}

func (p historyR4VisibilityPlan) RemainingCopies() int {
	if p.mode == "remaining" {
		return 1
	}
	return p.PreparedHistoryContentMutation.RemainingCopies()
}
func (p historyR4VisibilityPlan) UpdatedSourceVersion() string {
	if p.mode == "no_version" {
		return ""
	}
	return p.PreparedHistoryContentMutation.UpdatedSourceVersion()
}
func (p historyR4VisibilityPlan) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if err := p.PreparedHistoryContentMutation.Apply(ctx, tx); err != nil {
		return err
	}
	if p.mode == "apply_error" {
		return p.err
	}
	return nil
}

// Fail a real native transaction at its authority read/write boundary; no
// process-global DAL replacement and no fake successful persistence.
type historyR4ResourceFaultTx struct {
	dal.ReadwriteTransaction
	key  string
	mode string
	err  error
}

func (f historyR4ResourceFaultTx) Get(ctx context.Context, r dalrecord.Record) error {
	if f.mode == "get_error" && r.Key().String() == f.key {
		return f.err
	}
	return f.ReadwriteTransaction.Get(ctx, r)
}
func (f historyR4ResourceFaultTx) Set(ctx context.Context, r dalrecord.Record) error {
	if f.mode == "set_error" && r.Key().String() == f.key {
		return f.err
	}
	return f.ReadwriteTransaction.Set(ctx, r)
}

func TestHistoryR4VisibilityParticipantFailuresRollbackAuthorityAndContent(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4visibility")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("r4_private", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityPrivate, "must survive failed mutation", nil)
	key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
	var beforeSource dalTestHistorySourceDbo
	require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &beforeSource)))
	failure := errors.New("r4 owned source/authority fault")
	for _, mode := range []string{"prepare_error", "nil_plan", "remaining", "no_version", "apply_error", "get_error", "set_error"} {
		t.Run(mode, func(t *testing.T) {
			svc := *h.svc
			svc.sourceParticipant = historyR4VisibilityParticipant{HistorySourceParticipant: h.sourceStore, mode: mode, err: failure}
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				_, e := svc.SetItemVisibility(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key.String(), mode: mode, err: failure}, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityShared, ExpectedAuthorityVersion: res.AuthorityVersion, ExpectedSourceVersion: res.SourceVersion})
				return e
			})
			if mode == "nil_plan" || mode == "remaining" || mode == "no_version" {
				require.ErrorIs(t, err, c.ErrHistoryErasureIncomplete)
			} else {
				require.ErrorIs(t, err, failure)
			}
			var after dbo4spaceus.HistoryResourceDbo
			require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(key, &after)))
			require.Equal(t, res, after.ToContract())
			var afterSource dalTestHistorySourceDbo
			require.NoError(t, db.Get(context.Background(), dalrecord.NewRecordWithData(h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID), &afterSource)))
			require.Equal(t, beforeSource, afterSource)
		})
	}
	// A real successful command after all failures proves failures did not consume
	// versions or erase the valid permission/source binding.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		out, e := h.svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityShared, ExpectedAuthorityVersion: res.AuthorityVersion})
		if e == nil {
			require.Equal(t, res.AuthorityVersion+1, out.AuthorityVersion)
			require.Equal(t, c.HistoryVisibilityShared, out.Visibility)
		}
		return e
	}))
}
