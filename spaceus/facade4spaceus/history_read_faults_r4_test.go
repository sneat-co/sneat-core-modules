package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

// This transaction-local fault wrapper delegates all successful reads to the
// actual native transaction. It never replaces a global DB or invents authority.
type historyR4ReadFaultTx struct {
	dal.ReadwriteTransaction
	calls, failAt int
	hit           bool
	failure       error
}

func (f *historyR4ReadFaultTx) next() error {
	f.calls++
	if f.calls == f.failAt {
		f.hit = true
		return f.failure
	}
	return nil
}
func (f *historyR4ReadFaultTx) Get(ctx context.Context, r dalrecord.Record) error {
	if err := f.next(); err != nil {
		return err
	}
	return f.ReadwriteTransaction.Get(ctx, r)
}
func (f *historyR4ReadFaultTx) GetMulti(ctx context.Context, r []dalrecord.Record) error {
	if err := f.next(); err != nil {
		return err
	}
	return f.ReadwriteTransaction.GetMulti(ctx, r)
}
func (f *historyR4ReadFaultTx) Exists(ctx context.Context, key *dalrecord.Key) (bool, error) {
	if err := f.next(); err != nil {
		return false, err
	}
	return f.ReadwriteTransaction.Exists(ctx, key)
}
func (f *historyR4ReadFaultTx) ExecuteQueryToRecordsReader(ctx context.Context, query dal.Query) (dal.RecordsReader, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return f.ReadwriteTransaction.ExecuteQueryToRecordsReader(ctx, query)
}

func TestHistoryR4NativeReadFailuresAbortBeforeAnyWrite(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4readfaults")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, uid := range []string{"bob", "charlie", "dave"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	seedPrivateUser(t, db, "eve")
	res := h.registerContribution("r4_old_shared", c.HistoryResourceKindCheckIn, "alice", old.Add(time.Hour), c.HistoryVisibilityShared, "surviving history", nil)
	for _, uid := range []string{"bob", "charlie"} {
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request_" + uid, ViewerUID: uid, ContributorUID: "alice", Now: now})
			return err
		}))
	}
	var grant c.ResolveHistoryRequestResult
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		grant, err = h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request_bob", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
		return err
	}))
	require.NotNil(t, grant.Grant)
	commands := map[string]func(context.Context, dal.ReadwriteTransaction) error{
		"admit": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "eve", ContactID: "c_eve", MembershipGeneration: "m_eve", BindingGeneration: "b_eve", AdmittedAt: now})
			return err
		},
		"depart": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.EndHistoryAdmission(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContactID: "c_bob", DepartedAt: now.Add(time.Hour)})
			return err
		},
		"request": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request_dave", ViewerUID: "dave", ContributorUID: "alice", Now: now})
			return err
		},
		"resolve": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request_charlie", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
			return err
		},
		"revoke": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.RevokeHistoryGrant(ctx, tx, c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, ActorUID: "alice", GrantID: grant.Grant.GrantID, Now: now})
			return err
		},
		"history": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.ReadHistory(ctx, tx, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
			return err
		},
		"pending_requests": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.ReadHistoryRequests(ctx, tx, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor, Now: now})
			return err
		},
		"publication": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.AuthorizeHistoryPublication(ctx, tx, c.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"bob"}, Resources: []c.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}}, Now: now})
			return err
		},
		"delete": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", Now: now})
			return err
		},
		"erase": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := h.svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now})
			return err
		},
	}
	abort := errors.New("r4 baseline intentionally rolls back")
	failure := errors.New("r4 injected native read failure")
	for name, call := range commands {
		t.Run(name, func(t *testing.T) {
			// First prove this exact public command is valid against the native
			// records, then abort its transaction so every fault sees the same state.
			readCount := 0
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				counted := &historyR4ReadFaultTx{ReadwriteTransaction: tx}
				require.NoError(t, call(ctx, counted))
				readCount = counted.calls
				return abort
			})
			require.ErrorIs(t, err, abort)
			require.Positive(t, readCount)
			for at := 1; at <= readCount; at++ {
				t.Run(fmt.Sprintf("read%d", at), func(t *testing.T) {
					require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						fault := &historyR4ReadFaultTx{ReadwriteTransaction: tx, failAt: at, failure: failure}
						err := call(ctx, fault)
						require.True(t, fault.hit, "the selected native read must actually execute")
						require.Error(t, err, "a real transport failure must not be treated as absence or valid authority")
						require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite, "failed reads must abort the prepare phase before authority/content writes")
						return nil
					}))
				})
			}
		})
	}
	// The many rejected/rolled-back operations leave the valid grant and pending
	// request intact, and no partial departure/admission or cleanup can hide them.
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	require.Equal(t, res.ResourceID, out.Items[0].ResourceID)
	requests, err := h.testReadHistoryRequests(context.Background(), db, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "charlie", Role: c.HistoryRequestRoleViewer, Now: now})
	require.NoError(t, err)
	require.Len(t, requests.Requests, 1)
	require.Equal(t, c.HistoryRequestOpen, requests.Requests[0].Status)
}
