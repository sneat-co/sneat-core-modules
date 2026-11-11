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
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

// Faults are per-call around genuine prepared native source work. No global
// provider/DAL replacement and no successful fake persistence is introduced.
type historyR6CleanupPort struct {
	c.HistorySourceParticipant
	mode    string
	failure error
}

func (p historyR6CleanupPort) wrap(plan c.PreparedHistoryContentMutation, err error) (c.PreparedHistoryContentMutation, error) {
	if err != nil {
		return nil, err
	}
	if p.mode == "prepare_error" {
		return nil, p.failure
	}
	if p.mode == "nil_plan" {
		return nil, nil
	}
	return historyR6CleanupPlan{PreparedHistoryContentMutation: plan, mode: p.mode, failure: p.failure}, nil
}
func (p historyR6CleanupPort) PrepareDeleteResourceContentInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, space coretypes.SpaceID, lineage string, res c.HistoryResource, limit int) (c.PreparedHistoryContentMutation, error) {
	plan, err := p.HistorySourceParticipant.PrepareDeleteResourceContentInTransaction(ctx, tx, space, lineage, res, limit)
	return p.wrap(plan, err)
}
func (p historyR6CleanupPort) PrepareEraseContributorContentInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, space coretypes.SpaceID, lineage string, target c.HistoryContributorErasureTarget, limit int) (c.PreparedHistoryContentMutation, error) {
	plan, err := p.HistorySourceParticipant.PrepareEraseContributorContentInTransaction(ctx, tx, space, lineage, target, limit)
	return p.wrap(plan, err)
}
func (p historyR6CleanupPort) PrepareGrantInvalidationInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, space coretypes.SpaceID, lineage, contributor, viewer string) (c.PreparedHistoryContentMutation, error) {
	plan, err := p.HistorySourceParticipant.PrepareGrantInvalidationInTransaction(ctx, tx, space, lineage, contributor, viewer)
	return p.wrap(plan, err)
}

type historyR6CleanupPlan struct {
	c.PreparedHistoryContentMutation
	mode    string
	failure error
}

func (p historyR6CleanupPlan) RemainingCopies() int {
	if p.mode == "negative_remaining" {
		return -1
	}
	return p.PreparedHistoryContentMutation.RemainingCopies()
}
func (p historyR6CleanupPlan) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	if err := p.PreparedHistoryContentMutation.Apply(ctx, tx); err != nil {
		return err
	}
	if p.mode == "apply_error" {
		return p.failure
	}
	return nil
}

func TestHistoryR6CleanupPortFailuresNeverCommitTombstoneOrSourceDeletion(t *testing.T) {
	for _, op := range []string{"delete", "erase"} {
		for _, mode := range []string{"missing_port", "prepare_error", "nil_plan", "negative_remaining", "apply_error"} {
			t.Run(op+"_"+mode, func(t *testing.T) {
				db := newProtectedMemoryDB(t)
				h := newHistoryTestHarness(t, db, "r6cleanport")
				now := time.Now().UTC()
				h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
				res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "keep original bytes", nil)
				key := dbo4spaceus.NewHistorySubcollectionItemKey(h.spaceID, h.lineageID, dbo4spaceus.HistoryResourcesCollection, res.ResourceID)
				srcKey := h.sourceStore.sourceKey(h.spaceID, h.lineageID, res.ResourceID)
				var src dalTestHistorySourceDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(srcKey, &src)))
				failure := errors.New("r6 cleanup source work failed")
				svc := *h.svc
				if mode == "missing_port" {
					svc.sourceParticipant = nil
				} else {
					svc.sourceParticipant = historyR6CleanupPort{HistorySourceParticipant: h.sourceStore, mode: mode, failure: failure}
				}
				err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
					var err error
					if op == "delete" {
						out, e := svc.DeleteHistoryResource(ctx, tx, c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", Now: now})
						err = e
						require.Empty(t, out)
					} else {
						out, e := svc.EraseHistoryContributor(ctx, tx, c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now})
						err = e
						require.Empty(t, out)
					}
					if mode == "prepare_error" || mode == "apply_error" {
						require.ErrorIs(t, err, failure)
					} else {
						require.ErrorIs(t, err, c.ErrHistoryErasureIncomplete)
					}
					if mode != "apply_error" {
						require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
					}
					return err
				})
				require.Error(t, err)
				var after dbo4spaceus.HistoryResourceDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(key, &after)))
				require.Equal(t, res, after.ToContract())
				var srcAfter dalTestHistorySourceDbo
				require.NoError(t, db.Get(context.Background(), r.NewRecordWithData(srcKey, &srcAfter)))
				require.Equal(t, src, srcAfter)
			})
		}
	}
}

func TestHistoryR6DeleteAndEraseRequireExactOwnerVersionsAndTargetAdmission(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r6cleanfence")
	now := time.Now().UTC()
	adm := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("source", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityShared, "source bytes", nil)
	for _, name := range []string{"missing", "foreign_owner", "authority", "source_version", "erasure_incarnation", "erasure_admission_token", "erasure_other_admission", "system_gate", "system_generation", "system_target", "system_missing_target"} {
		t.Run(name, func(t *testing.T) {
			del := c.DeleteHistoryResourceRequest{SpaceID: h.spaceID, ResourceID: res.ResourceID, ActorUID: "alice", Now: now}
			erase := c.EraseHistoryContributorRequest{SpaceID: h.spaceID, ContributorUID: "alice", ActorUID: "alice", Now: now}
			want := c.ErrHistoryForbidden
			isErase := false
			switch name {
			case "missing":
				del.ResourceID = "missing"
				want = c.ErrHistoryNotFound
			case "foreign_owner":
				del.ActorUID = "bob"
			case "authority":
				del.ExpectedAuthorityVersion = res.AuthorityVersion + 1
				want = c.ErrHistoryConflict
			case "source_version":
				del.ExpectedSourceVersion = "stale"
				want = c.ErrHistoryConflict
			default:
				isErase = true
				switch name {
				case "erasure_incarnation":
					erase.TargetAccountContinuityID = "0123456789abcdef0123456789abcdef"
				case "erasure_admission_token":
					erase.TargetAdmissionID = "bad/id"
				case "erasure_other_admission":
					erase.TargetAdmissionID = "adm_bob_mb"
				default:
					erase.ActorUID = h.reservedSystemUID
					erase.SystemPrincipal = &c.VerifySystemPrincipalParams{SpaceID: h.parentID, Gate: h.gate, ExpectedUserID: h.reservedSystemUID, ContactID: h.systemContactID, RequiredRole: "nh-system", ExpectedMembershipGeneration: "mgen-boot-1", ExpectedBindingGeneration: "bgen-boot-1"}
					erase.TargetAccountContinuityID = adm.ViewerAccountContinuityID
					erase.TargetAdmissionID = adm.AdmissionID
					switch name {
					case "system_gate":
						erase.SystemPrincipal.Gate = "foreign"
					case "system_generation":
						erase.SystemPrincipal.ExpectedBindingGeneration = "rotated"
						want = c.ErrGenerationProofLost
					case "system_target":
						erase.TargetAccountContinuityID = ""
					case "system_missing_target":
						erase.TargetAdmissionID = "missing"
						want = r.ErrRecordNotFound
					}
				}
			}
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				var err error
				if isErase {
					out, e := h.svc.EraseHistoryContributor(ctx, tx, erase)
					require.Empty(t, out)
					err = e
				} else {
					out, e := h.svc.DeleteHistoryResource(ctx, tx, del)
					require.Empty(t, out)
					err = e
				}
				require.ErrorIs(t, err, want)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
}

func (p historyR6CleanupPlan) UpdatedResourceSourceVersions() map[string]string {
	result := map[string]string{}
	if updater, ok := p.PreparedHistoryContentMutation.(c.PreparedHistoryResourceVersionUpdates); ok {
		for id, version := range updater.UpdatedResourceSourceVersions() {
			result[id] = version
		}
	}
	if p.mode == "blank_version" {
		result["unproven_optional_version"] = " "
	}
	return result
}
