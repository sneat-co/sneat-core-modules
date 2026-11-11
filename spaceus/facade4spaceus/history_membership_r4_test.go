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
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

type historyR4ContactReader struct {
	c.PrivateContactContinuityReader
	change func(*c.PrivateContactGenerationSnapshot)
	err    error
}

func (r historyR4ContactReader) ReadContactContinuityInSession(ctx context.Context, tx dal.ReadTransaction, space coretypes.SpaceID, actor, contact string) (c.PrivateContactGenerationSnapshot, error) {
	if r.err != nil {
		return c.PrivateContactGenerationSnapshot{}, r.err
	}
	out, err := r.PrivateContactContinuityReader.ReadContactContinuityInSession(ctx, tx, space, actor, contact)
	if err == nil && r.change != nil {
		r.change(&out)
	}
	return out, err
}

type historyR4ReciprocalReader struct {
	c.PrivateMembershipReciprocalReader
	change func(*c.PrivateMembershipReciprocalSnapshot)
	err    error
}

func (r historyR4ReciprocalReader) ReadReciprocalMembershipInSession(ctx context.Context, tx dal.ReadTransaction, space coretypes.SpaceID, actor string) (c.PrivateMembershipReciprocalSnapshot, error) {
	if r.err != nil {
		return c.PrivateMembershipReciprocalSnapshot{}, r.err
	}
	out, err := r.PrivateMembershipReciprocalReader.ReadReciprocalMembershipInSession(ctx, tx, space, actor)
	if err == nil && r.change != nil {
		r.change(&out)
	}
	return out, err
}

func TestHistoryR4NativeMembershipCrossChecksParticipantIdentity(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4continuity")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	admission := h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	good := c.PrivateMembershipProofRequest{SpaceID: h.spaceID, ActorUID: "alice", ContactID: "c_alice", RequireLineage: true}
	base := h.membershipAuth.(*PrivateMembershipProofAuthority)
	verify := func(t *testing.T, auth *PrivateMembershipProofAuthority, req c.PrivateMembershipProofRequest, want error) {
		t.Helper()
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			proof, err := auth.VerifyPrivateMembershipInSession(ctx, tx, req)
			require.ErrorIs(t, err, want)
			require.False(t, proof.IsVerifiedByCore())
			require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
			return nil
		}))
	}
	for _, tc := range []struct {
		name   string
		change func(*c.PrivateMembershipProofRequest)
		want   error
	}{
		{"wrong_gate", func(v *c.PrivateMembershipProofRequest) { v.ExpectedGate = "other.gate" }, c.ErrMismatchedGate},
		{"wrong_parent", func(v *c.PrivateMembershipProofRequest) { v.ExpectedParentSpaceID = "another_parent" }, c.ErrMismatchedParent},
		{"wrong_lineage", func(v *c.PrivateMembershipProofRequest) { v.ExpectedLineageID = "0123456789abcdef0123456789abcdef" }, c.ErrSpaceLineageMismatch},
		{"wrong_contact", func(v *c.PrivateMembershipProofRequest) { v.ContactID = "other_contact" }, c.ErrPrivateMembershipAmbiguous},
		{"wrong_binding", func(v *c.PrivateMembershipProofRequest) { v.ExpectedBindingGeneration = "stale" }, c.ErrPrivateMembershipStaleGeneration},
		{"wrong_event", func(v *c.PrivateMembershipProofRequest) { v.ExpectedAuthorityEventID = "stale" }, c.ErrPrivateMembershipStaleGeneration},
		{"missing_required_role", func(v *c.PrivateMembershipProofRequest) { v.RequiredRole = "mentor" }, c.ErrPrivateMembershipForbidden},
		{"undeclared_role_only", func(v *c.PrivateMembershipProofRequest) {
			v.SubjectKind = c.PrivateMembershipSubjectRoleHolder
			v.RequiredRole = "undeclared"
		}, c.ErrPrivateMembershipForbidden},
		{"member_as_role_only", func(v *c.PrivateMembershipProofRequest) {
			v.SubjectKind = c.PrivateMembershipSubjectRoleHolder
			v.RequiredRole = "mentor"
		}, c.ErrPrivateMembershipAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) { req := good; tc.change(&req); verify(t, base, req, tc.want) })
	}
	otherContinuity := "0123456789abcdef0123456789abcdef"
	require.NotEqual(t, otherContinuity, admission.ViewerAccountContinuityID)
	for _, tc := range []struct {
		name   string
		change func(*c.PrivateMembershipReciprocalSnapshot)
		want   error
	}{
		{"invalid_snapshot", func(v *c.PrivateMembershipReciprocalSnapshot) { v.Active = false }, c.ErrPrivateMembershipForbidden},
		{"space", func(v *c.PrivateMembershipReciprocalSnapshot) { v.SpaceID = "other_space" }, c.ErrPrivateMembershipAmbiguous},
		{"actor", func(v *c.PrivateMembershipReciprocalSnapshot) { v.ActorUID = "bob" }, c.ErrPrivateMembershipAmbiguous},
		{"subject", func(v *c.PrivateMembershipReciprocalSnapshot) { v.SubjectKind = c.PrivateMembershipSubjectRoleHolder }, c.ErrPrivateMembershipAmbiguous},
		{"account", func(v *c.PrivateMembershipReciprocalSnapshot) { v.AccountContinuityID = otherContinuity }, c.ErrPrivateMembershipForbidden},
		{"parent", func(v *c.PrivateMembershipReciprocalSnapshot) { v.ParentSpaceID = "other_parent" }, c.ErrPrivateMembershipAmbiguous},
		{"roles", func(v *c.PrivateMembershipReciprocalSnapshot) { v.Roles = []string{"member", "mentor"} }, c.ErrPrivateMembershipStaleGeneration},
		{"event", func(v *c.PrivateMembershipReciprocalSnapshot) { v.AuthorityEventID = "other_event" }, c.ErrPrivateMembershipStaleGeneration},
	} {
		t.Run("reciprocal_"+tc.name, func(t *testing.T) {
			auth := *base
			auth.cfg.ReciprocalReader = historyR4ReciprocalReader{PrivateMembershipReciprocalReader: h.membershipStore, change: tc.change}
			verify(t, &auth, good, tc.want)
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*c.PrivateContactGenerationSnapshot)
		want   error
	}{
		{"invalid_snapshot", func(v *c.PrivateContactGenerationSnapshot) { v.Status = dbmodels.StatusArchived }, c.ErrPrivateMembershipForbidden},
		{"space", func(v *c.PrivateContactGenerationSnapshot) { v.SpaceID = "other_space" }, c.ErrPrivateMembershipAmbiguous},
		{"actor", func(v *c.PrivateContactGenerationSnapshot) { v.ActorUID = "bob" }, c.ErrPrivateMembershipAmbiguous},
		{"account", func(v *c.PrivateContactGenerationSnapshot) { v.AccountContinuityID = otherContinuity }, c.ErrPrivateMembershipForbidden},
		{"contact", func(v *c.PrivateContactGenerationSnapshot) { v.ContactID = "other_contact" }, c.ErrPrivateMembershipAmbiguous},
		{"roles", func(v *c.PrivateContactGenerationSnapshot) { v.Roles = []string{"mentor"} }, c.ErrPrivateMembershipStaleGeneration},
		{"binding", func(v *c.PrivateContactGenerationSnapshot) { v.BindingGeneration = "rotated" }, c.ErrPrivateMembershipStaleGeneration},
		{"no_event", func(v *c.PrivateContactGenerationSnapshot) { v.AuthorityEventID = "" }, c.ErrPrivateMembershipStaleGeneration},
	} {
		t.Run("contact_"+tc.name, func(t *testing.T) {
			auth := *base
			auth.cfg.ContactContinuityReader = historyR4ContactReader{PrivateContactContinuityReader: h.membershipStore, change: tc.change}
			verify(t, &auth, good, tc.want)
		})
	}
	for _, failure := range []error{errors.New("r4 participant transport unavailable"), dalrecord.ErrRecordNotFound, c.ErrPrivateMembershipMerged} {
		want := c.ErrPrivateMembershipUnavailable
		if dalrecord.IsNotFound(failure) {
			want = c.ErrPrivateMembershipForbidden
		}
		if errors.Is(failure, c.ErrPrivateMembershipMerged) {
			want = failure
		}
		for _, contact := range []bool{false, true} {
			auth := *base
			if contact {
				auth.cfg.ContactContinuityReader = historyR4ContactReader{PrivateContactContinuityReader: h.membershipStore, err: failure}
			} else {
				auth.cfg.ReciprocalReader = historyR4ReciprocalReader{PrivateMembershipReciprocalReader: h.membershipStore, err: failure}
			}
			verify(t, &auth, good, want)
		}
	}
	// Read failures are injected at actual owner-bound records, rather than by
	// manufacturing an already verified private proof.
	for _, key := range []string{dbo4userus.NewUserEntry("alice").Key.String(), dbo4spaceus.NewSpaceEntry(h.spaceID).Key.String(), dbo4spaceus.NewSpaceModuleItemKey(h.spaceID, "contactus", "contacts", "c_alice").String()} {
		failure := errors.New("r4 native record unavailable")
		require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			proof, err := base.VerifyPrivateMembershipInSession(ctx, historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: key, mode: "get_error", err: failure}, good)
			require.ErrorIs(t, err, c.ErrPrivateMembershipUnavailable)
			require.False(t, proof.IsVerifiedByCore())
			return nil
		}))
	}
	// Ordinary native authority remains valid after every rejected contradiction.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := base.VerifyPrivateMembershipInSession(ctx, tx, good)
		if err != nil {
			return err
		}
		require.Equal(t, h.spaceID, proof.SpaceID())
		require.Equal(t, h.parentID, proof.ParentSpaceID())
		require.Equal(t, h.gate, proof.InviteGate())
		require.Equal(t, dbmodels.StatusActive, proof.SpaceStatus())
		require.Equal(t, "alice", proof.ActorUID())
		require.Equal(t, "c_alice", proof.ContactID())
		require.Equal(t, c.PrivateMembershipSubjectMember, proof.SubjectKind())
		require.Equal(t, "ma", proof.MembershipGeneration())
		require.Equal(t, "ba", proof.BindingGeneration())
		require.Equal(t, []string{"member"}, proof.Roles())
		_, err = proof.MarshalJSON()
		require.NoError(t, err)
		_, err = coreProofMinter.SealPrivateMembershipProof(c.PrivateMembershipProofClaims{})
		require.ErrorContains(t, err, "spaceID")
		return nil
	}))
}
