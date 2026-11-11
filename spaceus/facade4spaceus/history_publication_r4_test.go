package facade4spaceus

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/stretchr/testify/require"
)

func TestHistoryR4ReadAndPublicationRejectMalformedBindingsWithoutEffects(t *testing.T) {
	db := newProtectedMemoryDB(t)
	h := newHistoryTestHarness(t, db, "r4reads")
	now := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	h.admitMemberAtomically("alice", "c_alice", "ma", "ba", now, c.PrivateMembershipSubjectMember, []string{"member"})
	res := h.registerContribution("r4_read", c.HistoryResourceKindCheckIn, "alice", now, c.HistoryVisibilityPrivate, "private payload", nil)
	for _, tc := range []struct {
		name   string
		change func(*c.ReadHistoryRequest)
	}{
		{"no_space", func(v *c.ReadHistoryRequest) { v.SpaceID = "" }},
		{"bad_lineage", func(v *c.ReadHistoryRequest) { v.ExpectedLineageID = "bad" }},
		{"negative_page", func(v *c.ReadHistoryRequest) { v.PageSize = -1 }},
		{"large_page", func(v *c.ReadHistoryRequest) { v.PageSize = c.MaxHistoryPageSize + 1 }},
		{"unknown_kind", func(v *c.ReadHistoryRequest) { v.Kinds = []c.HistoryResourceKind{"unregistered"} }},
		{"bad_resource", func(v *c.ReadHistoryRequest) { v.ResourceID = "bad/id" }},
		{"bad_mode", func(v *c.ReadHistoryRequest) { v.Mode = "unknown" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := c.ReadHistoryRequest{SpaceID: h.spaceID, ViewerUID: "alice"}
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.ReadHistory(ctx, tx, req)
				require.ErrorIs(t, err, facade.ErrBadRequest)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	for _, tc := range []struct {
		name   string
		change func(*c.ReadHistoryRequestsQuery)
		want   error
	}{
		{"no_space", func(v *c.ReadHistoryRequestsQuery) { v.SpaceID = "" }, facade.ErrBadRequest},
		{"no_actor", func(v *c.ReadHistoryRequestsQuery) { v.ActorUID = "" }, c.ErrHistoryUnauthorized},
		{"bad_role", func(v *c.ReadHistoryRequestsQuery) { v.Role = "unknown" }, facade.ErrBadRequest},
		{"negative_page", func(v *c.ReadHistoryRequestsQuery) { v.PageSize = -1 }, facade.ErrBadRequest},
		{"large_page", func(v *c.ReadHistoryRequestsQuery) { v.PageSize = c.MaxHistoryPageSize + 1 }, facade.ErrBadRequest},
		{"wrong_lineage", func(v *c.ReadHistoryRequestsQuery) { v.ExpectedLineageID = "0123456789abcdef0123456789abcdef" }, c.ErrSpaceLineageMismatch},
	} {
		t.Run("requests_"+tc.name, func(t *testing.T) {
			req := c.ReadHistoryRequestsQuery{SpaceID: h.spaceID, ActorUID: "alice", Role: c.HistoryRequestRoleContributor}
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				out, err := h.svc.ReadHistoryRequests(ctx, tx, req)
				require.ErrorIs(t, err, tc.want)
				require.Empty(t, out)
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	good := c.AuthorizeHistoryPublicationRequest{SpaceID: h.spaceID, ExpectedLineageID: h.lineageID, ExpectedLifecycleEpoch: h.lifecycleEpoch, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, RecipientUIDs: []string{"alice"}, Resources: []c.HistoryPublicationResourceExpectation{{ResourceID: res.ResourceID, ExpectedSourceRef: res.SourceRef, ExpectedSourceVersion: res.SourceVersion, ExpectedStorageGen: "gen_1", ExpectedAuthorityVersion: res.AuthorityVersion}}}
	for _, tc := range []struct {
		name   string
		change func(*c.AuthorizeHistoryPublicationRequest)
		want   error
	}{
		{"bad_space", func(v *c.AuthorizeHistoryPublicationRequest) { v.SpaceID = "" }, facade.ErrBadRequest},
		{"no_lineage", func(v *c.AuthorizeHistoryPublicationRequest) { v.ExpectedLineageID = "" }, c.ErrSpaceLineageUnavailable},
		{"no_epoch", func(v *c.AuthorizeHistoryPublicationRequest) { v.ExpectedLifecycleEpoch = "" }, facade.ErrBadRequest},
		{"no_resources", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources = nil }, facade.ErrBadRequest},
		{"large_resources", func(v *c.AuthorizeHistoryPublicationRequest) {
			v.Resources = make([]c.HistoryPublicationResourceExpectation, c.MaxPublicationResourcesPerCheck+1)
		}, facade.ErrBadRequest},
		{"no_source", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources[0].ExpectedSourceRef = "" }, facade.ErrBadRequest},
		{"broad_with_recipients", func(v *c.AuthorizeHistoryPublicationRequest) { v.AudienceMode = c.HistoryPublicationAudienceBroadSpace }, facade.ErrBadRequest},
		{"empty_recipients", func(v *c.AuthorizeHistoryPublicationRequest) { v.RecipientUIDs = nil }, facade.ErrBadRequest},
		{"unknown_audience", func(v *c.AuthorizeHistoryPublicationRequest) { v.AudienceMode = "unknown" }, facade.ErrBadRequest},
		{"stale_epoch", func(v *c.AuthorizeHistoryPublicationRequest) {
			v.ExpectedLifecycleEpoch = "0123456789abcdef0123456789abcdef"
		}, c.ErrHistoryStaleAuthority},
		{"wrong_lineage", func(v *c.AuthorizeHistoryPublicationRequest) {
			v.ExpectedLineageID = "0123456789abcdef0123456789abcdef"
		}, c.ErrSpaceLineageMismatch},
		{"duplicate_resource", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources = append(v.Resources, v.Resources[0]) }, facade.ErrBadRequest},
		{"stale_authority", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources[0].ExpectedAuthorityVersion++ }, c.ErrHistoryStaleAuthority},
		{"stale_storage", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources[0].ExpectedStorageGen = "rotated" }, c.ErrHistoryStaleAuthority},
		{"missing_resource", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources[0].ResourceID = "missing" }, c.ErrHistoryNotFound},
		{"malformed_resource", func(v *c.AuthorizeHistoryPublicationRequest) { v.Resources[0].ResourceID = "bad/id" }, facade.ErrBadRequest},
	} {
		t.Run("publication_"+tc.name, func(t *testing.T) {
			req := good
			req.Resources = append([]c.HistoryPublicationResourceExpectation(nil), good.Resources...)
			tc.change(&req)
			require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				proof, err := h.svc.AuthorizeHistoryPublication(ctx, tx, req)
				require.ErrorIs(t, err, tc.want)
				require.False(t, proof.IsVerifiedByCore())
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return nil
			}))
		})
	}
	// A genuinely minted proof exposes only defensive claims, never its owning
	// transaction. Failed JSON loading clears that capability even on a copy.
	require.NoError(t, runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		proof, err := h.svc.AuthorizeHistoryPublication(ctx, tx, good)
		if err != nil {
			return err
		}
		require.NoError(t, proof.ValidateForTransaction(tx))
		require.ErrorIs(t, proof.ValidateForTransaction(nil), c.ErrHistoryStaleAuthority)
		var absentTx *historyR4ReadFaultTx
		require.ErrorIs(t, proof.ValidateForTransaction(absentTx), c.ErrHistoryStaleAuthority)
		require.ErrorIs(t, proof.ValidateForTransaction(historyR4ResourceFaultTx{ReadwriteTransaction: tx}), c.ErrHistoryStaleAuthority)
		require.NoError(t, proof.ValidateShape())
		require.Equal(t, good.SpaceID, proof.SpaceID())
		require.Equal(t, good.ExpectedLineageID, proof.LineageID())
		require.Equal(t, good.ExpectedLifecycleEpoch, proof.LifecycleEpoch())
		require.Equal(t, good.AudienceMode, proof.AudienceMode())
		require.NotEmpty(t, proof.AudienceDigest())
		require.Equal(t, []string{"alice"}, proof.RecipientUIDs())
		require.NotEmpty(t, proof.Resources())
		require.False(t, proof.IssuedAt().IsZero())
		claims := proof.Claims()
		require.Nil(t, claims.OwningTransaction)
		wire, err := proof.MarshalJSON()
		require.NoError(t, err)
		require.True(t, json.Valid(wire))
		copy := proof
		require.ErrorIs(t, copy.UnmarshalJSON(wire), c.ErrHistoryForbidden)
		require.False(t, copy.IsVerifiedByCore())
		require.True(t, proof.IsVerifiedByCore())
		_, err = coreProofMinter.SealHistoryPublicationProof(c.HistoryPublicationProofClaims{})
		require.ErrorIs(t, err, c.ErrHistoryStaleAuthority)
		_, err = coreProofMinter.SealHistoryPublicationProof(c.HistoryPublicationProofClaims{OwningTransaction: tx})
		require.ErrorContains(t, err, "spaceID")
		return nil
	}))
}
