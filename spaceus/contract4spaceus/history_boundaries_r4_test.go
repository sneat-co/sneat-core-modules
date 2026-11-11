package contract4spaceus_test

import (
	"testing"
	"time"

	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

const r4Continuity = "0123456789abcdef0123456789abcdef"

func TestHistoryR4MembershipClaimsRejectIncompleteAuthority(t *testing.T) {
	good := c.PrivateMembershipProofClaims{SpaceID: "group_1", ParentSpaceID: "company_1", InviteGate: "history", SpaceStatus: dbmodels.StatusActive,
		LifecycleEpoch: r4Continuity, LineageID: r4Continuity, ActorUID: "alice", AccountContinuityID: r4Continuity, ContactID: "contact_1",
		SubjectKind: c.PrivateMembershipSubjectMember, Roles: []string{"member"}, MembershipGeneration: "m1", BindingGeneration: "b1"}
	require.NoError(t, good.ValidateShape())
	for _, tc := range []struct {
		name, message string
		change        func(*c.PrivateMembershipProofClaims)
	}{
		{"space", "spaceID", func(v *c.PrivateMembershipProofClaims) { v.SpaceID = "" }},
		{"parent", "parentSpaceID", func(v *c.PrivateMembershipProofClaims) { v.ParentSpaceID = "bad/parent" }},
		{"gate", "inviteGate", func(v *c.PrivateMembershipProofClaims) { v.InviteGate = " " }},
		{"status", "spaceStatus", func(v *c.PrivateMembershipProofClaims) { v.SpaceStatus = dbmodels.StatusDeleted }},
		{"epoch", "lifecycleEpoch", func(v *c.PrivateMembershipProofClaims) { v.LifecycleEpoch = "bad" }},
		{"lineage", "lineageId", func(v *c.PrivateMembershipProofClaims) { v.LineageID = "bad" }},
		{"actor", "actorUID", func(v *c.PrivateMembershipProofClaims) { v.ActorUID = " " }},
		{"account", "accountContinuityId", func(v *c.PrivateMembershipProofClaims) { v.AccountContinuityID = "bad" }},
		{"contact", "contactID", func(v *c.PrivateMembershipProofClaims) { v.ContactID = " " }},
		{"subject", "subject kind", func(v *c.PrivateMembershipProofClaims) { v.SubjectKind = "unknown" }},
		{"roles", "role", func(v *c.PrivateMembershipProofClaims) { v.Roles = nil }},
		{"blank_role", "empty role", func(v *c.PrivateMembershipProofClaims) { v.Roles = []string{"member", " "} }},
		{"membership", "membershipGeneration", func(v *c.PrivateMembershipProofClaims) { v.MembershipGeneration = "" }},
		{"binding", "bindingGeneration", func(v *c.PrivateMembershipProofClaims) { v.BindingGeneration = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) { v := good; tc.change(&v); require.ErrorContains(t, v.ValidateShape(), tc.message) })
	}
	// Archived authority remains structurally valid for history reads; it must
	// not be confused with a live-write permission.
	good.SpaceStatus = dbmodels.StatusArchived
	good.ParentSpaceID, good.LineageID = "", ""
	require.NoError(t, good.ValidateShape())
}

func TestHistoryR4MembershipRequestAndParticipantBoundaries(t *testing.T) {
	good := c.PrivateMembershipProofRequest{SpaceID: "group_1", ActorUID: "alice"}
	require.NoError(t, good.Validate(), "omitted subject uses the ordinary member default")
	for _, tc := range []struct {
		message string
		change  func(*c.PrivateMembershipProofRequest)
	}{
		{"spaceID", func(v *c.PrivateMembershipProofRequest) { v.SpaceID = "" }},
		{"expectedParentSpaceID", func(v *c.PrivateMembershipProofRequest) { v.ExpectedParentSpaceID = "bad/parent" }},
		{"expectedLineageId", func(v *c.PrivateMembershipProofRequest) { v.ExpectedLineageID = "bad" }},
		{"actorUID", func(v *c.PrivateMembershipProofRequest) { v.ActorUID = " " }},
		{"subject kind", func(v *c.PrivateMembershipProofRequest) { v.SubjectKind = "unknown" }},
	} {
		t.Run(tc.message, func(t *testing.T) { v := good; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
	contact := c.PrivateContactGenerationSnapshot{SpaceID: "group_1", ContactID: "c1", ActorUID: "alice", AccountContinuityID: r4Continuity, Status: dbmodels.StatusActive, Roles: []string{"member"}, MembershipGeneration: "m1", BindingGeneration: "b1"}
	require.NoError(t, contact.Validate())
	for _, tc := range []struct {
		message string
		change  func(*c.PrivateContactGenerationSnapshot)
	}{
		{"spaceID", func(v *c.PrivateContactGenerationSnapshot) { v.SpaceID = "" }},
		{"contactID and actorUID", func(v *c.PrivateContactGenerationSnapshot) { v.ContactID = "" }},
		{"accountContinuityId", func(v *c.PrivateContactGenerationSnapshot) { v.AccountContinuityID = "bad" }},
		{"roles", func(v *c.PrivateContactGenerationSnapshot) { v.Roles = nil }},
		{"membershipGeneration", func(v *c.PrivateContactGenerationSnapshot) { v.BindingGeneration = "" }},
	} {
		t.Run("contact_"+tc.message, func(t *testing.T) { v := contact; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
	recip := c.PrivateMembershipReciprocalSnapshot{SpaceID: "group_1", ParentSpaceID: "company_1", ActorUID: "alice", ContactID: "c1", AccountContinuityID: r4Continuity, SubjectKind: c.PrivateMembershipSubjectMember, Active: true, Roles: []string{"member"}, MembershipGeneration: "m1", BindingGeneration: "b1"}
	require.NoError(t, recip.Validate())
	for _, tc := range []struct {
		message string
		change  func(*c.PrivateMembershipReciprocalSnapshot)
	}{
		{"spaceID", func(v *c.PrivateMembershipReciprocalSnapshot) { v.SpaceID = "" }},
		{"parentSpaceID", func(v *c.PrivateMembershipReciprocalSnapshot) { v.ParentSpaceID = "bad/parent" }},
		{"actorUID and contactID", func(v *c.PrivateMembershipReciprocalSnapshot) { v.ActorUID = "" }},
		{"accountContinuityId", func(v *c.PrivateMembershipReciprocalSnapshot) { v.AccountContinuityID = "bad" }},
		{"subject kind", func(v *c.PrivateMembershipReciprocalSnapshot) { v.SubjectKind = "unknown" }},
		{"roles", func(v *c.PrivateMembershipReciprocalSnapshot) { v.Roles = nil }},
		{"membershipGeneration", func(v *c.PrivateMembershipReciprocalSnapshot) { v.MembershipGeneration = "" }},
	} {
		t.Run("reciprocal_"+tc.message, func(t *testing.T) { v := recip; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
}

func TestHistoryR4MembershipMutationAndEventRejectIncompleteAuthority(t *testing.T) {
	now := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)
	request := c.PrivateMembershipMutationRequest{Action: c.PrivateMembershipMutationAdmit, SpaceID: "group_1", ParentSpaceID: "company_1", InviteGate: "history", ActorUID: "alice", ContactID: "c1", AccountContinuityID: r4Continuity, SubjectKind: c.PrivateMembershipSubjectMember, Roles: []string{"member"}, MembershipGeneration: "m1", BindingGeneration: "b1", OccurredAt: now}
	require.NoError(t, request.Validate())
	for _, tc := range []struct {
		message string
		change  func(*c.PrivateMembershipMutationRequest)
	}{
		{"spaceID", func(v *c.PrivateMembershipMutationRequest) { v.SpaceID = "" }},
		{"parentSpaceID", func(v *c.PrivateMembershipMutationRequest) { v.ParentSpaceID = "bad/parent" }},
		{"inviteGate", func(v *c.PrivateMembershipMutationRequest) { v.InviteGate = "" }},
		{"actorUID and contactID", func(v *c.PrivateMembershipMutationRequest) { v.ContactID = "" }},
		{"accountContinuityId", func(v *c.PrivateMembershipMutationRequest) { v.AccountContinuityID = "bad" }},
		{"subject kind", func(v *c.PrivateMembershipMutationRequest) { v.SubjectKind = "unknown" }},
		{"membershipGeneration", func(v *c.PrivateMembershipMutationRequest) { v.MembershipGeneration = "" }},
		{"occurredAt", func(v *c.PrivateMembershipMutationRequest) { v.OccurredAt = time.Time{} }},
	} {
		t.Run("request_"+tc.message, func(t *testing.T) { v := request; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
	event := c.VerifiedPrivateMembershipEvent{Action: request.Action, SpaceID: request.SpaceID, ParentSpaceID: request.ParentSpaceID, InviteGate: request.InviteGate, ActorUID: request.ActorUID, ContactID: request.ContactID, AccountContinuityID: request.AccountContinuityID, SubjectKind: request.SubjectKind, Roles: request.Roles, MembershipGeneration: request.MembershipGeneration, BindingGeneration: request.BindingGeneration, AuthorityEventID: "event_1", OccurredAt: now}
	require.NoError(t, event.Validate())
	for _, tc := range []struct {
		message string
		change  func(*c.VerifiedPrivateMembershipEvent)
	}{
		{"action", func(v *c.VerifiedPrivateMembershipEvent) { v.Action = "unknown" }},
		{"spaceID", func(v *c.VerifiedPrivateMembershipEvent) { v.SpaceID = "" }},
		{"parentSpaceID", func(v *c.VerifiedPrivateMembershipEvent) { v.ParentSpaceID = "bad/parent" }},
		{"inviteGate", func(v *c.VerifiedPrivateMembershipEvent) { v.InviteGate = "" }},
		{"actorUID and contactID", func(v *c.VerifiedPrivateMembershipEvent) { v.ActorUID = "" }},
		{"accountContinuityId", func(v *c.VerifiedPrivateMembershipEvent) { v.AccountContinuityID = "" }},
		{"subject kind", func(v *c.VerifiedPrivateMembershipEvent) { v.SubjectKind = "unknown" }},
		{"roles", func(v *c.VerifiedPrivateMembershipEvent) { v.Roles = nil }},
		{"generations", func(v *c.VerifiedPrivateMembershipEvent) { v.BindingGeneration = "" }},
		{"occurredAt", func(v *c.VerifiedPrivateMembershipEvent) { v.OccurredAt = time.Time{} }},
	} {
		t.Run("event_"+tc.message, func(t *testing.T) { v := event; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
	event.Action, event.Roles = c.PrivateMembershipMutationDepart, nil
	require.NoError(t, event.Validate(), "departure does not fabricate a surviving role")
}

func TestHistoryR4PublicationClaimsRejectIncompleteBinding(t *testing.T) {
	good := c.HistoryPublicationProofClaims{SpaceID: "group_1", LineageID: r4Continuity, LifecycleEpoch: r4Continuity, AudienceMode: c.HistoryPublicationAudienceExplicitRecipients, AudienceDigest: "digest", RecipientUIDs: []string{"bob"}, Resources: []c.HistoryPublicationResourceBinding{{ResourceID: "r1", SourceRef: "source/r1", SourceVersion: "v1", StorageGeneration: "s1", AuthorityVersion: 1}}, IssuedAt: time.Now().UTC()}
	require.NoError(t, good.ValidateShape())
	for _, tc := range []struct {
		message string
		change  func(*c.HistoryPublicationProofClaims)
	}{
		{"spaceID", func(v *c.HistoryPublicationProofClaims) { v.SpaceID = "" }},
		{"lineageId", func(v *c.HistoryPublicationProofClaims) { v.LineageID = "bad" }},
		{"lifecycleEpoch", func(v *c.HistoryPublicationProofClaims) { v.LifecycleEpoch = "bad" }},
		{"broad_space", func(v *c.HistoryPublicationProofClaims) { v.AudienceMode = c.HistoryPublicationAudienceBroadSpace }},
		{"requires recipientUIDs", func(v *c.HistoryPublicationProofClaims) { v.RecipientUIDs = nil }},
		{"empty recipientUID", func(v *c.HistoryPublicationProofClaims) { v.RecipientUIDs = []string{"bob", " "} }},
		{"audienceMode", func(v *c.HistoryPublicationProofClaims) { v.AudienceMode = "unknown" }},
		{"audienceDigest", func(v *c.HistoryPublicationProofClaims) { v.AudienceDigest = "" }},
		{"resource binding", func(v *c.HistoryPublicationProofClaims) { v.Resources = nil }},
		{"incomplete resource binding", func(v *c.HistoryPublicationProofClaims) { v.Resources[0].StorageGeneration = "" }},
		{"issuedAt", func(v *c.HistoryPublicationProofClaims) { v.IssuedAt = time.Time{} }},
	} {
		t.Run(tc.message, func(t *testing.T) {
			v := good
			v.Resources = append([]c.HistoryPublicationResourceBinding(nil), good.Resources...)
			tc.change(&v)
			require.ErrorContains(t, v.ValidateShape(), tc.message)
		})
	}
	good.AudienceMode, good.RecipientUIDs = c.HistoryPublicationAudienceBroadSpace, nil
	require.NoError(t, good.ValidateShape())
	for _, tc := range []struct {
		field  string
		change func(*c.HistoryPublicationResourceExpectation)
	}{
		{"resourceID", func(v *c.HistoryPublicationResourceExpectation) { v.ResourceID = "" }},
		{"expectedSourceVersion", func(v *c.HistoryPublicationResourceExpectation) { v.ExpectedSourceVersion = "" }},
		{"expectedStorageGeneration", func(v *c.HistoryPublicationResourceExpectation) { v.ExpectedStorageGen = "" }},
	} {
		t.Run(tc.field, func(t *testing.T) {
			v := c.HistoryPublicationResourceExpectation{ResourceID: "r1", ExpectedSourceRef: "source/r1", ExpectedSourceVersion: "v1", ExpectedStorageGen: "s1", ExpectedAuthorityVersion: 1}
			tc.change(&v)
			require.ErrorContains(t, v.Validate(), tc.field)
		})
	}
}

func TestHistoryR4LifecycleContractsRejectIncompleteIncarnation(t *testing.T) {
	good := c.SpaceLifecycleAndLineageSnapshot{SpaceID: "group_1", ParentSpaceID: "company_1", SpaceType: "team", Status: dbmodels.StatusActive, LifecycleEpoch: r4Continuity, LineageID: r4Continuity, CreatedByAccountContinuityID: r4Continuity, Version: 1}
	require.NoError(t, good.Validate())
	for _, tc := range []struct {
		message string
		change  func(*c.SpaceLifecycleAndLineageSnapshot)
	}{
		{"space identity", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.SpaceID = "" }},
		{"parent space identity", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.ParentSpaceID = "bad/parent" }},
		{"space type", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.SpaceType = "unknown" }},
		{"status", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.Status = dbmodels.StatusDeleted }},
		{"lifecycleEpoch", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.LifecycleEpoch = "bad" }},
		{"createdByAccountContinuityId", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.CreatedByAccountContinuityID = "bad" }},
		{"version", func(v *c.SpaceLifecycleAndLineageSnapshot) { v.Version = 0 }},
	} {
		t.Run(tc.message, func(t *testing.T) { v := good; tc.change(&v); require.ErrorContains(t, v.Validate(), tc.message) })
	}
	for _, v := range []c.ChildSpaceStatusTransitionRequest{{TargetStatus: dbmodels.StatusActive}, {SpaceID: "group_1", ExpectedParentSpaceID: "bad/parent", TargetStatus: dbmodels.StatusActive}, {SpaceID: "group_1", ExpectedLineageID: "bad", TargetStatus: dbmodels.StatusActive}} {
		require.Error(t, v.Validate())
	}
	for _, tc := range []struct {
		message string
		change  func(*c.SpaceLegacyLineageEnrollmentRequest)
	}{
		{"spaceID", func(v *c.SpaceLegacyLineageEnrollmentRequest) { v.SpaceID = "" }},
		{"expectedParentSpaceID", func(v *c.SpaceLegacyLineageEnrollmentRequest) { v.ExpectedParentSpaceID = "bad/parent" }},
		{"root space enrollment", func(v *c.SpaceLegacyLineageEnrollmentRequest) { v.AllowRootSpace = true }},
		{"actorUID", func(v *c.SpaceLegacyLineageEnrollmentRequest) { v.ActorUID = "" }},
	} {
		t.Run("enroll_"+tc.message, func(t *testing.T) {
			v := c.SpaceLegacyLineageEnrollmentRequest{SpaceID: "group_1", ExpectedParentSpaceID: "company_1", ActorUID: "owner", ExpectedOwnerUID: "owner", ExpectedOwnerAccountContinuityID: r4Continuity}
			tc.change(&v)
			require.ErrorContains(t, v.Validate(), tc.message)
		})
	}
}

func TestHistoryR4UnmintedProofGettersAndSerializationFailClosed(t *testing.T) {
	var member c.PrivateMembershipProof
	require.Empty(t, member.SpaceID())
	require.Empty(t, member.ParentSpaceID())
	require.Empty(t, member.InviteGate())
	require.Empty(t, member.SpaceStatus())
	require.Empty(t, member.LifecycleEpoch())
	require.Empty(t, member.LineageID())
	require.Empty(t, member.ActorUID())
	require.Empty(t, member.AccountContinuityID())
	require.Empty(t, member.ContactID())
	require.Empty(t, member.SubjectKind())
	require.Nil(t, member.Roles())
	require.Empty(t, member.MembershipGeneration())
	require.Empty(t, member.BindingGeneration())
	require.Empty(t, member.AuthorityEventID())
	_, err := member.MarshalJSON()
	require.ErrorIs(t, err, c.ErrPrivateMembershipForbidden)
	var nilMember *c.PrivateMembershipProof
	require.ErrorIs(t, nilMember.UnmarshalJSON(nil), c.ErrPrivateMembershipForbidden)
	var publication c.HistoryPublicationProof
	require.Empty(t, publication.SpaceID())
	require.Empty(t, publication.LineageID())
	require.Empty(t, publication.LifecycleEpoch())
	require.Empty(t, publication.AudienceMode())
	require.Empty(t, publication.AudienceDigest())
	require.Nil(t, publication.RecipientUIDs())
	require.Nil(t, publication.Resources())
	require.True(t, publication.IssuedAt().IsZero())
	require.Error(t, publication.ValidateShape())
	_, err = publication.MarshalJSON()
	require.ErrorIs(t, err, c.ErrHistoryForbidden)
	var nilPublication *c.HistoryPublicationProof
	require.ErrorIs(t, nilPublication.UnmarshalJSON(nil), c.ErrHistoryForbidden)
	policy := c.HistoryResourcePolicy{Kind: c.HistoryResourceKindCheckIn, DefaultVisibility: c.HistoryVisibilityShared}
	policy.Kind = " "
	require.ErrorContains(t, policy.Validate(), "kind")
	policy.Kind, policy.DefaultVisibility = c.HistoryResourceKindCheckIn, "unknown"
	require.ErrorContains(t, policy.Validate(), "visibility")
}
