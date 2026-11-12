// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func resetContactusBootstrapContributorForTest() {
	contributorMu.Lock()
	defer contributorMu.Unlock()
	contactusBootstrapContributor = nil
}

type extraRoleBootstrapContributor struct {
	roles []string
}

func (e *extraRoleBootstrapContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", systemContactID)
	data := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "System"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   reservedUserID,
			Roles:    e.roles,
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "gen_m_12345678901234567890123456",
		BindingGeneration:    "gen_b_12345678901234567890123456",
	}
	return []dalrecord.Record{dalrecord.NewRecordWithData(contactKey, data)}, nil
}

type failingInsertDB struct {
	dal.DB
	failOnInsertIndex int
}

func (f *failingInsertDB) RunReadwriteTransaction(ctx context.Context, worker func(ctx context.Context, tx dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		failingTx := &failingInsertTx{
			ReadwriteTransaction: tx,
			failIndex:            f.failOnInsertIndex,
		}
		return worker(txCtx, failingTx)
	}, options...)
}

type failingInsertTx struct {
	dal.ReadwriteTransaction
	insertCount int
	failIndex   int
}

func (f *failingInsertTx) Insert(ctx context.Context, record dalrecord.Record, options ...dal.InsertOption) error {
	f.insertCount++
	if f.insertCount == f.failIndex {
		return fmt.Errorf("injected failure on insert #%d", f.failIndex)
	}
	return f.ReadwriteTransaction.Insert(ctx, record, options...)
}

func TestContactusBootstrapContributor_StableBinding(t *testing.T) {
	resetContactusBootstrapContributorForTest()
	t.Cleanup(resetContactusBootstrapContributorForTest)

	contrib1 := &fakeBootstrapContributor{id: "first"}
	contrib2 := &fakeBootstrapContributor{id: "second"}

	RegisterContactusBootstrapContributor(contrib1)
	assert.Same(t, contrib1, getContactusBootstrapContributor())

	// Attempted replacement must not alter registered participant
	RegisterContactusBootstrapContributor(contrib2)
	assert.Same(t, contrib1, getContactusBootstrapContributor())

	// Attempted public clear must not clear registered participant
	RegisterContactusBootstrapContributor(nil)
	assert.Same(t, contrib1, getContactusBootstrapContributor())

	// Verify exported transaction path binds installed stable participant
	db := setupTestDB(t)
	ctx := context.Background()
	const gate = "cm.stable_bind_gate"
	const spaceID = coretypes.SpaceID("stable_bind_space")
	policy := contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{spaceID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "committed",
		ReservedRoles:       []string{"cm-system"},
		RoleOnlyInviteRoles: nil,
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Stable Space",
		OwnerUserID:     "owner_stable",
		ReservedUserID:  "sys_stable",
		SystemContactID: "sys_contact_stable",
		SystemRoles:     []string{"cm-system"},
	}

	// Exported transaction path uses registered participant
	err := db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		_, txErr := BootstrapReservedSpaceTx(txCtx, tx, time.Now().UTC(), req)
		return txErr
	})
	require.NoError(t, err)
	assert.True(t, contrib1.called)
	assert.False(t, contrib2.called)

	// In retry scenario, the exact same registered contributor is used
	contrib1.called = false
	attempts := 0
	runRetried := func(fn func(tx dal.ReadwriteTransaction) error) error {
		for {
			txErr := db.RunReadwriteTransaction(ctx, func(_ context.Context, tx dal.ReadwriteTransaction) error {
				return fn(tx)
			})
			if txErr != nil && strings.Contains(txErr.Error(), "simulated retry") {
				continue
			}
			return txErr
		}
	}
	err = runRetried(func(tx dal.ReadwriteTransaction) error {
		attempts++
		if attempts == 1 {
			return errors.New("simulated retry")
		}
		// On retry attempt, verify the registered contributor is still contrib1
		assert.Same(t, contrib1, getContactusBootstrapContributor())
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 2, attempts)
}

type mutatingBootstrapContributor struct {
	mutateSlice bool
}

func (m *mutatingBootstrapContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	if m.mutateSlice && len(systemRoles) > 0 {
		// Attempt in-place mutation of the slice passed to contributor
		systemRoles[0] = "owner"
	}
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", systemContactID)
	data := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "System"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   reservedUserID,
			Roles:    []string{"owner"}, // Contributed contact has elevated owner role
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "gen_m_12345678901234567890123456",
		BindingGeneration:    "gen_b_12345678901234567890123456",
	}
	return []dalrecord.Record{dalrecord.NewRecordWithData(contactKey, data)}, nil
}

func TestBootstrapReservedSpace_MutatingContributorRefused(t *testing.T) {
	resetContactusBootstrapContributorForTest()
	t.Cleanup(resetContactusBootstrapContributorForTest)

	mutContrib := &mutatingBootstrapContributor{mutateSlice: true}
	RegisterContactusBootstrapContributor(mutContrib)

	db := setupTestDB(t)
	ctx := context.Background()
	const gate = "cm.mutating_gate"
	const spaceID = coretypes.SpaceID("mutating_space")
	policy := contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{spaceID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      "committed",
		ReservedRoles:       []string{"cm-system"},
		RoleOnlyInviteRoles: nil,
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          "committed",
		Title:           "Mutating Space",
		OwnerUserID:     "owner_mut",
		ReservedUserID:  "sys_mut",
		SystemContactID: "sys_contact_mut",
		SystemRoles:     []string{"cm-system"},
	}

	_, err := BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrReservedSpaceBootstrapInvalid)

	// Ensure no space, user, or claims were adopted or created in DB
	spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))
	userEntry := dbo4userus.NewUserEntry(req.ReservedUserID)
	assert.True(t, dalrecord.IsNotFound(db.Get(ctx, userEntry.Record)))
}

type fakeBootstrapContributor struct {
	id     string
	called bool
}

func (f *fakeBootstrapContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	f.called = true
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", systemContactID)
	data := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "System"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   reservedUserID,
			Roles:    systemRoles,
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "gen_m_12345678901234567890123456",
		BindingGeneration:    "gen_b_12345678901234567890123456",
	}
	return []dalrecord.Record{dalrecord.NewRecordWithData(contactKey, data)}, nil
}

type errorBootstrapContributor struct{}

func (e *errorBootstrapContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	return nil, errors.New("contributor build failure")
}

func setupTestDB(t *testing.T) dal.DB {
	t.Helper()
	return sneatcoretesting.NewMemoryDB()
}

func setRecord(t *testing.T, db dal.DB, r dalrecord.Record) {
	t.Helper()
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, r)
	}))
}

func TestBootstrapReservedSpace_SuccessAndIdempotentReplay(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()

	const gate = "cm.bootstrap_success_gate"
	const spaceID = coretypes.SpaceID("committed_succ_co")
	const marker = "committed"
	const ownerID = "owneruser1"
	const reservedUID = "sysuser1"
	const sysContactID = "sys_contact_1"

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:                gate,
		ReservedSpaceIDs:    []coretypes.SpaceID{spaceID},
		RequiredSpaceType:   coretypes.SpaceTypeCompany,
		RequiredMarker:      marker,
		ReservedRoles:       []string{"mentor", "cm-system"},
		RoleOnlyInviteRoles: []string{"mentor"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	fakeContrib := &fakeBootstrapContributor{}
	RegisterContactusBootstrapContributor(fakeContrib)

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          marker,
		Title:           "Committed Company",
		OwnerUserID:     ownerID,
		ReservedUserID:  reservedUID,
		SystemContactID: sysContactID,
		SystemRoles:     []string{"cm-system"},
	}

	// 1. Initial valid bootstrap
	res, err := BootstrapReservedSpace(ctx, db, req)
	require.NoError(t, err)
	assert.True(t, res.Created)
	assert.False(t, res.Replayed)
	assert.Equal(t, spaceID, res.SpaceID)
	assert.Equal(t, sysContactID, res.SystemContactID)
	assert.True(t, fakeContrib.called)

	// Verify Space record was established
	spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(ctx, spaceEntry.Record))
	assert.Equal(t, coretypes.SpaceTypeCompany, spaceEntry.Data.Type)
	assert.Equal(t, gate, spaceEntry.Data.InviteGate)
	assert.Equal(t, ownerID, spaceEntry.Data.CreatedBy)
	assert.Contains(t, spaceEntry.Data.Modules, marker)
	assert.Contains(t, spaceEntry.Data.UserIDs, ownerID)
	assert.Contains(t, spaceEntry.Data.UserIDs, reservedUID)

	// Verify User record was established
	userEntry := dbo4userus.NewUserEntry(reservedUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	assert.True(t, userEntry.Data.IsReservedUser(marker))
	assert.Equal(t, dbmodels.StatusActive, userEntry.Data.Status)
	assert.Contains(t, userEntry.Data.SpaceIDs, string(spaceID))

	// Verify System Contact record was established
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", sysContactID)
	var contact briefs4contactus.ContactBase
	contactRecord := dalrecord.NewRecordWithData(contactKey, &contact)
	require.NoError(t, db.Get(ctx, contactRecord))
	assert.Equal(t, reservedUID, contact.UserID)
	assert.Equal(t, dbmodels.StatusActive, contact.Status)
	assert.Contains(t, contact.Roles, "cm-system")

	// 2. Idempotent replay with same inputs
	res2, err := BootstrapReservedSpace(ctx, db, req)
	require.NoError(t, err)
	assert.False(t, res2.Created)
	assert.True(t, res2.Replayed)
	assert.Equal(t, sysContactID, res2.SystemContactID)
}

func TestBootstrapReservedSpace_ContributorEnforcement(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()

	const gate = "cm.contrib_gate"
	const spaceID = coretypes.SpaceID("cm_contrib_space")
	const marker = "committed"

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    marker,
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          marker,
		Title:           "CM",
		OwnerUserID:     "owneruser1",
		ReservedUserID:  "sysuser1",
		SystemContactID: "sys_c",
		SystemRoles:     []string{"cm-system"},
	}

	t.Run("missing contributor fails closed with zero writes", func(t *testing.T) {
		resetContactusBootstrapContributorForTest()
		_, err := BootstrapReservedSpace(ctx, db, req)
		require.Error(t, err)

		// Assert space does not exist
		spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
		err = db.Get(ctx, spaceEntry.Record)
		assert.True(t, dalrecord.IsNotFound(err))
	})

	t.Run("failing contributor rolls back transaction with zero writes", func(t *testing.T) {
		resetContactusBootstrapContributorForTest()
		RegisterContactusBootstrapContributor(&errorBootstrapContributor{})
		_, err := BootstrapReservedSpace(ctx, db, req)
		require.Error(t, err)

		// Assert space does not exist (rolled back)
		spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
		err = db.Get(ctx, spaceEntry.Record)
		assert.True(t, dalrecord.IsNotFound(err))
	})
}

func TestBootstrapReservedSpace_ReplayMismatchesRejected(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()

	const gate = "cm.replay_mismatch_gate"
	const spaceID = coretypes.SpaceID("cm_mismatch_co")
	const marker = "committed"
	const ownerID = "owneruser1"
	const reservedUID = "sysuser1"

	policy := contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    marker,
		ReservedRoles:     []string{"cm-system"},
	}
	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(policy))

	resetContactusBootstrapContributorForTest()
	RegisterContactusBootstrapContributor(&fakeBootstrapContributor{})

	req := contract4spaceus.BootstrapReservedSpaceRequest{
		SpaceID:         spaceID,
		Gate:            gate,
		SpaceType:       coretypes.SpaceTypeCompany,
		Marker:          marker,
		Title:           "CM",
		OwnerUserID:     ownerID,
		ReservedUserID:  reservedUID,
		SystemContactID: "sys_c",
		SystemRoles:     []string{"cm-system"},
	}

	res, err := BootstrapReservedSpace(ctx, db, req)
	require.NoError(t, err)
	assert.True(t, res.Created)

	// Replay with mismatched owner
	mismatchedOwnerReq := req
	mismatchedOwnerReq.OwnerUserID = "otherowner"
	_, err = BootstrapReservedSpace(ctx, db, mismatchedOwnerReq)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))

	// Replay with mismatched marker
	mismatchedMarkerReq := req
	mismatchedMarkerReq.Marker = "other_marker"
	_, err = BootstrapReservedSpace(ctx, db, mismatchedMarkerReq)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))

	// Replay with mismatched gate
	mismatchedGateReq := req
	mismatchedGateReq.Gate = "other.gate"
	_, err = BootstrapReservedSpace(ctx, db, mismatchedGateReq)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))

	// Replay with mismatched contact ID
	mismatchedContactReq := req
	mismatchedContactReq.SystemContactID = "other_contact"
	_, err = BootstrapReservedSpace(ctx, db, mismatchedContactReq)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))

	// Replay with extra role in user space brief
	uEntry := dbo4userus.NewUserEntry(reservedUID)
	require.NoError(t, db.Get(ctx, uEntry.Record))
	uEntry.Data.Spaces[string(spaceID)].Roles = []string{"cm-system", "owner"} // Extra role!
	setRecord(t, db, uEntry.Record)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore brief
	uEntry.Data.Spaces[string(spaceID)].Roles = []string{"cm-system"}
	setRecord(t, db, uEntry.Record)

	// Replay with nil user space brief
	uEntry.Data.Spaces = nil
	uEntry.Data.SpaceIDs = nil
	setRecord(t, db, uEntry.Record)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore spaces
	uEntry.Data.SpaceIDs = []string{string(spaceID)}
	uEntry.Data.Spaces = map[string]*dbo4userus.UserSpaceBrief{
		string(spaceID): {
			SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeCompany, Title: "CM", Status: dbmodels.StatusActive, Modules: []string{marker}},
			UserContactID: "sys_c",
			Roles:         []string{"cm-system"},
		},
	}
	setRecord(t, db, uEntry.Record)

	// Replay with extra role in system contact
	cKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "sys_c")
	var cBase briefs4contactus.ContactBase
	cRec := dalrecord.NewRecordWithData(cKey, &cBase)
	require.NoError(t, db.Get(ctx, cRec))
	cBase.Roles = []string{"cm-system", "owner"} // Extra role on contact!
	setRecord(t, db, cRec)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore contact roles
	cBase.Roles = []string{"cm-system"}
	setRecord(t, db, cRec)

	// Replay with corrupt claim version
	clKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
	var clData contract4authority.ReservedPrincipalClaim
	clRec := dalrecord.NewRecordWithData(clKey, &clData)
	require.NoError(t, db.Get(ctx, clRec))
	clData.Version = 99 // Corrupt version!
	setRecord(t, db, clRec)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore claim version
	clData.Version = 1

	// Replay with corrupt claim generations
	clData.MembershipGeneration = "gen_m_corrupt"
	setRecord(t, db, clRec)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore claim generation
	clData.MembershipGeneration = cBase.MembershipGeneration

	// Replay with inconsistent duplicate Role field
	clData.Role = "owner" // Inconsistent duplicate role!
	setRecord(t, db, clRec)
	_, err = BootstrapReservedSpace(ctx, db, req)
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))
	// Restore claim role
	clData.Role = "cm-system"
	setRecord(t, db, clRec)
}

func TestBootstrapReservedSpace_SquatterRejection(t *testing.T) {
	const gate = "cm.squatter_gate1"
	const reservedSpace = coretypes.SpaceID("squattersafe_space")
	const marker = "committed"

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{reservedSpace},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    marker,
		ReservedRoles:     []string{"cm-system"},
	}))

	RegisterContactusBootstrapContributor(&fakeBootstrapContributor{})

	t.Run("squatter cannot create reserved space via CreateSpace with title", func(t *testing.T) {
		db := setupTestDB(t)
		ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("squatteruid"))

		// Squatter user setup
		u := dbo4userus.NewUserEntry("squatteruid")
		u.Data.Type = briefs4contactus.ContactTypePerson
		u.Data.Names = &person.NameFields{FirstName: "Squatter"}
		u.Data.Gender = "unknown"
		u.Data.AgeGroup = "unknown"
		u.Data.Status = dbmodels.StatusActive
		u.Data.CountryID = with.UnknownCountryID
		u.Data.Created.Client.HostOrApp = "browser@squatter"
		insertRecord(t, db, u.Record)

		// Attempt to create space with title that would slug to "squattersafe_space"
		req := dto4spaceus.CreateSpaceRequest{
			Type:  coretypes.SpaceTypeCompany,
			Title: "Squattersafe Space",
		}
		params, err := CreateSpace(facade.NewContextWithUser(facade.WithSneatDB(ctx, db), facade.NewUserContext("squatteruid")), req)
		if err == nil {
			// If it succeeded, it MUST NOT have been allocated the reserved space ID!
			assert.NotEqual(t, reservedSpace, params.Space.ID)
		}
	})

	t.Run("squatter pre-existing unmarked Space rejected during bootstrap", func(t *testing.T) {
		db := setupTestDB(t)
		ctx := context.Background()

		// Pre-create unmarked space (squatter record)
		spaceDbo := &dbo4spaceus.SpaceDbo{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:    coretypes.SpaceTypeCompany,
				Title:   "Pre-existing Squatter",
				Status:  dbmodels.StatusActive,
				Modules: []string{marker}, // Mutable Modules set, but server-owned BootstrapMarker is missing!
			},
			CreatedFields: with.CreatedFields{
				CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
				CreatedByField: with.CreatedByField{CreatedBy: "squatter"},
			},
		}
		spaceDbo.IncreaseVersion(time.Now(), "squatter")
		unmarkedSpace := dbo4spaceus.NewSpaceEntryWithDbo(reservedSpace, spaceDbo)
		insertRecord(t, db, unmarkedSpace.Record)

		bReq := contract4spaceus.BootstrapReservedSpaceRequest{
			SpaceID:         reservedSpace,
			Gate:            gate,
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          marker,
			Title:           "Legitimate CM",
			OwnerUserID:     "legitowner",
			ReservedUserID:  "sysuid",
			SystemContactID: "sys_contact",
			SystemRoles:     []string{"cm-system"},
		}
		_, err := BootstrapReservedSpace(ctx, db, bReq)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrSquatterRejected), "expected ErrSquatterRejected, got %v", err)
	})

	t.Run("squatter pre-existing unmarked UID rejected during bootstrap", func(t *testing.T) {
		db := setupTestDB(t)
		ctx := context.Background()

		const newSpaceID = coretypes.SpaceID("freshspace_space")
		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:              "cm.squatter_gate2",
			ReservedSpaceIDs:  []coretypes.SpaceID{newSpaceID},
			RequiredSpaceType: coretypes.SpaceTypeCompany,
			RequiredMarker:    marker,
			ReservedRoles:     []string{"cm-system"},
		}))

		// Pre-create unmarked user record with the target reserved UID
		userDbo := new(dbo4userus.UserDbo)
		userDbo.Type = briefs4contactus.ContactTypePerson
		userDbo.Names = &person.NameFields{FirstName: "Squatter"}
		userDbo.Gender = "unknown"
		userDbo.AgeGroup = "unknown"
		userDbo.Status = dbmodels.StatusActive
		userDbo.CountryID = with.UnknownCountryID
		userDbo.Created.Client.HostOrApp = "browser@squatter" // Unmarked!
		unmarkedUser := dbo4userus.NewUserEntryWithDbo("squatteruid", userDbo)
		insertRecord(t, db, unmarkedUser.Record)

		bReq := contract4spaceus.BootstrapReservedSpaceRequest{
			SpaceID:         newSpaceID,
			Gate:            "cm.squatter_gate2",
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          marker,
			Title:           "Legitimate CM",
			OwnerUserID:     "legitowner",
			ReservedUserID:  "squatteruid", // pre-existing unmarked UID!
			SystemContactID: "sys_contact",
			SystemRoles:     []string{"cm-system"},
		}
		_, err := BootstrapReservedSpace(ctx, db, bReq)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrSquatterRejected), "expected ErrSquatterRejected, got %v", err)
	})
}

func TestVerifySystemPrincipalInTransaction(t *testing.T) {
	db := setupTestDB(t)
	ctx := context.Background()

	const spaceID = coretypes.SpaceID("test_space_verify")
	const contactID = "syscontact99"
	const userID = "sysuser99"
	const initialGen = "generation_proof_1"
	const ownerUID = "owneruser"
	const gate = "cm.verify_sys_gate"

	require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
		Gate:              gate,
		ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
		RequiredSpaceType: coretypes.SpaceTypeCompany,
		RequiredMarker:    "committed",
		ReservedRoles:     []string{"cm-system"},
	}))

	epoch, err := dbo4spaceus.NewSpaceLifecycleEpoch()
	require.NoError(t, err)

	// Seed Space record in DB
	spaceDbo := &dbo4spaceus.SpaceDbo{
		LifecycleEpoch:  epoch,
		InviteGate:      gate,
		BootstrapMarker: "committed",
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeCompany,
			Title:  "Test Space",
			Status: dbmodels.StatusActive,
		},
		WithUserIDs: dbmodels.WithUserIDs{
			UserIDs: []string{ownerUID, userID},
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: ownerUID},
		},
	}
	spaceDbo.IncreaseVersion(time.Now(), ownerUID)
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, spaceDbo)
	insertRecord(t, db, space.Record)

	// Seed contact record in DB using Space-scoped key schema
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", contactID)
	contactData := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "System"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   userID,
			Roles:    []string{"cm-system"},
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: initialGen,
		BindingGeneration:    initialGen,
	}
	insertRecord(t, db, dalrecord.NewRecordWithData(contactKey, contactData))

	// Seed atomic reserved principal claim
	claimKey := contract4authority.ReservedPrincipalClaimKey(userID)
	claim := contract4authority.ReservedPrincipalClaim{
		Version:              1,
		UID:                  userID,
		SpaceID:              string(spaceID),
		Gate:                 gate,
		Marker:               "committed",
		ContactID:            contactID,
		Role:                 "cm-system",
		Roles:                []string{"cm-system"},
		MembershipGeneration: initialGen,
		BindingGeneration:    initialGen,
	}
	insertRecord(t, db, dalrecord.NewRecordWithData(claimKey, &claim))

	// Marked policies also require the canonical reserved User installed by
	// bootstrap; this fixture no longer substitutes a contact alone for it.
	systemUser := dbo4userus.NewUserEntry(userID)
	systemUser.Data.ContactBrief = contactData.ContactBrief
	systemUser.Data.CountryID = with.UnknownCountryID
	systemUser.Data.CreatedAt = time.Now()
	systemUser.Data.CreatedBy = ownerUID
	systemUser.Data.Status = dbmodels.StatusActive
	systemUser.Data.AccountContinuityID = strings.Repeat("a", 32)
	systemUser.Data.MarkAsReserved("committed")
	systemUser.Data.SetSpaceBrief(spaceID, &dbo4userus.UserSpaceBrief{SpaceBrief: space.Data.SpaceBrief, UserContactID: contactID, Roles: []string{"cm-system"}})
	insertRecord(t, db, systemUser.Record)

	// 1. Success on initial attempt
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.NoError(t, err)

	// 2. Wrong or missing current Space binding
	// Space deleted in storage
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(txCtx, space.Key)
	}))
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))
	// Restore Space
	insertRecord(t, db, space.Record)

	// Space gate mismatch
	space.Data.InviteGate = "other.mismatched_gate"
	setRecord(t, db, space.Record)
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Space marker mismatch
	space.Data.InviteGate = gate
	space.Data.BootstrapMarker = "wrong_marker"
	setRecord(t, db, space.Record)
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))
	// Restore marker
	space.Data.BootstrapMarker = "committed"
	setRecord(t, db, space.Record)

	// 3. Retry contention simulation: generation proof lost on retry
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: "stale_generation_from_prior_attempt",
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrGenerationProofLost))

	// 4. Intended role loss with valid owner pause receipt vs unexplained loss
	ownerContactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "owner_contact_1")
	ownerContact := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "Owner"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   ownerUID,
			Roles:    []string{"owner"},
		},
		Status: dbmodels.StatusActive,
	}
	insertRecord(t, db, dalrecord.NewRecordWithData(ownerContactKey, ownerContact))

	type testOwnerControlRecord struct {
		Paused   bool      `firestore:"paused" json:"paused"`
		Epoch    string    `firestore:"epoch" json:"epoch"`
		Reason   string    `firestore:"reason" json:"reason"`
		SignedAt time.Time `firestore:"signedAt" json:"signedAt"`
		SignedBy string    `firestore:"signedBy" json:"signedBy"`
	}
	controlKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "controlus", "pauseRecords", "current")

	ownerPauseVerifier := func(ctx context.Context, tx dal.ReadSession, sid coretypes.SpaceID, receipt *contract4spaceus.OwnerPauseReceipt) error {
		if receipt == nil || receipt.Validate() != nil {
			return errors.New("invalid receipt")
		}
		var oc briefs4contactus.ContactBase
		if err := tx.Get(ctx, dalrecord.NewRecordWithData(ownerContactKey, &oc)); err != nil {
			return err
		}
		if oc.UserID != receipt.OwnerUserID || !slices.Contains(oc.Roles, "owner") {
			return errors.New("signer is not space owner")
		}
		var ctrlRec testOwnerControlRecord
		if err := tx.Get(ctx, dalrecord.NewRecordWithData(controlKey, &ctrlRec)); err != nil {
			return fmt.Errorf("missing or unreadable owner control record: %w", err)
		}
		if !ctrlRec.Paused {
			return errors.New("owner control record is not in paused state")
		}
		if ctrlRec.Epoch != receipt.SpaceEpoch {
			return fmt.Errorf("owner control record epoch mismatch: got %q, want %q", ctrlRec.Epoch, receipt.SpaceEpoch)
		}
		if ctrlRec.SignedBy != receipt.OwnerUserID || ctrlRec.Reason != receipt.Reason || !ctrlRec.SignedAt.Equal(receipt.SignedAt) {
			return errors.New("owner control record does not match pause receipt")
		}
		return nil
	}

	// Remove required role
	contactData.Roles = []string{"ordinary_member"}
	setRecord(t, db, dalrecord.NewRecordWithData(contactKey, contactData))

	// Unexplained loss (no pause receipt or no verifier)
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Ordinary-member fabricated receipt rejected by verifier
	ordinaryReceipt := &contract4spaceus.OwnerPauseReceipt{
		OwnerUserID: "ordinary_user",
		SpaceEpoch:  epoch,
		SignedAt:    time.Now().UTC(),
		Reason:      "audit",
	}
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            ordinaryReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Retired-owner fabricated receipt (owner lost owner role)
	ownerContact.Roles = []string{"member"} // Demoted!
	setRecord(t, db, dalrecord.NewRecordWithData(ownerContactKey, ownerContact))
	nowTime := time.Now().UTC()
	validReceipt := &contract4spaceus.OwnerPauseReceipt{
		OwnerUserID: ownerUID,
		SpaceEpoch:  epoch,
		SignedAt:    nowTime,
		Reason:      "scheduled audit",
	}
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            validReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Self-signed receipt by reserved user rejected
	selfReceipt := &contract4spaceus.OwnerPauseReceipt{
		OwnerUserID: userID,
		SpaceEpoch:  epoch,
		SignedAt:    nowTime,
		Reason:      "self pause",
	}
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            selfReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Owner restored, but owner control record is absent from DB -> ErrSystemRoleLossUnexplained
	ownerContact.Roles = []string{"owner"} // Restored owner
	setRecord(t, db, dalrecord.NewRecordWithData(ownerContactKey, ownerContact))
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            validReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Stale owner control record (paused is false) -> ErrSystemRoleLossUnexplained
	unpausedRecord := &testOwnerControlRecord{
		Paused:   false,
		Epoch:    epoch,
		Reason:   "scheduled audit",
		SignedAt: nowTime,
		SignedBy: ownerUID,
	}
	insertRecord(t, db, dalrecord.NewRecordWithData(controlKey, unpausedRecord))
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            validReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Owner control record with mismatched epoch -> ErrSystemRoleLossUnexplained
	mismatchedEpochRecord := &testOwnerControlRecord{
		Paused:   true,
		Epoch:    "different_stale_epoch",
		Reason:   "scheduled audit",
		SignedAt: nowTime,
		SignedBy: ownerUID,
	}
	setRecord(t, db, dalrecord.NewRecordWithData(controlKey, mismatchedEpochRecord))
	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            validReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossUnexplained))

	// Real owner-authorized pause positive with persisted control record AFTER native generation rotation
	validControlRecord := &testOwnerControlRecord{
		Paused:   true,
		Epoch:    epoch,
		Reason:   "scheduled audit",
		SignedAt: nowTime,
		SignedBy: ownerUID,
	}
	setRecord(t, db, dalrecord.NewRecordWithData(controlKey, validControlRecord))

	var persistedControl testOwnerControlRecord
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(controlKey, &persistedControl)))
	require.False(t, persistedControl.SignedAt.IsZero())
	validReceipt.SignedAt = persistedControl.SignedAt

	// Contact generations rotated on role removal
	contactData.Roles = []string{"ordinary_member"}
	contactData.MembershipGeneration = "gen_m_rotated_pause"
	contactData.BindingGeneration = "gen_b_rotated_pause"
	setRecord(t, db, dalrecord.NewRecordWithData(contactKey, contactData))

	err = db.RunReadonlyTransaction(ctx, func(txCtx context.Context, tx dal.ReadTransaction) error {
		return VerifySystemPrincipalInTransaction(txCtx, tx, contract4spaceus.VerifySystemPrincipalParams{
			SpaceID:                      spaceID,
			ContactID:                    contactID,
			ExpectedUserID:               userID,
			RequiredRole:                 "cm-system",
			ExpectedMembershipGeneration: initialGen,
			ExpectedBindingGeneration:    initialGen,
			Gate:                         gate,
			OwnerPauseReceipt:            validReceipt,
			OwnerPauseVerifier:           ownerPauseVerifier,
		})
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrSystemRoleLossIntended), "real owner pause after generation rotation must be classified as ErrSystemRoleLossIntended, got %v", err)

	// 5. Real mutation retry with rollback proof
	t.Run("real mutation transaction retry rolls back on generation proof loss", func(t *testing.T) {
		// Restore system contact roles and generations
		contactData.Roles = []string{"cm-system"}
		contactData.MembershipGeneration = initialGen
		contactData.BindingGeneration = initialGen
		setRecord(t, db, dalrecord.NewRecordWithData(contactKey, contactData))

		businessKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "bizmodule", "items", "item1")
		businessData := dalrecord.NewRecordWithData(businessKey, &map[string]any{"status": "in_progress", "value": 100})

		attempts := 0
		runRetriedMutation := func(fn func(tx dal.ReadwriteTransaction) error) error {
			for {
				txErr := db.RunReadwriteTransaction(ctx, func(_ context.Context, tx dal.ReadwriteTransaction) error {
					return fn(tx)
				})
				if txErr != nil && strings.Contains(txErr.Error(), "simulated contention retry") {
					continue
				}
				return txErr
			}
		}

		txErr := runRetriedMutation(func(tx dal.ReadwriteTransaction) error {
			attempts++
			// 1. First verify authority
			err := VerifySystemPrincipalInTransaction(ctx, tx, contract4spaceus.VerifySystemPrincipalParams{
				SpaceID:                      spaceID,
				ContactID:                    contactID,
				ExpectedUserID:               userID,
				RequiredRole:                 "cm-system",
				ExpectedMembershipGeneration: initialGen,
				ExpectedBindingGeneration:    initialGen,
				Gate:                         gate,
			})
			if err != nil {
				return err
			}

			// 2. Queue business write
			if err := tx.Set(ctx, businessData); err != nil {
				return err
			}

			if attempts == 1 {
				// Controlled same-callback retry simulation:
				// Concurrent modification alters generation proof in storage between attempts
				contactData.MembershipGeneration = "gen_lost_concurrent"
				nestedErr := db.RunReadwriteTransaction(ctx, func(_ context.Context, tx2 dal.ReadwriteTransaction) error {
					return tx2.Set(ctx, dalrecord.NewRecordWithData(contactKey, contactData))
				})
				require.NoError(t, nestedErr)
				return errors.New("simulated contention retry")
			}
			return nil
		})

		// Second attempt refused with ErrGenerationProofLost
		assert.Equal(t, 2, attempts)
		require.ErrorIs(t, txErr, contract4spaceus.ErrGenerationProofLost)

		// Assert first write was rolled back and zero business writes were committed
		var storedBiz map[string]any
		bizRec := dalrecord.NewRecordWithData(businessKey, &storedBiz)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, bizRec)))
	})
}

func TestBootstrapReservedSpace_ProvenanceAndRollbackProof(t *testing.T) {
	ctx := context.Background()

	t.Run("spoofed client metadata rejected", func(t *testing.T) {
		db := setupTestDB(t)
		const gate = "cm.spoof_gate"
		const spaceID = coretypes.SpaceID("cm_spoof_co")
		const marker = "committed"
		const reservedUID = "spoofuid"

		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:              gate,
			ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
			RequiredSpaceType: coretypes.SpaceTypeCompany,
			RequiredMarker:    marker,
			ReservedRoles:     []string{"cm-system"},
		}))

		// Pre-create user with spoofed Created.Client metadata but no server-owned BootstrapMarker
		spoofedUser := new(dbo4userus.UserDbo)
		spoofedUser.Type = briefs4contactus.ContactTypePerson
		spoofedUser.Names = &person.NameFields{FirstName: "Spoofer"}
		spoofedUser.Gender = "unknown"
		spoofedUser.AgeGroup = "unknown"
		spoofedUser.Status = dbmodels.StatusActive
		spoofedUser.CountryID = with.UnknownCountryID
		spoofedUser.Created.Client.HostOrApp = marker + "@bootstrap" // Spoofed!
		insertRecord(t, db, dbo4userus.NewUserEntryWithDbo(reservedUID, spoofedUser).Record)

		bReq := contract4spaceus.BootstrapReservedSpaceRequest{
			SpaceID:         spaceID,
			Gate:            gate,
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          marker,
			Title:           "CM",
			OwnerUserID:     "legitowner",
			ReservedUserID:  reservedUID,
			SystemContactID: "sys_contact",
			SystemRoles:     []string{"cm-system"},
		}
		_, err := BootstrapReservedSpace(ctx, db, bReq)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrSquatterRejected))
	})

	t.Run("contributor without canonical system contact fails closed with zero writes", func(t *testing.T) {
		db := setupTestDB(t)
		const gate = "cm.missing_canonical_gate"
		const spaceID = coretypes.SpaceID("cm_missing_canon_co")
		const marker = "committed"
		const reservedUID = "syscanon1"

		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:              gate,
			ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
			RequiredSpaceType: coretypes.SpaceTypeCompany,
			RequiredMarker:    marker,
			ReservedRoles:     []string{"cm-system"},
		}))

		// Contributor that returns only an unrelated record
		unrelatedContrib := &unrelatedBootstrapContributor{spaceID: spaceID}
		resetContactusBootstrapContributorForTest()
		RegisterContactusBootstrapContributor(unrelatedContrib)

		bReq := contract4spaceus.BootstrapReservedSpaceRequest{
			SpaceID:         spaceID,
			Gate:            gate,
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          marker,
			Title:           "CM",
			OwnerUserID:     "legitowner",
			ReservedUserID:  reservedUID,
			SystemContactID: "sys_contact",
			SystemRoles:     []string{"cm-system"},
		}
		_, err := BootstrapReservedSpace(ctx, db, bReq)
		require.Error(t, err)

		// Assert all-record atomicity (zero writes)
		spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)))

		userEntry := dbo4userus.NewUserEntry(reservedUID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, userEntry.Record)))

		claimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
		var claim contract4authority.ReservedPrincipalClaim
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(claimKey, &claim))))
	})

	t.Run("first bootstrap extra role from contributor is rejected with zero writes", func(t *testing.T) {
		db := setupTestDB(t)
		const gate = "cm.extra_role_gate"
		const spaceID = coretypes.SpaceID("cm_extra_role_co")
		const marker = "committed"
		const reservedUID = "sysextra1"

		require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
			Gate:              gate,
			ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
			RequiredSpaceType: coretypes.SpaceTypeCompany,
			RequiredMarker:    marker,
			ReservedRoles:     []string{"cm-system"},
		}))

		resetContactusBootstrapContributorForTest()
		extraRoleContrib := &extraRoleBootstrapContributor{roles: []string{"cm-system", "owner"}}
		RegisterContactusBootstrapContributor(extraRoleContrib)

		bReq := contract4spaceus.BootstrapReservedSpaceRequest{
			SpaceID:         spaceID,
			Gate:            gate,
			SpaceType:       coretypes.SpaceTypeCompany,
			Marker:          marker,
			Title:           "CM Extra Role",
			OwnerUserID:     "legitowner",
			ReservedUserID:  reservedUID,
			SystemContactID: "sys_contact",
			SystemRoles:     []string{"cm-system"},
		}
		_, err := BootstrapReservedSpace(ctx, db, bReq)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrReservedSpaceBootstrapInvalid))

		// Assert zero writes across all records
		spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, spaceEntry.Record)), "Space must not be written")

		userEntry := dbo4userus.NewUserEntry(reservedUID)
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, userEntry.Record)), "User must not be written")

		resClaimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
		var resClaim contract4authority.ReservedPrincipalClaim
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(resClaimKey, &resClaim))), "Reserved claim must not be written")

		pClaimKey := contract4authority.PrincipalClaimKey(reservedUID)
		var pClaim struct{ Version int }
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(pClaimKey, &pClaim))), "Principal claim must not be written")

		contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "sys_contact")
		var contact briefs4contactus.ContactBase
		assert.True(t, dalrecord.IsNotFound(db.Get(ctx, dalrecord.NewRecordWithData(contactKey, &contact))), "Contact must not be written")
	})

	t.Run("insertion failure at each bootstrap step rolls back all writes", func(t *testing.T) {
		const gate = "cm.insert_fail_gate"
		const marker = "committed"

		for failIndex := 1; failIndex <= 5; failIndex++ {
			t.Run(fmt.Sprintf("fail_at_insert_%d", failIndex), func(t *testing.T) {
				memDB := setupTestDB(t)
				failingDB := &failingInsertDB{DB: memDB, failOnInsertIndex: failIndex}

				spaceID := coretypes.SpaceID(fmt.Sprintf("cm_fail_co_%d", failIndex))
				reservedUID := fmt.Sprintf("sysfail_%d", failIndex)

				require.NoError(t, contract4spaceus.RegisterSpaceRolePolicy(contract4spaceus.SpaceRolePolicy{
					Gate:              gate + fmt.Sprintf("_%d", failIndex),
					ReservedSpaceIDs:  []coretypes.SpaceID{spaceID},
					RequiredSpaceType: coretypes.SpaceTypeCompany,
					RequiredMarker:    marker,
					ReservedRoles:     []string{"cm-system"},
				}))

				resetContactusBootstrapContributorForTest()
				RegisterContactusBootstrapContributor(&fakeBootstrapContributor{})

				bReq := contract4spaceus.BootstrapReservedSpaceRequest{
					SpaceID:         spaceID,
					Gate:            gate + fmt.Sprintf("_%d", failIndex),
					SpaceType:       coretypes.SpaceTypeCompany,
					Marker:          marker,
					Title:           "CM Fail Test",
					OwnerUserID:     "legitowner",
					ReservedUserID:  reservedUID,
					SystemContactID: "sys_contact",
					SystemRoles:     []string{"cm-system"},
				}

				_, err := BootstrapReservedSpace(ctx, failingDB, bReq)
				require.Error(t, err)
				assert.Contains(t, err.Error(), fmt.Sprintf("injected failure on insert #%d", failIndex))

				// Independently check that Space, User, both Claims, and Contact records remain absent!
				spaceEntry := dbo4spaceus.NewSpaceEntry(spaceID)
				assert.True(t, dalrecord.IsNotFound(memDB.Get(ctx, spaceEntry.Record)), "Space record must be absent")

				userEntry := dbo4userus.NewUserEntry(reservedUID)
				assert.True(t, dalrecord.IsNotFound(memDB.Get(ctx, userEntry.Record)), "User record must be absent")

				resClaimKey := contract4authority.ReservedPrincipalClaimKey(reservedUID)
				var resClaim contract4authority.ReservedPrincipalClaim
				assert.True(t, dalrecord.IsNotFound(memDB.Get(ctx, dalrecord.NewRecordWithData(resClaimKey, &resClaim))), "Reserved claim must be absent")

				pClaimKey := contract4authority.PrincipalClaimKey(reservedUID)
				var pClaim struct{ Version int }
				assert.True(t, dalrecord.IsNotFound(memDB.Get(ctx, dalrecord.NewRecordWithData(pClaimKey, &pClaim))), "Principal claim must be absent")

				contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "sys_contact")
				var contact briefs4contactus.ContactBase
				assert.True(t, dalrecord.IsNotFound(memDB.Get(ctx, dalrecord.NewRecordWithData(contactKey, &contact))), "Contact record must be absent")
			})
		}
	})
}

type unrelatedBootstrapContributor struct {
	spaceID coretypes.SpaceID
}

func (u *unrelatedBootstrapContributor) BuildBootstrapContactRecords(
	spaceID coretypes.SpaceID,
	ownerUserID string,
	reservedUserID string,
	systemContactID string,
	systemRoles []string,
	createdAt time.Time,
) ([]dalrecord.Record, error) {
	// Return a record with a different ID than systemContactID
	unrelatedKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", "unrelated_contact")
	data := &briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			Names:    &person.NameFields{FirstName: "Unrelated"},
			Gender:   "unknown",
			AgeGroup: "unknown",
			UserID:   reservedUserID,
			Roles:    systemRoles,
		},
		Status:               dbmodels.StatusActive,
		MembershipGeneration: "gen1",
		BindingGeneration:    "gen1",
	}
	return []dalrecord.Record{dalrecord.NewRecordWithData(unrelatedKey, data)}, nil
}
