package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

// Faults occur AFTER the selected real write succeeds in the supplied native
// transaction, so rollback must discard that write and all earlier writes.
type historyR5WriteFaultTx struct {
	dal.ReadwriteTransaction
	calls, failAt int
	hit           bool
	failure       error
	keys          map[string]*dalrecord.Key
}

func (f *historyR5WriteFaultTx) after(err error, keys ...*dalrecord.Key) error {
	if err != nil {
		return err
	}
	for _, key := range keys {
		f.keys[key.String()] = key
	}
	f.calls++
	if f.calls == f.failAt {
		f.hit = true
		return f.failure
	}
	return nil
}
func (f *historyR5WriteFaultTx) Insert(ctx context.Context, r dalrecord.Record, opts ...dal.InsertOption) error {
	return f.after(f.ReadwriteTransaction.Insert(ctx, r, opts...), r.Key())
}
func (f *historyR5WriteFaultTx) Set(ctx context.Context, r dalrecord.Record) error {
	return f.after(f.ReadwriteTransaction.Set(ctx, r), r.Key())
}
func (f *historyR5WriteFaultTx) Update(ctx context.Context, key *dalrecord.Key, changes []update.Update, opts ...dal.Precondition) error {
	return f.after(f.ReadwriteTransaction.Update(ctx, key, changes, opts...), key)
}
func (f *historyR5WriteFaultTx) Delete(ctx context.Context, key *dalrecord.Key) error {
	return f.after(f.ReadwriteTransaction.Delete(ctx, key), key)
}
func (f *historyR5WriteFaultTx) InsertMulti(ctx context.Context, records []dalrecord.Record, opts ...dal.InsertOption) error {
	keys := make([]*dalrecord.Key, len(records))
	for i, r := range records {
		keys[i] = r.Key()
	}
	return f.after(f.ReadwriteTransaction.InsertMulti(ctx, records, opts...), keys...)
}
func (f *historyR5WriteFaultTx) SetMulti(ctx context.Context, records []dalrecord.Record) error {
	keys := make([]*dalrecord.Key, len(records))
	for i, r := range records {
		keys[i] = r.Key()
	}
	return f.after(f.ReadwriteTransaction.SetMulti(ctx, records), keys...)
}
func (f *historyR5WriteFaultTx) DeleteMulti(ctx context.Context, keys []*dalrecord.Key) error {
	return f.after(f.ReadwriteTransaction.DeleteMulti(ctx, keys), keys...)
}

func TestHistoryR5NativeWriteFailuresRollbackEveryTouchedRecord(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5writes")
	old := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	now := old.Add(20 * 24 * time.Hour)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", old, c.PrivateMembershipSubjectMember, []string{"member"})
	for _, uid := range []string{"bob", "charlie", "dave"} {
		h.admitMemberAtomically(uid, "c_"+uid, "m_"+uid, "b_"+uid, now, c.PrivateMembershipSubjectMember, []string{"member"})
	}
	seedPrivateUser(t, db, "eve")
	res := h.registerContribution("old_shared", c.HistoryResourceKindCheckIn, "alice", old.Add(time.Hour), c.HistoryVisibilityShared, "preserved source", nil)
	h.seedDerivedCopy("published_copy", res.ResourceID, "alice", "bob", "preserved derived bytes")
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
	svc := *h.svc
	// The existing per-service ID port makes the valid command's native keys
	// stable across deliberately aborted attempts, without a process-global seam.
	svc.newID = func() (string, error) { return "r5_generated", nil }
	commands := map[string]func(context.Context, dal.ReadwriteTransaction) error{
		"admit": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "eve", ContactID: "c_eve", AdmissionID: "admission_eve", MembershipGeneration: "m_eve", BindingGeneration: "b_eve", AdmittedAt: now})
			return err
		},
		"depart": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.EndHistoryAdmission(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContactID: "c_bob", DepartedAt: now.Add(time.Hour)})
			return err
		},
		"request": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.RequestHistoryAccess(ctx, tx, c.RequestHistoryAccessRequest{SpaceID: h.spaceID, RequestID: "request_dave", ViewerUID: "dave", ContributorUID: "alice", Now: now})
			return err
		},
		"resolve": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.ResolveHistoryRequest(ctx, tx, c.ResolveHistoryRequestInput{SpaceID: h.spaceID, RequestID: "request_charlie", ActorUID: "alice", Action: c.HistoryRequestActionGrant, Now: now})
			return err
		},
		"revoke": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.RevokeHistoryGrant(ctx, tx, c.RevokeHistoryGrantRequest{SpaceID: h.spaceID, ActorUID: "alice", GrantID: grant.Grant.GrantID, Now: now})
			return err
		},
		"visibility": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.SetItemVisibility(ctx, tx, c.SetHistoryVisibilityRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", TargetVisibility: c.HistoryVisibilityPrivate, Now: now})
			return err
		},
		"delete": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", Now: now})
			return err
		},
		"erase": func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			_, err := svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now})
			return err
		},
	}
	readRaw := func(t *testing.T, key *dalrecord.Key) map[string]any {
		t.Helper()
		data := make(map[string]any)
		err := db.Get(context.Background(), dalrecord.NewRecordWithData(key, &data))
		if dalrecord.IsNotFound(err) {
			return nil
		}
		require.NoError(t, err)
		return data
	}
	abort, failure := errors.New("r5 baseline intentionally rolls back"), errors.New("r5 post-write transaction fault")
	for name, call := range commands {
		t.Run(name, func(t *testing.T) {
			keys := make(map[string]*dalrecord.Key)
			writes := 0
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				tracked := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: keys}
				require.NoError(t, call(ctx, tracked))
				writes = tracked.calls
				return abort
			})
			require.ErrorIs(t, err, abort)
			require.Positive(t, writes)
			before := make(map[string]map[string]any, len(keys))
			for id, key := range keys {
				before[id] = readRaw(t, key)
			}
			for at := 1; at <= writes; at++ {
				t.Run(fmt.Sprintf("after_write%d", at), func(t *testing.T) {
					touched := make(map[string]*dalrecord.Key)
					err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						fault := &historyR5WriteFaultTx{ReadwriteTransaction: tx, keys: touched, failAt: at, failure: failure}
						err := call(ctx, fault)
						require.True(t, fault.hit)
						return err
					})
					require.ErrorIs(t, err, failure)
					for id := range touched {
						require.Contains(t, before, id, "the command's recorded native keys must be stable")
					}
					for id, key := range keys {
						require.Equal(t, before[id], readRaw(t, key), "partial native state after %s write%d: %s", name, at, id)
					}
				})
			}
		})
	}
	// Check meaningful public authority, not merely internal write counts: no
	// failed departure/revocation/delete/erasure may have hidden the valid grant.
	out, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "bob", ResourceID: res.ResourceID, Now: now})
	require.NoError(t, err)
	require.Len(t, out.Items, 1)
	require.Equal(t, res.ResourceID, out.Items[0].ResourceID)
	pending, err := h.testReadHistoryRequests(context.Background(), db, c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "charlie", Role: c.HistoryRequestRoleViewer, Now: now})
	require.NoError(t, err)
	require.Len(t, pending.Requests, 1)
	require.Equal(t, c.HistoryRequestOpen, pending.Requests[0].Status)
	// Finally commit one genuine successful operation after every injected abort.
	require.NoError(t, runOrderedRW(t, db, commands["admit"]))
	joined, err := h.testReadHistory(context.Background(), db, c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "eve", Now: now})
	require.NoError(t, err)
	require.Equal(t, h.lineageID, joined.LineageID)
}
