package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/stretchr/testify/require"
)

type historyR5ParticipantFailure struct {
	c.PrivateMembershipMutationParticipant
	mode    string
	failure error
	applies *int
}

func (p historyR5ParticipantFailure) PrepareMembershipMutationInTransaction(ctx context.Context, tx dal.ReadwriteTransaction, req c.PrivateMembershipMutationRequest) (c.PreparedPrivateMembershipMutation, error) {
	plan, err := p.PrivateMembershipMutationParticipant.PrepareMembershipMutationInTransaction(ctx, tx, req)
	if err != nil {
		return nil, err
	}
	if p.mode == "nil_plan" {
		return nil, nil
	}
	return historyR5ParticipantPlan{PreparedPrivateMembershipMutation: plan, mode: p.mode, failure: p.failure, applies: p.applies}, nil
}

type historyR5ParticipantPlan struct {
	c.PreparedPrivateMembershipMutation
	mode    string
	failure error
	applies *int
}

func (p historyR5ParticipantPlan) VerifiedEvent() (c.VerifiedPrivateMembershipEvent, error) {
	if p.mode == "event_error" {
		return c.VerifiedPrivateMembershipEvent{}, p.failure
	}
	event, err := p.PreparedPrivateMembershipMutation.VerifiedEvent()
	if p.mode == "invalid_event" {
		event.Action = "invalid"
	}
	if p.mode == "mismatched_event" {
		event.AuthorityEventID = "different_authority_event"
	}
	return event, err
}
func (p historyR5ParticipantPlan) Apply(ctx context.Context, tx dal.ReadwriteTransaction) error {
	*p.applies++
	return p.PreparedPrivateMembershipMutation.Apply(ctx, tx)
}

func TestHistoryR5MembershipParticipantsMustVerifyBeforeCallbacks(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r5participants")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	seedPrivateUser(t, db, "eve")
	h.admitMemberAtomically("bob", "c_bob", "mb", "bb", now, c.PrivateMembershipSubjectMember, []string{"member"})
	failure := errors.New("r5 canonical participant event unavailable")
	for _, direction := range []string{"begin", "end"} {
		for _, side := range []string{"contact", "reciprocal"} {
			for _, mode := range []string{"nil_plan", "event_error", "invalid_event", "mismatched_event"} {
				t.Run(direction+"_"+side+"_"+mode, func(t *testing.T) {
					svc := *h.svc
					applies := 0
					wrapper := historyR5ParticipantFailure{PrivateMembershipMutationParticipant: h.membershipStore, mode: mode, failure: failure, applies: &applies}
					if side == "contact" {
						svc.contactMutationParticipant = wrapper
					} else {
						svc.reciprocalMutationParticipant = wrapper
					}
					err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
						var err error
						if direction == "begin" {
							_, err = svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "eve", ContactID: "c_eve", MembershipGeneration: "me", BindingGeneration: "be", AdmittedAt: now})
						} else {
							_, err = svc.EndHistoryAdmission(ctx, tx, c.EndHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "bob", ContactID: "c_bob", DepartedAt: now.Add(time.Hour)})
						}
						require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
						return err
					})
					want := c.ErrPrivateMembershipUnavailable
					if mode == "event_error" {
						want = failure
					}
					if mode == "mismatched_event" {
						want = c.ErrHistoryConflict
					}
					require.ErrorIs(t, err, want)
					require.Zero(t, applies)
				})
			}
		}
	}
	// All failures precede mutation callbacks, and the unchanged canonical
	// providers can still commit the ordinary membership transitions afterwards.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, err := h.svc.BeginHistoryAdmission(ctx, tx, c.BeginHistoryAdmissionRequest{SpaceID: h.spaceID, ViewerUID: "eve", ContactID: "c_eve", MembershipGeneration: "me", BindingGeneration: "be", AdmittedAt: now})
		return err
	}))
	h.departMemberAtomically("bob", "c_bob", now.Add(time.Hour))
}
