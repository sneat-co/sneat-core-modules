package facade4spaceus_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

var extProofTestSeq uint64

type extProofTestParticipant struct {
	spaceID       coretypes.SpaceID
	parentID      coretypes.SpaceID
	gate          string
	lineageID     string
	actorUID      string
	accountContID string
	contactID     string
	occurredAt    time.Time
}

func (p *extProofTestParticipant) ReadContactContinuityInSession(
	_ context.Context,
	_ dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
	_ string,
) (contract4spaceus.PrivateContactGenerationSnapshot, error) {
	if spaceID != p.spaceID || actorUID != p.actorUID {
		return contract4spaceus.PrivateContactGenerationSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
	}
	return contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID:              p.spaceID,
		ContactID:            p.contactID,
		ActorUID:             p.actorUID,
		AccountContinuityID:  p.accountContID,
		Status:               dbmodels.StatusActive,
		Roles:                []string{"member"},
		MembershipGeneration: "mgen_ext_1",
		BindingGeneration:    "bgen_ext_1",
		AuthorityEventID:     "evt_ext_1",
	}, nil
}

func (p *extProofTestParticipant) ReadReciprocalMembershipInSession(
	_ context.Context,
	_ dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
) (contract4spaceus.PrivateMembershipReciprocalSnapshot, error) {
	if spaceID != p.spaceID || actorUID != p.actorUID {
		return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, contract4spaceus.ErrPrivateMembershipForbidden
	}
	return contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID:              p.spaceID,
		ParentSpaceID:        p.parentID,
		ActorUID:             p.actorUID,
		AccountContinuityID:  p.accountContID,
		ContactID:            p.contactID,
		SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
		Roles:                []string{"member"},
		MembershipGeneration: "mgen_ext_1",
		BindingGeneration:    "bgen_ext_1",
		AuthorityEventID:     "evt_ext_1",
		Active:               true,
	}, nil
}

type extPreparedMemMutation struct {
	ev contract4spaceus.VerifiedPrivateMembershipEvent
}

func (m *extPreparedMemMutation) VerifiedEvent() (contract4spaceus.VerifiedPrivateMembershipEvent, error) {
	return m.ev, nil
}

func (m *extPreparedMemMutation) Apply(_ context.Context, _ dal.ReadwriteTransaction) error {
	return nil
}

func (p *extProofTestParticipant) PrepareMembershipMutationInTransaction(
	_ context.Context,
	_ dal.ReadwriteTransaction,
	req contract4spaceus.PrivateMembershipMutationRequest,
) (contract4spaceus.PreparedPrivateMembershipMutation, error) {
	return &extPreparedMemMutation{
		ev: contract4spaceus.VerifiedPrivateMembershipEvent{
			Action:               req.Action,
			SpaceID:              p.spaceID,
			ParentSpaceID:        p.parentID,
			InviteGate:           p.gate,
			ActorUID:             p.actorUID,
			AccountContinuityID:  p.accountContID,
			ContactID:            p.contactID,
			SubjectKind:          contract4spaceus.PrivateMembershipSubjectMember,
			Roles:                []string{"member"},
			MembershipGeneration: "mgen_ext_1",
			BindingGeneration:    "bgen_ext_1",
			AuthorityEventID:     "evt_ext_1",
			OccurredAt:           p.occurredAt,
		},
	}, nil
}

func (p *extProofTestParticipant) ReadSourceVersionInSession(
	_ context.Context,
	_ dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	lineageID string,
	resourceID string,
	sourceRef string,
) (contract4spaceus.HistorySourceSnapshot, error) {
	return contract4spaceus.HistorySourceSnapshot{
		SpaceID:                     spaceID,
		LineageID:                   lineageID,
		ResourceID:                  resourceID,
		Kind:                        contract4spaceus.HistoryResourceKindCheckIn,
		OriginalContributorUID:      p.actorUID,
		OriginalAccountContinuityID: p.accountContID,
		SourceRef:                   sourceRef,
		SourceVersion:               "sv_ext_1",
		StorageGeneration:           "sg_ext_1",
		CreatedAt:                   p.occurredAt,
		Visibility:                  contract4spaceus.HistoryVisibilityShared,
		Payload:                     map[string]any{"text": "external immutability check"},
	}, nil
}

func (p *extProofTestParticipant) PrepareVisibilityChangeInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, contract4spaceus.HistoryResource, contract4spaceus.HistoryVisibility) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return nil, nil
}

func (p *extProofTestParticipant) PrepareGrantInvalidationInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, string, string) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return nil, nil
}

func (p *extProofTestParticipant) PrepareDeleteResourceContentInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, contract4spaceus.HistoryResource, int) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return nil, nil
}

func (p *extProofTestParticipant) PrepareEraseContributorContentInTransaction(context.Context, dal.ReadwriteTransaction, coretypes.SpaceID, string, contract4spaceus.HistoryContributorErasureTarget, int) (contract4spaceus.PreparedHistoryContentMutation, error) {
	return nil, nil
}

func TestProofImmutability_ExternalCallerCannotMutateOrUnmarshalSealedProofs(t *testing.T) {
	seq := atomic.AddUint64(&extProofTestSeq, 1)
	sfx := fmt.Sprintf("%d", seq)
	gate := "test.ext.immut." + sfx
	parentID := coretypes.SpaceID("ext_co_" + sfx)
	spaceID := coretypes.SpaceID("ext_grp_" + sfx)
	const (
		aliceUID  = "alice_ext"
		contactID = "c_alice_ext"
	)

	db, err := facade.ProtectSneatDB(sneatcoretesting.NewMemoryDB())
	require.NoError(t, err)

	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)
	aliceContID, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	pEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	pLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	cEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	cLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)

	user := dbo4userus.NewUserEntry(aliceUID)
	user.Data.AccountContinuityID = aliceContID
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender, user.Data.AgeGroup = dbmodels.GenderUnknown, dbmodels.AgeGroupAdult
	user.Data.Names = &person.NameFields{FirstName: "Alice"}
	user.Data.CountryID = with.UnknownCountryID
	user.Data.CreatedAt, user.Data.CreatedBy = now, aliceUID
	user.Data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "ext-test", RemoteAddr: "127.0.0.1"}}

	parent := dbo4spaceus.NewSpaceEntryWithDbo(parentID, &dbo4spaceus.SpaceDbo{
		InviteGate:     gate,
		LifecycleEpoch: pEpoch,
		LineageID:      pLineage,
		SpaceBrief:     dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Title: "Ext Co", Status: dbmodels.StatusActive},
		WithUserIDs:    dbmodels.WithUserIDs{UserIDs: []string{aliceUID}},
		CreatedFields:  with.CreatedFields{CreatedAtField: with.CreatedAtField{CreatedAt: now}, CreatedByField: with.CreatedByField{CreatedBy: aliceUID}},
	})
	parent.Data.CountryID = with.UnknownCountryID
	parent.Data.IncreaseVersion(now, aliceUID)

	child := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{
		InviteGate:     gate,
		LifecycleEpoch: cEpoch,
		LineageID:      cLineage,
		SpaceBrief:     dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Ext Group", Status: dbmodels.StatusActive, ParentSpaceID: string(parentID)},
		WithUserIDs:    dbmodels.WithUserIDs{UserIDs: []string{aliceUID}},
		CreatedFields:  with.CreatedFields{CreatedAtField: with.CreatedAtField{CreatedAt: now}, CreatedByField: with.CreatedByField{CreatedBy: aliceUID}},
	})
	child.Data.CountryID = with.UnknownCountryID
	child.Data.CreatedByAccountContinuityID = aliceContID
	child.Data.IncreaseVersion(now, aliceUID)

	cbKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4contactus.ExtensionID, "contacts", contactID)
	cb := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type: briefs4contactus.ContactTypePerson, UserID: aliceUID, Roles: []string{"member"},
			Joined: true, Gender: dbmodels.GenderUnknown, AgeGroup: dbmodels.AgeGroupAdult,
			Names: &person.NameFields{FirstName: "Alice"},
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "mgen_ext_1",
		BindingGeneration:    "bgen_ext_1",
	}

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.InsertMulti(ctx, []dalrecord.Record{
			user.Record,
			parent.Record,
			child.Record,
			dalrecord.NewRecordWithData(cbKey, cb),
		})
	}))

	part := &extProofTestParticipant{
		spaceID:       spaceID,
		parentID:      parentID,
		gate:          gate,
		lineageID:     cLineage,
		actorUID:      aliceUID,
		accountContID: aliceContID,
		contactID:     contactID,
		occurredAt:    now,
	}

	pmAuth := facade4spaceus.NewPrivateMembershipProofAuthority(facade4spaceus.PrivateMembershipProofAuthorityConfig{
		ContactContinuityReader: part,
		ReciprocalReader:        part,
		ForbidUserSpaceBriefs:   true,
	})
	lcAuth := facade4spaceus.NewChildSpaceLifecycleAuthority()
	histSvc, err := facade4spaceus.NewNativeHistoryService(facade4spaceus.NativeHistoryServiceConfig{
		MembershipAuthority:           pmAuth,
		LifecycleAuthority:            lcAuth,
		ContactMutationParticipant:    part,
		ReciprocalMutationParticipant: part,
		SourceParticipant:             part,
		CursorSecret:                  []byte("0123456789abcdef0123456789abcdef"),
	})
	require.NoError(t, err)

	// 1. Obtain a real minted PrivateMembershipProof and attempt every external mutation vector.
	var origMemberProof contract4spaceus.PrivateMembershipProof
	require.NoError(t, db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		var vErr error
		origMemberProof, vErr = pmAuth.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:        spaceID,
			ActorUID:       aliceUID,
			RequireLineage: true,
		})
		return vErr
	}))
	require.True(t, origMemberProof.IsVerifiedByCore())
	require.NoError(t, origMemberProof.Validate())

	copiedMemberProof := origMemberProof
	rolesSlice := copiedMemberProof.Roles()
	rolesSlice[0] = "forged-admin"
	memberClaims := copiedMemberProof.Claims()
	memberClaims.ActorUID = "attacker_uid"
	memberClaims.SpaceID = "other_space"
	memberClaims.LineageID = "ffffffffffffffffffffffffffffffff"
	memberClaims.LifecycleEpoch = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	memberClaims.AccountContinuityID = "dddddddddddddddddddddddddddddddd"
	memberClaims.MembershipGeneration = "forged_mgen"
	memberClaims.BindingGeneration = "forged_bgen"
	memberClaims.Roles[0] = "forged-owner"

	// Original and value-copied proof remain completely untampered before UnmarshalJSON.
	for _, p := range []contract4spaceus.PrivateMembershipProof{origMemberProof, copiedMemberProof} {
		require.True(t, p.IsVerifiedByCore())
		require.NoError(t, p.Validate())
		require.Equal(t, aliceUID, p.ActorUID())
		require.Equal(t, spaceID, p.SpaceID())
		require.Equal(t, cLineage, p.LineageID())
		require.Equal(t, cEpoch, p.LifecycleEpoch())
		require.Equal(t, aliceContID, p.AccountContinuityID())
		require.Equal(t, []string{"member"}, p.Roles())
		require.Equal(t, "mgen_ext_1", p.MembershipGeneration())
		require.Equal(t, "bgen_ext_1", p.BindingGeneration())
	}

	// Attempting json.Unmarshal onto a valid copied proof fails AND zeroes its seal.
	tamperedMemberBytes, err := json.Marshal(memberClaims)
	require.NoError(t, err)
	require.ErrorIs(t, json.Unmarshal(tamperedMemberBytes, &copiedMemberProof), contract4spaceus.ErrPrivateMembershipForbidden)
	require.False(t, copiedMemberProof.IsVerifiedByCore())
	require.ErrorIs(t, copiedMemberProof.Validate(), contract4spaceus.ErrPrivateMembershipForbidden)
	require.Empty(t, copiedMemberProof.ActorUID())
	require.True(t, origMemberProof.IsVerifiedByCore(), "unmarshaling onto a copy must never disturb the original proof")

	// 2. Admit Alice, register resource, mint real HistoryPublicationProof, and attempt every external mutation vector.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, aErr := histSvc.BeginHistoryAdmission(ctx, tx, contract4spaceus.BeginHistoryAdmissionRequest{
			SpaceID:              spaceID,
			ExpectedLineageID:    cLineage,
			ExpectedGate:         gate,
			ViewerUID:            aliceUID,
			ContactID:            contactID,
			MembershipGeneration: "mgen_ext_1",
			BindingGeneration:    "bgen_ext_1",
			AuthorityEventID:     "evt_ext_1",
			AdmittedAt:           now,
		})
		return aErr
	}))
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		_, rErr := histSvc.RegisterHistoryResource(ctx, tx, contract4spaceus.RegisterHistoryResourceRequest{
			SpaceID:           spaceID,
			ExpectedLineageID: cLineage,
			ResourceID:        "res_ext_1",
			Kind:              contract4spaceus.HistoryResourceKindCheckIn,
			ActorUID:          aliceUID,
			ContributorUID:    aliceUID,
			SourceRef:         "src/res_ext_1",
			SourceVersion:     "sv_ext_1",
			CreatedAt:         now,
			Now:               now,
			InitialVisibility: contract4spaceus.HistoryVisibilityShared,
		})
		return rErr
	}))

	var escapedPubProof contract4spaceus.HistoryPublicationProof
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		origPub, pErr := histSvc.AuthorizeHistoryPublication(ctx, tx, contract4spaceus.AuthorizeHistoryPublicationRequest{
			SpaceID:                spaceID,
			ExpectedLineageID:      cLineage,
			ExpectedLifecycleEpoch: cEpoch,
			AudienceMode:           contract4spaceus.HistoryPublicationAudienceExplicitRecipients,
			RecipientUIDs:          []string{aliceUID},
			Resources: []contract4spaceus.HistoryPublicationResourceExpectation{{
				ResourceID:               "res_ext_1",
				ExpectedSourceRef:        "src/res_ext_1",
				ExpectedSourceVersion:    "sv_ext_1",
				ExpectedStorageGen:       "sg_ext_1",
				ExpectedAuthorityVersion: 1,
			}},
			Now: now.Add(time.Minute),
		})
		require.NoError(t, pErr)
		require.True(t, origPub.IsVerifiedByCore())
		require.NoError(t, origPub.ValidateForTransaction(tx))

		copiedPub := origPub
		recips := copiedPub.RecipientUIDs()
		recips[0] = "mallory"
		resBindings := copiedPub.Resources()
		resBindings[0].ResourceID = "other_secret_res"
		resBindings[0].SourceRef = "src/forged"
		resBindings[0].SourceVersion = "sv_forged"
		resBindings[0].StorageGeneration = "sg_forged"
		resBindings[0].AuthorityVersion = 99
		pubClaims := copiedPub.Claims()
		pubClaims.SpaceID = "forged_space"
		pubClaims.LineageID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		pubClaims.LifecycleEpoch = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		pubClaims.RecipientUIDs = []string{"mallory"}

		// Original proof retains exact minted bindings and validates in owning tx.
		require.Equal(t, []string{aliceUID}, origPub.RecipientUIDs())
		require.Equal(t, "res_ext_1", origPub.Resources()[0].ResourceID)
		require.Equal(t, "src/res_ext_1", origPub.Resources()[0].SourceRef)
		require.Equal(t, "sv_ext_1", origPub.Resources()[0].SourceVersion)
		require.Equal(t, "sg_ext_1", origPub.Resources()[0].StorageGeneration)
		require.Equal(t, 1, origPub.Resources()[0].AuthorityVersion)
		require.NoError(t, histSvc.VerifyHistoryPublicationInTransaction(ctx, tx, origPub, now.Add(time.Minute)))

		// json.Unmarshal onto copiedPub fails and clears its Core seal, so VerifyHistoryPublicationInTransaction rejects it.
		tamperedPubBytes, mErr := json.Marshal(pubClaims)
		require.NoError(t, mErr)
		require.ErrorIs(t, json.Unmarshal(tamperedPubBytes, &copiedPub), contract4spaceus.ErrHistoryForbidden)
		require.False(t, copiedPub.IsVerifiedByCore())
		require.ErrorIs(t, histSvc.VerifyHistoryPublicationInTransaction(ctx, tx, copiedPub, now.Add(time.Minute)), contract4spaceus.ErrHistoryForbidden)

		escapedPubProof = origPub
		return nil
	}))

	// Reusing escapedPubProof in a DIFFERENT write transaction is rejected even though it was minted by Core.
	err = db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return histSvc.VerifyHistoryPublicationInTransaction(ctx, tx, escapedPubProof, now.Add(2*time.Minute))
	})
	require.ErrorIs(t, err, contract4spaceus.ErrHistoryStaleAuthority)
}
