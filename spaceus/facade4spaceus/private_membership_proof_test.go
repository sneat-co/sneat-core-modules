package facade4spaceus

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/accountguard"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatauth"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

// testInMemoryPrivateMembershipStore is a neutral test fixture backing
// PrivateContactContinuityReader and PrivateMembershipReciprocalReader inside
// the caller's dal.ReadSession. It proves Core's neutral seam and fail-closed
// invariants only; it does NOT claim Contactus T06 or CM product integration.
type testInMemoryPrivateMembershipStore struct {
	continuities map[string]contract4spaceus.PrivateContactGenerationSnapshot
	reciprocals  map[string]contract4spaceus.PrivateMembershipReciprocalSnapshot
	forceErr     map[string]error
	readTxs      []dal.ReadTransaction
}

func newTestInMemoryPrivateMembershipStore() *testInMemoryPrivateMembershipStore {
	return &testInMemoryPrivateMembershipStore{
		continuities: make(map[string]contract4spaceus.PrivateContactGenerationSnapshot),
		reciprocals:  make(map[string]contract4spaceus.PrivateMembershipReciprocalSnapshot),
		forceErr:     make(map[string]error),
	}
}

func (s *testInMemoryPrivateMembershipStore) key(spaceID coretypes.SpaceID, uid string) string {
	return string(spaceID) + ":" + uid
}

func (s *testInMemoryPrivateMembershipStore) ReadContactContinuityInSession(
	_ context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
	_ string,
) (contract4spaceus.PrivateContactGenerationSnapshot, error) {
	s.readTxs = append(s.readTxs, tx)
	k := s.key(spaceID, actorUID)
	if err, ok := s.forceErr[k]; ok {
		return contract4spaceus.PrivateContactGenerationSnapshot{}, err
	}
	snap, ok := s.continuities[k]
	if !ok {
		return contract4spaceus.PrivateContactGenerationSnapshot{}, dalrecord.ErrRecordNotFound
	}
	return snap, nil
}

func (s *testInMemoryPrivateMembershipStore) ReadReciprocalMembershipInSession(
	_ context.Context,
	tx dal.ReadTransaction,
	spaceID coretypes.SpaceID,
	actorUID string,
) (contract4spaceus.PrivateMembershipReciprocalSnapshot, error) {
	s.readTxs = append(s.readTxs, tx)
	k := s.key(spaceID, actorUID)
	if err, ok := s.forceErr[k]; ok {
		return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, err
	}
	snap, ok := s.reciprocals[k]
	if !ok {
		return contract4spaceus.PrivateMembershipReciprocalSnapshot{}, dalrecord.ErrRecordNotFound
	}
	return snap, nil
}

func newProtectedMemoryDB(t *testing.T) dal.DB {
	t.Helper()
	db, err := facade.ProtectSneatDB(sneatcoretesting.NewMemoryDB())
	require.NoError(t, err)
	return db
}

func seedPrivateUserWithoutSpaceBriefs(t *testing.T, db dal.DB, uid string) string {
	t.Helper()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	acctContID, err := dbo4userus.NewAccountContinuityID()
	require.NoError(t, err)
	u := dbo4userus.NewUserEntry(uid)
	u.Data.AccountContinuityID = acctContID
	u.Data.Type = briefs4contactus.ContactTypePerson
	u.Data.Status = dbmodels.StatusActive
	u.Data.Gender = dbmodels.GenderUnknown
	u.Data.AgeGroup = dbmodels.AgeGroupAdult
	u.Data.Names = &person.NameFields{FirstName: uid}
	u.Data.CountryID = with.UnknownCountryID
	u.Data.CreatedAt = now
	u.Data.CreatedBy = uid
	u.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	// Intentionally leave u.Data.Spaces and u.Data.SpaceIDs empty (P14).
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, u.Record)
	}))
	return acctContID
}

func seedCanonicalSpaceContact(
	t *testing.T,
	db dal.DB,
	spaceID coretypes.SpaceID,
	contactID string,
	uid string,
	roles []string,
	mGen string,
	bGen string,
) {
	t.Helper()
	key := dbo4spaceus.NewSpaceModuleItemKey(spaceID, const4contactus.ExtensionID, "contacts", contactID)
	cb := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			UserID:   uid,
			Roles:    roles,
			Joined:   true,
			Gender:   dbmodels.GenderUnknown,
			AgeGroup: dbmodels.AgeGroupAdult,
			Names:    &person.NameFields{FirstName: uid},
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: mGen,
		BindingGeneration:    bGen,
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, dalrecord.NewRecordWithData(key, cb))
	}))
}

func seedGatedChildSpace(
	t *testing.T,
	db dal.DB,
	parentID coretypes.SpaceID,
	childID coretypes.SpaceID,
	gate string,
	creatorUID string,
	memberUIDs []string,
) (epoch string, lineageID string) {
	t.Helper()
	now := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	var err error
	pEpoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	pLineage, err := dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	parent := dbo4spaceus.NewSpaceEntryWithDbo(parentID, &dbo4spaceus.SpaceDbo{
		LifecycleEpoch: pEpoch,
		LineageID:      pLineage,
		InviteGate:     gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeCompany,
			Title:  "Parent Company",
			Status: dbmodels.StatusActive,
		},
		WithUserIDs: dbmodels.WithUserIDs{UserIDs: []string{creatorUID}},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: creatorUID},
		},
	})
	parent.Data.CountryID = with.UnknownCountryID
	parent.Data.IncreaseVersion(now, creatorUID)

	epoch, err = dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)
	lineageID, err = dbo4spaceus.NewSpaceLineageID()
	require.NoError(t, err)
	child := dbo4spaceus.NewSpaceEntryWithDbo(childID, &dbo4spaceus.SpaceDbo{
		LifecycleEpoch: epoch,
		LineageID:      lineageID,
		InviteGate:     gate,
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:          coretypes.SpaceTypeTeam,
			Title:         "Peer Group Child",
			Status:        dbmodels.StatusActive,
			ParentSpaceID: string(parentID),
		},
		WithUserIDs: dbmodels.WithUserIDs{UserIDs: memberUIDs},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: now},
			CreatedByField: with.CreatedByField{CreatedBy: creatorUID},
		},
	})
	child.Data.CountryID = with.UnknownCountryID
	child.Data.IncreaseVersion(now, creatorUID)

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(ctx, parent.Record); err != nil {
			return err
		}
		return tx.Set(ctx, child.Record)
	}))
	return epoch, lineageID
}

var pmpTestSeq uint64

func TestPrivateMembershipProofAuthority_MemberAndRoleHolderWithoutUserBriefs(t *testing.T) {
	seq := atomic.AddUint64(&pmpTestSeq, 1)
	sfx := fmt.Sprintf("%d", seq)
	gate := "test.pmp.gate." + sfx
	parentID := coretypes.SpaceID("pmp_company_" + sfx)
	childID := coretypes.SpaceID("pmp_group_" + sfx)
	const (
		aliceUID = "alice_member"
		mentorID = "mentor_holder"
	)
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{coretypes.SpaceID("pmp_reserved_co_" + sfx)},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "pmp_marker_" + sfx,
		ReservedRoles:       []string{"pmp-system", "mentor"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}))

	db := newProtectedMemoryDB(t)
	aliceContID := seedPrivateUserWithoutSpaceBriefs(t, db, aliceUID)
	mentorContID := seedPrivateUserWithoutSpaceBriefs(t, db, mentorID)
	epoch, lineageID := seedGatedChildSpace(t, db, parentID, childID, gate, aliceUID, []string{aliceUID})
	seedCanonicalSpaceContact(t, db, childID, "c_alice", aliceUID, []string{"member"}, "mgen_a1", "bgen_a1")
	seedCanonicalSpaceContact(t, db, childID, "c_mentor", mentorID, []string{"mentor"}, "mgen_m1", "bgen_m1")

	store := newTestInMemoryPrivateMembershipStore()
	store.continuities[store.key(childID, aliceUID)] = contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID: childID, ContactID: "c_alice", ActorUID: aliceUID, AccountContinuityID: aliceContID, Status: dbmodels.StatusActive,
		Roles: []string{"member"}, MembershipGeneration: "mgen_a1", BindingGeneration: "bgen_a1", AuthorityEventID: "evt_a1",
	}
	store.reciprocals[store.key(childID, aliceUID)] = contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID: childID, ParentSpaceID: parentID, ActorUID: aliceUID, AccountContinuityID: aliceContID, ContactID: "c_alice",
		SubjectKind: contract4spaceus.PrivateMembershipSubjectMember, Roles: []string{"member"},
		MembershipGeneration: "mgen_a1", BindingGeneration: "bgen_a1", AuthorityEventID: "evt_a1", Active: true,
	}
	store.continuities[store.key(childID, mentorID)] = contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID: childID, ContactID: "c_mentor", ActorUID: mentorID, AccountContinuityID: mentorContID, Status: dbmodels.StatusActive,
		Roles: []string{"mentor"}, MembershipGeneration: "mgen_m1", BindingGeneration: "bgen_m1", AuthorityEventID: "evt_m1",
	}
	store.reciprocals[store.key(childID, mentorID)] = contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID: childID, ParentSpaceID: parentID, ActorUID: mentorID, AccountContinuityID: mentorContID, ContactID: "c_mentor",
		SubjectKind: contract4spaceus.PrivateMembershipSubjectRoleHolder, Roles: []string{"mentor"},
		MembershipGeneration: "mgen_m1", BindingGeneration: "bgen_m1", AuthorityEventID: "evt_m1", Active: true,
	}

	auth := NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{
		ContactContinuityReader: store,
		ReciprocalReader:        store,
		ForbidUserSpaceBriefs:   true,
	})

	// Member proof succeeds in a single ReadonlyTransaction without user.Spaces/SpaceIDs.
	var memberProof contract4spaceus.PrivateMembershipProof
	require.NoError(t, db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		memberProof, err = auth.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:                      childID,
			ExpectedParentSpaceID:        parentID,
			ExpectedGate:                 gate,
			ExpectedLineageID:            lineageID,
			ActorUID:                     aliceUID,
			ExpectedAccountContinuityID:  aliceContID,
			SubjectKind:                  contract4spaceus.PrivateMembershipSubjectMember,
			ExpectedMembershipGeneration: "mgen_a1",
			ExpectedBindingGeneration:    "bgen_a1",
			ExpectedAuthorityEventID:     "evt_a1",
			RequireLineage:               true,
		})
		return err
	}))
	require.True(t, memberProof.IsVerifiedByCore())
	require.NoError(t, memberProof.Validate())
	require.Equal(t, epoch, memberProof.LifecycleEpoch())
	require.Equal(t, lineageID, memberProof.LineageID())
	require.Equal(t, aliceContID, memberProof.AccountContinuityID())
	require.Equal(t, "evt_a1", memberProof.AuthorityEventID())

	// Role-only mentor proof succeeds without occupying SpaceDbo.UserIDs.
	var mentorProof contract4spaceus.PrivateMembershipProof
	require.NoError(t, db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
		var err error
		mentorProof, err = auth.VerifyPrivateMembershipInSession(ctx, tx, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:      childID,
			ActorUID:     mentorID,
			SubjectKind:  contract4spaceus.PrivateMembershipSubjectRoleHolder,
			RequiredRole: "mentor",
		})
		return err
	}))
	require.True(t, mentorProof.IsVerifiedByCore())
	require.Equal(t, contract4spaceus.PrivateMembershipSubjectRoleHolder, mentorProof.SubjectKind())
	require.Equal(t, mentorContID, mentorProof.AccountContinuityID())
}

func TestPrivateMembershipProofAuthority_FailsClosedOnMissingStaleAmbiguousOrMergedState(t *testing.T) {
	seq := atomic.AddUint64(&pmpTestSeq, 1)
	sfx := fmt.Sprintf("%d", seq)
	gate := "test.pmp.failclosed." + sfx
	parentID := coretypes.SpaceID("pmp_fc_co_" + sfx)
	childID := coretypes.SpaceID("pmp_fc_grp_" + sfx)
	const aliceUID = "alice_fc"
	db := newProtectedMemoryDB(t)
	aliceContID := seedPrivateUserWithoutSpaceBriefs(t, db, aliceUID)
	_, lineageID := seedGatedChildSpace(t, db, parentID, childID, gate, aliceUID, []string{aliceUID})
	seedCanonicalSpaceContact(t, db, childID, "c_alice", aliceUID, []string{"member"}, "mgen_1", "bgen_1")

	store := newTestInMemoryPrivateMembershipStore()
	store.continuities[store.key(childID, aliceUID)] = contract4spaceus.PrivateContactGenerationSnapshot{
		SpaceID: childID, ContactID: "c_alice", ActorUID: aliceUID, AccountContinuityID: aliceContID, Status: dbmodels.StatusActive,
		Roles: []string{"member"}, MembershipGeneration: "mgen_1", BindingGeneration: "bgen_1", AuthorityEventID: "evt_1",
	}
	store.reciprocals[store.key(childID, aliceUID)] = contract4spaceus.PrivateMembershipReciprocalSnapshot{
		SpaceID: childID, ParentSpaceID: parentID, ActorUID: aliceUID, AccountContinuityID: aliceContID, ContactID: "c_alice",
		SubjectKind: contract4spaceus.PrivateMembershipSubjectMember, Roles: []string{"member"},
		MembershipGeneration: "mgen_1", BindingGeneration: "bgen_1", AuthorityEventID: "evt_1", Active: true,
	}

	verifyRO := func(a contract4spaceus.PrivateMembershipProofAuthority, req contract4spaceus.PrivateMembershipProofRequest) error {
		return db.RunReadonlyTransaction(context.Background(), func(ctx context.Context, tx dal.ReadTransaction) error {
			_, vErr := a.VerifyPrivateMembershipInSession(ctx, tx, req)
			return vErr
		})
	}

	// 1. M3: Missing ContactContinuityReader OR missing ReciprocalReader fails closed unconditionally (no config bypass).
	for _, unwired := range []*PrivateMembershipProofAuthority{
		NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{}),
		NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{ContactContinuityReader: store}),
		NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{ReciprocalReader: store}),
	} {
		err := verifyRO(unwired, contract4spaceus.PrivateMembershipProofRequest{
			SpaceID:  childID,
			ActorUID: aliceUID,
		})
		require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipUnavailable)
	}

	holder := accountguard.NewHolder()
	policy, pErr := sneatauth.NewReservedExternalUIDPolicy([]string{"reserved_sys_uid"})
	require.NoError(t, pErr)
	require.NoError(t, holder.Install(policy))

	auth := NewPrivateMembershipProofAuthority(PrivateMembershipProofAuthorityConfig{
		ContactContinuityReader: store,
		ReciprocalReader:        store,
		ForbidUserSpaceBriefs:   true,
		AccountGuardHolder:      holder,
	})

	// M2: Nil ReadTransaction fails closed.
	_, err := auth.VerifyPrivateMembershipInSession(context.Background(), nil, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:  childID,
		ActorUID: aliceUID,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipUnavailable)

	// 2. Stale expected generation fails closed.
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:                      childID,
		ExpectedLineageID:            lineageID,
		ActorUID:                     aliceUID,
		ExpectedMembershipGeneration: "mgen_old",
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipStaleGeneration)

	// M5: Mismatched AccountContinuityID fails closed.
	wrongContID, cErr := dbo4userus.NewAccountContinuityID()
	require.NoError(t, cErr)
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:                     childID,
		ActorUID:                    aliceUID,
		ExpectedAccountContinuityID: wrongContID,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipStaleGeneration)

	// 3. Stale/drifted reciprocal generation fails closed.
	drifted := store.reciprocals[store.key(childID, aliceUID)]
	drifted.BindingGeneration = "bgen_stale"
	store.reciprocals[store.key(childID, aliceUID)] = drifted
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:  childID,
		ActorUID: aliceUID,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipStaleGeneration)
	drifted.BindingGeneration = "bgen_1"
	store.reciprocals[store.key(childID, aliceUID)] = drifted

	// 4. Ambiguous contact binding fails closed.
	store.forceErr[store.key(childID, aliceUID)] = contract4spaceus.ErrPrivateMembershipAmbiguous
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:  childID,
		ActorUID: aliceUID,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipAmbiguous)
	delete(store.forceErr, store.key(childID, aliceUID))

	// 5. Reserved external UID blocked by accountguard fails closed.
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:  childID,
		ActorUID: "reserved_sys_uid",
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipMerged)

	// 6. Merged UserDbo fails closed.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		u := dbo4userus.NewUserEntry(aliceUID)
		if err := tx.Get(ctx, u.Record); err != nil {
			return err
		}
		u.Data.MergedIntoUserID = "surviving_user"
		return tx.Set(ctx, u.Record)
	}))
	err = verifyRO(auth, contract4spaceus.PrivateMembershipProofRequest{
		SpaceID:  childID,
		ActorUID: aliceUID,
	})
	require.ErrorIs(t, err, contract4spaceus.ErrPrivateMembershipMerged)
}
