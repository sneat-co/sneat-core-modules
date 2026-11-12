// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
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
)

type mockContributor struct {
	called bool
}

func (m *mockContributor) BuildSpaceCreationRecords(
	spaceID coretypes.SpaceID,
	userSpaceContactID string,
	spaceContactBrief briefs4contactus.ContactBrief,
	createdAt time.Time,
	creatorUserID string,
) ([]dalrecord.Record, error) {
	m.called = true
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", userSpaceContactID)
	contactData := briefs4contactus.ContactBase{
		ContactBrief: spaceContactBrief,
		Status:       dbmodels.StatusActive,
	}
	contactRecord := dalrecord.NewRecordWithData(contactKey, &contactData)
	return []dalrecord.Record{contactRecord}, nil
}

func setupGateOwnerTestContext(t *testing.T, userID string) (facade.ContextWithUser, dal.DB) {
	t.Helper()
	prevContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(&mockContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(prevContributor) })

	db := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntry(userID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderMale
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Sys", LastName: "Principal"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "sneat.app", RemoteAddr: "127.0.0.1"},
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(),
		func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, user.Record)
		}))

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), userID)
	return ctx, db
}

func TestCreationAuthorityGate_GateOwner(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	ctx := facade.WithSneatDB(context.Background(), db)
	userID := "user-gate-owner"

	t.Run("nil reader returns unauthorized", func(t *testing.T) {
		_, err := creationAuthorityGate(ctx, nil, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("gate owner with valid module and gate", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
		}
		withOwner := WithGateOwner(ctx, owner)
		gate, err := creationAuthorityGate(withOwner, db, userID)
		require.NoError(t, err)
		assert.Equal(t, "commitius.group_join", gate)
	})

	t.Run("gate owner creator mismatch", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: "other-user",
		}
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, db, userID)
		assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedCreator)
	})

	t.Run("gate owner module mismatch", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "othermodule",
			CreatorUserIDValue: userID,
		}
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, db, userID)
		assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedModule)
	})

	t.Run("gate owner invalid gate format", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.INVALID GATE WITH SPACES",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
		}
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, db, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("gate owner validator fails", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.staff",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
			Validator: func(ctx context.Context, tx dal.ReadSession) error {
				return errors.New("live authority revoked")
			},
		}
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, db, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	// M1: GateOwner composes AFTER accepted T04 claim/current-principal fence, never bypasses dual/corrupt/reserved checks
	t.Run("M1: GateOwner does not bypass corrupt reserved claim", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
		}
		claimDB := sneatcoretesting.NewMemoryDB()
		corruptClaim := contract4authority.ReservedPrincipalClaim{
			Version: 2, // unsupported version = corrupt
			UID:     userID,
			Gate:    "commitius.group_join",
			Marker:  "cm",
		}
		claimRec := dalrecord.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(userID), &corruptClaim)
		require.NoError(t, claimDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, claimRec)
		}))
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, claimDB, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized, "corrupt claim must fail closed even with GateOwner")
	})

	t.Run("M1: GateOwner does not bypass mismatched reserved claim gate", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
		}
		claimDB := sneatcoretesting.NewMemoryDB()
		reservedClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     userID,
			Gate:    "other.gate",
			Marker:  "cm",
		}
		claimRec := dalrecord.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(userID), &reservedClaim)
		require.NoError(t, claimDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, claimRec)
		}))
		withOwner := WithGateOwner(ctx, owner)
		_, err := creationAuthorityGate(withOwner, claimDB, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("M1: GateOwner does not bypass failing trusted principal VerifyCurrent", func(t *testing.T) {
		claimDB := sneatcoretesting.NewMemoryDB()
		reservedClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     userID,
			Gate:    "commitius.group_join",
			Marker:  "cm",
		}
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{
			Version: 1,
			Gate:    "commitius.group_join",
			Marker:  "cm",
		}
		require.NoError(t, claimDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Set(txCtx, dalrecord.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(userID), &reservedClaim)); err != nil {
				return err
			}
			return tx.Set(txCtx, dalrecord.NewRecordWithData(contract4authority.PrincipalClaimKey(userID), &pClaim))
		}))

		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
			OperationIDValue:   "op-tp-verify-fail",
		}
		withOwner := WithGateOwner(ctx, owner)
		withTP := contract4authority.WithTrustedPrincipal(withOwner, &mockTrustedPrincipal{
			authorityID: userID,
			gate:        "commitius.group_join",
			marker:      "cm",
			verifyErr:   errors.New("verify failed"),
		})
		_, err := creationAuthorityGate(withTP, claimDB, userID)
		assert.ErrorIs(t, err, facade.ErrUnauthorized)
	})

	t.Run("fence gate mismatch with owner gate", func(t *testing.T) {
		owner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: userID,
		}
		claimDB := sneatcoretesting.NewMemoryDB()
		reservedClaim := contract4authority.ReservedPrincipalClaim{
			Version: 1,
			UID:     userID,
			Gate:    "commitius.staff",
			Marker:  "cm",
		}
		pClaim := struct {
			Version int    `firestore:"version" json:"version"`
			Gate    string `firestore:"gate" json:"gate"`
			Marker  string `firestore:"marker" json:"marker"`
		}{
			Version: 1,
			Gate:    "commitius.staff",
			Marker:  "cm",
		}
		require.NoError(t, claimDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Set(txCtx, dalrecord.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(userID), &reservedClaim)); err != nil {
				return err
			}
			return tx.Set(txCtx, dalrecord.NewRecordWithData(contract4authority.PrincipalClaimKey(userID), &pClaim))
		}))

		withOwner := WithGateOwner(ctx, owner)
		withTP := contract4authority.WithTrustedPrincipal(withOwner, &mockTrustedPrincipal{
			authorityID: userID,
			gate:        "commitius.staff",
			marker:      "cm",
		})
		_, err := creationAuthorityGate(withTP, claimDB, userID)
		assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedGate)
	})
}

type mockTrustedPrincipal struct {
	authorityID string
	gate        string
	marker      string
	verifyErr   error
}

func (m *mockTrustedPrincipal) AuthorityID() string { return m.authorityID }
func (m *mockTrustedPrincipal) Gate() string        { return m.gate }
func (m *mockTrustedPrincipal) Marker() string      { return m.marker }
func (m *mockTrustedPrincipal) VerifyCurrent(context.Context, dal.ReadSession) error {
	return m.verifyErr
}

func TestCreateSpace_SystemCreatorNoUserBrief(t *testing.T) {
	sysUID := "sysuid1"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-bootstrap-group-1",
		SystemCreator:      true,
	}
	ctxWithOwner := facade.NewContextWithUserID(WithGateOwner(ctx, gateOwner), sysUID)

	req := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "CommittedMe Peer Group 1",
		RequestID: "req-create-group-1",
	}

	// 1. Initial creation
	res, err := CreateSpace(ctxWithOwner, req)
	require.NoError(t, err)
	require.NotEmpty(t, res.Space.ID)

	// Verify Space record in DB: gate is stamped
	spaceEntry := dbo4spaceus.NewSpaceEntry(res.Space.ID)
	require.NoError(t, db.Get(ctx, spaceEntry.Record))
	assert.Equal(t, "commitius.group_join", spaceEntry.Data.InviteGate)
	assert.Equal(t, sysUID, spaceEntry.Data.CreatedBy)

	// Verify User record in DB: creator brief / spaceIDs writes are OMITTED entirely!
	userEntry := dbo4userus.NewUserEntry(sysUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	brief := userEntry.Data.GetUserSpaceInfoByID(res.Space.ID)
	assert.Nil(t, brief, "system creator must have NO user space brief")
	assert.NotContains(t, userEntry.Data.SpaceIDs, res.Space.ID, "system creator must have NO spaceIDs entry")

	// Verify durable SystemChildReceipt is persisted
	receiptKey := SystemChildReceiptKey(res.Space.ID)
	var receipt SystemChildReceipt
	receiptRec := dalrecord.NewRecordWithData(receiptKey, &receipt)
	require.NoError(t, db.Get(ctx, receiptRec))
	assert.Equal(t, string(res.Space.ID), receipt.SpaceID)
	assert.Equal(t, "commitius.group_join", receipt.Gate)
	assert.Equal(t, "commitius", receipt.Module)
	assert.Equal(t, sysUID, receipt.CreatorUserID)
	assert.Equal(t, "op-bootstrap-group-1", receipt.OperationID)
	assert.Equal(t, "req-create-group-1", receipt.RequestID)

	// 2. Replay with identical gate owner and request ID succeeds
	replayRes, err := CreateSpace(ctxWithOwner, req)
	require.NoError(t, err)
	assert.Equal(t, res.Space.ID, replayRes.Space.ID)

	// Replay must still not have created a user brief
	require.NoError(t, db.Get(ctx, userEntry.Record))
	assert.Nil(t, userEntry.Data.GetUserSpaceInfoByID(res.Space.ID))

	// 3. Replay with wrong gate refuses
	wrongGateOwner := gateOwner
	wrongGateOwner.GateValue = "commitius.staff"
	ctxWrongGate := facade.NewContextWithUserID(WithGateOwner(ctx, wrongGateOwner), sysUID)
	_, err = CreateSpace(ctxWrongGate, req)
	assert.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrMismatchedGate) || errors.Is(err, facade.ErrUnauthorized))

	// 4. Replay with wrong creator refuses
	wrongCreatorOwner := gateOwner
	wrongCreatorOwner.CreatorUserIDValue = "othersys1"
	ctxWrongCreator := facade.NewContextWithUserID(WithGateOwner(ctx, wrongCreatorOwner), "othersys1")
	_, err = CreateSpace(ctxWrongCreator, req)
	assert.Error(t, err)

	// 5. Replay with wrong operation refuses
	wrongOpOwner := gateOwner
	wrongOpOwner.OperationIDValue = "other-operation"
	ctxWrongOp := facade.NewContextWithUserID(WithGateOwner(ctx, wrongOpOwner), sysUID)
	_, err = CreateSpace(ctxWrongOp, req)
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedOperation)

	// 6. Replay with different payload attributes refuses
	diffReq := req
	diffReq.Title = "Different Title Replay"
	_, err = CreateSpace(ctxWithOwner, diffReq)
	assert.ErrorIs(t, err, facade.ErrBadRequest)

	// 7. M5: Replay when creator contact is modified (e.g. status inactive) refuses
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(res.Space.ID, "contactus", "contacts", receipt.CreatorContactID)
	var contact briefs4contactus.ContactBase
	contactRec := dalrecord.NewRecordWithData(contactKey, &contact)
	require.NoError(t, db.Get(ctx, contactRec))
	contact.Status = dbmodels.StatusArchived
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, contactRec)
	}))

	_, err = CreateSpace(ctxWithOwner, req)
	assert.ErrorIs(t, err, facade.ErrUnauthorized, "replay with inactive creator contact must refuse")

	// Restore contact status
	contact.Status = dbmodels.StatusActive
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, contactRec)
	}))

	// 8. Invalid receipt on initial create returns error
	invalidOpOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "", // causes receipt.Validate() to fail
		SystemCreator:      true,
	}
	ctxInvalidOp := facade.NewContextWithUserID(WithGateOwner(ctx, invalidOpOwner), sysUID)
	_, err = CreateSpace(ctxInvalidOp, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Invalid Op Space",
		RequestID: "req-invalid-op-1",
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, contract4spaceus.ErrMismatchedOperation) || strings.Contains(err.Error(), "mismatched operation") || strings.Contains(err.Error(), "invalid system child receipt"))

	// 9. M3: Replay with blank module refuses
	blankModuleOwner := gateOwner
	blankModuleOwner.ModuleValue = ""
	ctxBlankModule := facade.NewContextWithUserID(WithGateOwner(ctx, blankModuleOwner), sysUID)
	_, err = CreateSpace(ctxBlankModule, req)
	assert.Error(t, err, "replay with blank module must refuse")

	// 10. M3: Replay with blank operation refuses
	blankOpOwner := gateOwner
	blankOpOwner.OperationIDValue = ""
	ctxBlankOp := facade.NewContextWithUserID(WithGateOwner(ctx, blankOpOwner), sysUID)
	_, err = CreateSpace(ctxBlankOp, req)
	assert.Error(t, err, "replay with blank operation must refuse")

	// 11. M3: Replay with changed intended parent refuses (M1/M3)
	seedSpace(t, db, "differentparentspace1", "Valid Second Parent", coretypes.SpaceTypeTeam, "", []string{sysUID})
	ctxChangedParent := facade.NewContextWithUserID(WithIntendedParentSpaceID(WithGateOwner(ctx, gateOwner), "differentparentspace1"), sysUID)
	_, err = CreateSpace(ctxChangedParent, req)
	require.Error(t, err, "replay with changed intended parent must refuse")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)

	// 12. M3: Untitled personal space with GateOwner: full receipt/contact verification and replay
	persGate := "commitius.pers_gate"
	persOwner := TrustedGateOwner{
		GateValue:          persGate,
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-pers-create-1",
		SystemCreator:      false,
	}
	ctxPersOwner := facade.NewContextWithUserID(WithGateOwner(ctx, persOwner), sysUID)
	persReq := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypePersonal,
		Title:     "", // untitled
		RequestID: "req-pers-owner-1",
	}

	// 12a. Initial creation through public CreateSpace
	persRes, err := CreateSpace(ctxPersOwner, persReq)
	require.NoError(t, err)
	require.NotEmpty(t, persRes.Space.ID)

	// Verify user brief exists for ordinary creator
	userEntry = dbo4userus.NewUserEntry(sysUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	persBrief := userEntry.Data.GetUserSpaceInfoByID(persRes.Space.ID)
	require.NotNil(t, persBrief, "ordinary creator must have user space brief")

	// 12b. Successful exact replay with same GateOwner and request
	persReplay, err := CreateSpace(ctxPersOwner, persReq)
	require.NoError(t, err)
	assert.Equal(t, persRes.Space.ID, persReplay.Space.ID, "exact replay must return same space ID")

	// 12c. Replay with wrong operation refuses
	wrongPersOpOwner := persOwner
	wrongPersOpOwner.OperationIDValue = "other-pers-op"
	ctxWrongPersOp := facade.NewContextWithUserID(WithGateOwner(ctx, wrongPersOpOwner), sysUID)
	_, err = CreateSpace(ctxWrongPersOp, persReq)
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedOperation, "replay with wrong operation must refuse")

	// 12d. Replay with different request ID refuses
	diffPersReq := persReq
	diffPersReq.RequestID = "other-pers-req"
	_, err = CreateSpace(ctxPersOwner, diffPersReq)
	assert.Error(t, err, "replay with wrong request ID must refuse")

	// 12e. Replay with archived creator contact refuses
	persReceiptKey := SystemChildReceiptKey(persRes.Space.ID)
	var persReceipt SystemChildReceipt
	persReceiptRec := dalrecord.NewRecordWithData(persReceiptKey, &persReceipt)
	require.NoError(t, db.Get(ctx, persReceiptRec))

	persContactKey := dbo4spaceus.NewSpaceModuleItemKey(persRes.Space.ID, "contactus", "contacts", persReceipt.CreatorContactID)
	var persContact briefs4contactus.ContactBase
	persContactRec := dalrecord.NewRecordWithData(persContactKey, &persContact)
	require.NoError(t, db.Get(ctx, persContactRec))
	persContact.Status = dbmodels.StatusArchived
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, persContactRec)
	}))
	_, err = CreateSpace(ctxPersOwner, persReq)
	assert.ErrorIs(t, err, facade.ErrUnauthorized, "replay with archived creator contact must refuse")

	// Restore contact status
	persContact.Status = dbmodels.StatusActive
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, persContactRec)
	}))

	// 12f. Replay with receipt read error (covers create_space:203)
	errTxDB := &receiptReadErrDB{DB: db, targetSpaceID: persRes.Space.ID}
	ctxErrDB := facade.NewContextWithUserID(facade.WithSneatDB(ctxPersOwner, errTxDB), sysUID)
	_, err = CreateSpace(ctxErrDB, persReq)
	require.Error(t, err, "receipt read error must propagate")

	// 12g. Replay with existing space read error (covers create_space:194)
	errSpaceDB := &spaceReadErrDB{DB: db, targetSpaceID: persRes.Space.ID}
	ctxErrSpaceDB := facade.NewContextWithUserID(facade.WithSneatDB(ctxPersOwner, errSpaceDB), sysUID)
	_, err = CreateSpace(ctxErrSpaceDB, persReq)
	require.Error(t, err, "existing space read error must propagate")

	// 12h. Legacy no-owner shortcut preserved: untitled personal request without GateOwner
	persSpaceEntry := dbo4spaceus.NewSpaceEntry(persRes.Space.ID)
	require.NoError(t, db.Get(ctx, persSpaceEntry.Record))
	persSpaceEntry.Data.InviteGate = "" // ungated for legacy shortcut
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, persSpaceEntry.Record)
	}))
	ctxNoOwner := facade.NewContextWithUserID(ctx, sysUID)
	legacyPersReq := dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypePersonal,
		Title: "", // untitled
	}
	legacyPersRes, err := CreateSpace(ctxNoOwner, legacyPersReq)
	require.NoError(t, err, "legacy no-owner untitled personal space shortcut must succeed")
	assert.Equal(t, persRes.Space.ID, legacyPersRes.Space.ID)

	// 12i. Legacy untitled personal space with mismatched gate refuses (covers create_space:186)
	persSpaceEntry.Data.InviteGate = "other.legacy.gate"
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, persSpaceEntry.Record)
	}))
	_, err = CreateSpace(ctxNoOwner, legacyPersReq)
	require.ErrorIs(t, err, facade.ErrUnauthorized, "legacy untitled personal space with mismatched gate must refuse")

	// 12j. Replay with GateOwner where existing personal space has mismatched gate refuses (covers create_space:188)
	_, err = CreateSpace(ctxPersOwner, persReq)
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedGate, "gate owner replay with mismatched gate must refuse")

	// 13. Untitled family space with GateOwner: full creation, replay, error arms, and shared family shortcut
	famGate := "commitius.fam_gate"
	famOwner := TrustedGateOwner{
		GateValue:          famGate,
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-fam-create-1",
		SystemCreator:      false,
	}
	ctxFamOwner := facade.NewContextWithUserID(WithGateOwner(ctx, famOwner), sysUID)
	famReq := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeFamily,
		Title:     "", // untitled
		RequestID: "req-fam-owner-1",
	}

	// 13a. Initial creation through public CreateSpace
	famRes, err := CreateSpace(ctxFamOwner, famReq)
	require.NoError(t, err)
	require.NotEmpty(t, famRes.Space.ID)

	// Verify user brief exists for ordinary creator
	userEntry = dbo4userus.NewUserEntry(sysUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	famBrief := userEntry.Data.GetUserSpaceInfoByID(famRes.Space.ID)
	require.NotNil(t, famBrief, "ordinary creator must have user space brief for family space")

	// 13b. Successful exact replay with same GateOwner and request
	famReplay, err := CreateSpace(ctxFamOwner, famReq)
	require.NoError(t, err)
	assert.Equal(t, famRes.Space.ID, famReplay.Space.ID, "exact family replay must return same space ID")

	// 13c. Replay with wrong operation refuses
	wrongFamOpOwner := famOwner
	wrongFamOpOwner.OperationIDValue = "other-fam-op"
	ctxWrongFamOp := facade.NewContextWithUserID(WithGateOwner(ctx, wrongFamOpOwner), sysUID)
	_, err = CreateSpace(ctxWrongFamOp, famReq)
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedOperation, "family replay with wrong operation must refuse")

	// 13d. Replay with different request ID refuses
	diffFamReq := famReq
	diffFamReq.RequestID = "other-fam-req"
	_, err = CreateSpace(ctxFamOwner, diffFamReq)
	assert.Error(t, err, "family replay with wrong request ID must refuse")

	// 13e. Replay with archived creator contact refuses
	famReceiptKey := SystemChildReceiptKey(famRes.Space.ID)
	var famReceipt SystemChildReceipt
	famReceiptRec := dalrecord.NewRecordWithData(famReceiptKey, &famReceipt)
	require.NoError(t, db.Get(ctx, famReceiptRec))

	famContactKey := dbo4spaceus.NewSpaceModuleItemKey(famRes.Space.ID, "contactus", "contacts", famReceipt.CreatorContactID)
	var famContact briefs4contactus.ContactBase
	famContactRec := dalrecord.NewRecordWithData(famContactKey, &famContact)
	require.NoError(t, db.Get(ctx, famContactRec))
	famContact.Status = dbmodels.StatusArchived
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, famContactRec)
	}))
	_, err = CreateSpace(ctxFamOwner, famReq)
	assert.ErrorIs(t, err, facade.ErrUnauthorized, "family replay with archived creator contact must refuse")

	// Restore contact status
	famContact.Status = dbmodels.StatusActive
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, famContactRec)
	}))

	// 13f. Shared family shortcut: untitled family space without GateOwner returns existing family space
	famSpaceEntry := dbo4spaceus.NewSpaceEntry(famRes.Space.ID)
	require.NoError(t, db.Get(ctx, famSpaceEntry.Record))
	famSpaceEntry.Data.InviteGate = "" // ungated for legacy shortcut
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, famSpaceEntry.Record)
	}))
	ctxNoOwner = facade.NewContextWithUserID(ctx, sysUID)
	legacyFamReq := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeFamily,
		Title:     "",
		RequestID: "req-fam-legacy-shortcut",
	}
	legacyFamRes, err := CreateSpace(ctxNoOwner, legacyFamReq)
	require.NoError(t, err)
	assert.Equal(t, famRes.Space.ID, legacyFamRes.Space.ID, "family shortcut must return existing family space ID")
}

type receiptReadErrDB struct {
	dal.DB
	targetSpaceID coretypes.SpaceID
}

func (d *receiptReadErrDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(txCtx, receiptReadErrTx{ReadwriteTransaction: tx, targetSpaceID: d.targetSpaceID})
	}, opts...)
}

type receiptReadErrTx struct {
	dal.ReadwriteTransaction
	targetSpaceID coretypes.SpaceID
}

func (tx receiptReadErrTx) Get(ctx context.Context, rec dalrecord.Record) error {
	if rec.Key().Equal(SystemChildReceiptKey(tx.targetSpaceID)) {
		return errors.New("simulated receipt read failure")
	}
	return tx.ReadwriteTransaction.Get(ctx, rec)
}

type spaceReadErrDB struct {
	dal.DB
	targetSpaceID coretypes.SpaceID
}

func (d *spaceReadErrDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return d.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return worker(txCtx, spaceReadErrTx{ReadwriteTransaction: tx, targetSpaceID: d.targetSpaceID})
	}, opts...)
}

type spaceReadErrTx struct {
	dal.ReadwriteTransaction
	targetSpaceID coretypes.SpaceID
}

func (tx spaceReadErrTx) Get(ctx context.Context, rec dalrecord.Record) error {
	if rec.Key().Collection() == "spaces" && rec.Key().ID == string(tx.targetSpaceID) {
		return errors.New("simulated space read failure")
	}
	return tx.ReadwriteTransaction.Get(ctx, rec)
}

func TestCreateSpace_OrdinaryGateOwner(t *testing.T) {
	ordUID := "orduid1"
	ctx, db := setupGateOwnerTestContext(t, ordUID)

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: ordUID,
		OperationIDValue:   "op-ord-group-1",
		SystemCreator:      false, // ordinary creator
	}
	ctxWithOwner := facade.NewContextWithUserID(WithGateOwner(ctx, gateOwner), ordUID)

	req := dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Ordinary Gated Space",
		RequestID: "req-create-ord-1",
	}

	// 1. Initial creation
	res, err := CreateSpace(ctxWithOwner, req)
	require.NoError(t, err)
	require.NotEmpty(t, res.Space.ID)

	// Ordinary creator DOES have user brief written
	userEntry := dbo4userus.NewUserEntry(ordUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	brief := userEntry.Data.GetUserSpaceInfoByID(res.Space.ID)
	require.NotNil(t, brief, "ordinary creator must have user space brief")
	assert.Contains(t, userEntry.Data.SpaceIDs, string(res.Space.ID))

	// SystemChildReceipt IS persisted on ALL owner-gated spaces (M5)
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(res.Space.ID), &receipt)))
	assert.Equal(t, string(res.Space.ID), receipt.SpaceID)
	assert.Equal(t, ordUID, receipt.CreatorUserID)

	// Replay succeeds
	replayRes, err := CreateSpace(ctxWithOwner, req)
	require.NoError(t, err)
	assert.Equal(t, res.Space.ID, replayRes.Space.ID)

	// Replay with different attributes fails
	diffOrdReq := req
	diffOrdReq.Title = "Different Ordinary Title"
	_, err = CreateSpace(ctxWithOwner, diffOrdReq)
	assert.ErrorIs(t, err, facade.ErrBadRequest)

	// Ordinary gate owner replay with missing creator in space UserIDs fails validateIdempotentSpaceReplay
	spaceRec := dbo4spaceus.NewSpaceEntry(res.Space.ID)
	require.NoError(t, db.Get(ctx, spaceRec.Record))
	spaceRec.Data.UserIDs = nil
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, spaceRec.Record)
	}))
	_, err = CreateSpace(ctxWithOwner, req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "creator is absent from space userIDs")
}

func TestCreateChildSpace_CrashRecoveryAndReceipt(t *testing.T) {
	sysUID := "syschild1"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	parentGate := "commitius.parent_gate"
	parentID := coretypes.SpaceID("parentcompany1")
	seedSpace(t, db, string(parentID), "CommittedMe Root", coretypes.SpaceTypeCompany, "", []string{sysUID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-child-create-42",
		SystemCreator:      true,
	}

	// 1. Calling CreateChildSpace on opted-in gated parent without authorizer is DENIED (M2)
	childAuthorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		if params.Action == contract4spaceus.WriteActionCreateChildSpace {
			return nil
		}
		return contract4spaceus.ErrGatedWriteDenied
	})
	ctxGatedParent := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, parentGate, nil), sysUID) // denied authorizer

	childReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "System Group Space 1",
		RequestID: "child-req-4242",
	}

	_, err := CreateChildSpace(ctxGatedParent, childReq)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// 2. Calling with authorizer allowing child space creation AND trusted GateOwner creates the child space
	ctxAllowed := facade.NewContextWithUserID(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, childAuthorizer), gateOwner),
		sysUID,
	)

	res, err := CreateChildSpace(ctxAllowed, childReq)
	require.NoError(t, err)
	require.NotEmpty(t, res.Space.ID)
	assert.Equal(t, "System Group Space 1", res.Space.Title)

	// Verify child space in DB
	childEntry := dbo4spaceus.NewSpaceEntry(res.Space.ID)
	require.NoError(t, db.Get(ctx, childEntry.Record))
	assert.Equal(t, string(parentID), childEntry.Data.ParentSpaceID)
	assert.Equal(t, "commitius.group_join", childEntry.Data.InviteGate)

	// Verify user brief was NOT written
	userEntry := dbo4userus.NewUserEntry(sysUID)
	require.NoError(t, db.Get(ctx, userEntry.Record))
	assert.Nil(t, userEntry.Data.GetUserSpaceInfoByID(res.Space.ID))

	// Verify durable receipt
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(res.Space.ID), &receipt)))
	assert.Equal(t, string(parentID), receipt.ParentSpaceID)
	assert.Equal(t, "op-child-create-42", receipt.OperationID)

	// 3. M6: Crash recovery durably binds intended parent AT INITIAL native create.
	// Actual public CreateChildSpace call where Phase 1 commits but Phase 2 linking fails:
	unlinkedReqID := "child-req-crashed-before-link"
	var parentLoadCount int
	p2FaultDB := &mockPhase2DB{
		DB:        db,
		parentKey: parentSpace.Record.Key(),
		onParent: func(record dalrecord.Record) error {
			parentLoadCount++
			if parentLoadCount >= 2 {
				return errors.New("simulated network crash before linking")
			}
			return db.Get(ctx, record)
		},
	}
	p2FaultCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2FaultDB), sysUID)
	crashReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Crashed Before Link Group",
		RequestID: unlinkedReqID,
	}
	_, err = CreateChildSpace(p2FaultCtx, crashReq)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not be linked to parent")

	// Phase one atomically binds the verified parent in both child and receipt.
	childSpaceID := idempotentSpaceID(sysUID, unlinkedReqID)
	unlinkedEntry := dbo4spaceus.NewSpaceEntry(childSpaceID)
	require.NoError(t, db.Get(ctx, unlinkedEntry.Record))
	assert.Equal(t, string(parentID), unlinkedEntry.Data.ParentSpaceID, "verified parent is committed before phase two")

	var unlinkedReceipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(childSpaceID), &unlinkedReceipt)))
	assert.Equal(t, string(parentID), unlinkedReceipt.ParentSpaceID, "receipt durably bound parent at initial create")

	// Attempting recovery with a DIFFERENT parent must REFUSE (M6)
	otherParentID := coretypes.SpaceID("otherparentspace")
	seedSpace(t, db, string(otherParentID), "Other Parent", coretypes.SpaceTypeCompany, "", []string{sysUID})
	wrongParentReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   otherParentID,
		Title:     "Crashed Before Link Group",
		RequestID: unlinkedReqID,
	}
	ctxWrongParent := facade.NewContextWithUserID(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, childAuthorizer), gateOwner),
		sysUID,
	)
	_, err = CreateChildSpace(ctxWrongParent, wrongParentReq)
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "receipt parent") || strings.Contains(err.Error(), "resolves to a child space bound to parent"))

	// Recovery with the SAME parent succeeds and completes the link (M6)
	crashRecoveryReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Crashed Before Link Group",
		RequestID: unlinkedReqID,
	}
	recoveredRes, err := CreateChildSpace(ctxAllowed, crashRecoveryReq)
	require.NoError(t, err)
	assert.Equal(t, childSpaceID, recoveredRes.Space.ID)

	// Readback verifies parent link is now established
	require.NoError(t, db.Get(ctx, unlinkedEntry.Record))
	assert.Equal(t, string(parentID), unlinkedEntry.Data.ParentSpaceID)
}

// retryConflictDB is a manual retry-wrapper contract proof used in unit tests to verify
// rollback and re-execution contract semantics under simulated transaction conflict.
type retryConflictDB struct {
	dal.DB
	afterFirst func()
	attempt    int
}

func (r *retryConflictDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	forced := errors.New("forced native transaction conflict")
	firstErr := r.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		r.attempt++
		if err := worker(txCtx, tx); err != nil {
			return err
		}
		if r.attempt == 1 {
			return forced
		}
		return nil
	}, opts...)
	if !errors.Is(firstErr, forced) {
		return firstErr
	}
	if r.afterFirst != nil {
		r.afterFirst()
	}
	return r.DB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		r.attempt++
		return worker(txCtx, tx)
	}, opts...)
}

// TestCreateChildSpace_NativeRetryParentRevocation provides a manual rollback and contract proof
// verifying that an intervening parent revocation during transaction retry rolls back completely.
// Live native Firestore emulator conflict/retry is tested in gate_owner_firestore_integration_test.go.
func TestCreateChildSpace_NativeRetryParentRevocation(t *testing.T) {
	sysUID := "syschildretry"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	parentGate := "commitius.parent_retry"
	parentID := coretypes.SpaceID("parentretryspace1")
	seedSpace(t, db, string(parentID), "Parent Retry", coretypes.SpaceTypeCompany, "", []string{sysUID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(parentGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-child-create-retry",
		SystemCreator:      true,
	}

	retryDB := &retryConflictDB{
		DB: db,
		afterFirst: func() {
			// Committed intervening parent revocation: remove actor from parent space in real DB!
			parentEntry := dbo4spaceus.NewSpaceEntry(parentID)
			require.NoError(t, db.Get(ctx, parentEntry.Record))
			parentEntry.Data.UserIDs = []string{"otherUserOnly"}
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				return tx.Set(txCtx, parentEntry.Record)
			}))
		},
	}

	ctxRetry := facade.NewContextWithUserID(
		facade.WithSneatDB(WithGateOwner(ctx, gateOwner), retryDB),
		sysUID,
	)

	childReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Child Space Retry",
		RequestID: "child-req-retry-fail",
	}

	_, err := CreateChildSpace(ctxRetry, childReq)
	require.Error(t, err, "CreateChildSpace must fail when parent membership is revoked before retry attempt")
	assert.Contains(t, err.Error(), "creator does not belong to intended parent space")

	// Critical check: failed attempt rolled back, 0 child space, 0 receipt, 0 contact, 0 link!
	assert.Equal(t, 2, retryDB.attempt, "retry DB must have executed exactly 2 attempts")

	childSpaceID := idempotentSpaceID(sysUID, childReq.RequestID)
	childSpace := dbo4spaceus.NewSpaceEntry(childSpaceID)
	err = db.Get(ctx, childSpace.Record)
	assert.True(t, dalrecord.IsNotFound(err), "no child space should be committed after rolled-back attempt")

	receiptKey := SystemChildReceiptKey(childSpaceID)
	var receipt SystemChildReceipt
	err = db.Get(ctx, dalrecord.NewRecordWithData(receiptKey, &receipt))
	assert.True(t, dalrecord.IsNotFound(err), "no receipt should be committed after rolled-back attempt")

	contactKey := dbo4spaceus.NewSpaceModuleItemKey(childSpaceID, "contactus", "contacts", "ru")
	var contact briefs4contactus.ContactBase
	err = db.Get(ctx, dalrecord.NewRecordWithData(contactKey, &contact))
	assert.True(t, dalrecord.IsNotFound(err), "no creator contact should be committed after rolled-back attempt")

	parentReread := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentReread.Record))
	assert.Empty(t, parentReread.Data.ParentSpaceID, "parent space must have no parent link after rolled-back attempt")
}

func TestCreateChildSpace_M1ConflictingParentBindings(t *testing.T) {
	sysUID := "sysm1parents"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	gate := "commitius.parent_m1"
	parentA := coretypes.SpaceID("parentm1a")
	parentB := coretypes.SpaceID("parentm1b")

	seedSpace(t, db, string(parentA), "Parent A", coretypes.SpaceTypeCompany, "", []string{sysUID})
	seedSpace(t, db, string(parentB), "Parent B", coretypes.SpaceTypeCompany, "", []string{sysUID})

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(gate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	for _, pid := range []coretypes.SpaceID{parentA, parentB} {
		pEntry := dbo4spaceus.NewSpaceEntry(pid)
		require.NoError(t, db.Get(ctx, pEntry.Record))
		pEntry.Data.InviteGate = gate
		require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, pEntry.Record)
		}))
	}

	// GateOwner explicitly bound to Parent A
	ownerA := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-m1-conflict",
		ParentSpaceIDValue: string(parentA),
		SystemCreator:      true,
	}

	// 1. CreateChildSpace with Owner A and Request parent B -> REFUSES!
	ctxOwnerA := facade.NewContextWithUserID(WithGateOwner(ctx, ownerA), sysUID)
	childReqB := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentB, // mismatch!
		Title:     "Child of B with Owner A",
		RequestID: "req-m1-child-mismatch",
	}

	_, err := CreateChildSpace(ctxOwnerA, childReqB)
	require.Error(t, err, "CreateChildSpace with conflicting owner parent A and request parent B must refuse")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)

	// Verify no mutations in DB
	childSpaceID := idempotentSpaceID(sysUID, childReqB.RequestID)
	childSpace := dbo4spaceus.NewSpaceEntry(childSpaceID)
	err = db.Get(ctx, childSpace.Record)
	assert.True(t, dalrecord.IsNotFound(err), "no child space should be committed on parent mismatch")

	var receipt SystemChildReceipt
	err = db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(childSpaceID), &receipt))
	assert.True(t, dalrecord.IsNotFound(err), "no receipt should be committed on parent mismatch")

	// 2. Conflicting replay of an existing valid owner-created child space:
	// First, create a valid child space and receipt under parent A with owner A:
	reqValidA := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentA,
		Title:     "Valid Child of A",
		RequestID: "req-m1-valid-child-a",
	}
	resValidA, err := CreateChildSpace(ctxOwnerA, reqValidA)
	require.NoError(t, err)
	require.NotEmpty(t, resValidA.Space.ID)
	validChildID := resValidA.Space.ID

	// Read back and verify valid persisted state before replay attempts
	validChildSpace := dbo4spaceus.NewSpaceEntry(validChildID)
	require.NoError(t, db.Get(ctx, validChildSpace.Record))
	assert.Equal(t, string(parentA), validChildSpace.Data.ParentSpaceID)

	var validReceipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(validChildID), &validReceipt)))
	assert.Equal(t, string(parentA), validReceipt.ParentSpaceID)
	assert.False(t, validReceipt.CreatedAt.IsZero())

	validContactKey := dbo4spaceus.NewSpaceModuleItemKey(validChildID, "contactus", "contacts", validReceipt.CreatorContactID)
	var validContact briefs4contactus.ContactBase
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(validContactKey, &validContact)))
	assert.Equal(t, dbmodels.StatusActive, validContact.Status)

	// 2a. Replay the same request via CreateChildSpace with conflicting request parent B -> REFUSES!
	conflictingChildReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentB, // conflicting parent!
		Title:     "Valid Child of A",
		RequestID: reqValidA.RequestID,
	}
	_, err = CreateChildSpace(ctxOwnerA, conflictingChildReq)
	require.Error(t, err, "CreateChildSpace replay with conflicting request parent B must refuse")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)

	// 2b. Replay the same request via CreateSpace with conflicting context parent B and Owner parent A -> REFUSES!
	ctxReplayMismatch := facade.NewContextWithUserID(
		WithIntendedParentSpaceID(WithGateOwner(ctx, ownerA), string(parentB)),
		sysUID,
	)
	_, err = CreateSpace(ctxReplayMismatch, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Space Replay Mismatch",
		RequestID: reqValidA.RequestID,
	})
	require.Error(t, err, "CreateSpace replay with conflicting context parent B and owner parent A must refuse")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)

	// 2c. Assert persisted child, receipt, contact, and parent links remain UNCHANGED after both conflicting replays
	rereadChild := dbo4spaceus.NewSpaceEntry(validChildID)
	require.NoError(t, db.Get(ctx, rereadChild.Record))
	assert.Equal(t, string(parentA), rereadChild.Data.ParentSpaceID, "child space parent link must remain parent A")

	var rereadReceipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(validChildID), &rereadReceipt)))
	assert.Equal(t, string(parentA), rereadReceipt.ParentSpaceID, "receipt parent must remain parent A")
	assert.Equal(t, validReceipt.CreatedAt, rereadReceipt.CreatedAt, "receipt timestamp must not change")

	var rereadContact briefs4contactus.ContactBase
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(validContactKey, &rereadContact)))
	assert.Equal(t, validContact.Status, rereadContact.Status, "creator contact must remain unchanged")

	parentAReread := dbo4spaceus.NewSpaceEntry(parentA)
	require.NoError(t, db.Get(ctx, parentAReread.Record))
	assert.Empty(t, parentAReread.Data.ParentSpaceID)

	parentBReread := dbo4spaceus.NewSpaceEntry(parentB)
	require.NoError(t, db.Get(ctx, parentBReread.Record))
	assert.Empty(t, parentBReread.Data.ParentSpaceID)
}

func TestCreateChildSpace_InheritsParentModules(t *testing.T) {
	sysUID := "syschildmodules"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	parentGate := "commitius.parent_modules"
	parentID := coretypes.SpaceID("parentmodspace1")
	seedSpace(t, db, string(parentID), "Parent Modules", coretypes.SpaceTypeCompany, "", []string{sysUID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	parentSpace.Data.Modules = []string{"contactus", "taskus", "custommod"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	require.NoError(t, contract4spaceus.OptInGateWritePolicy(parentGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-child-inherit-modules",
		SystemCreator:      true,
	}

	p2ModDB := &mockPhase2DB{
		DB: db,
		beforePhase2: func() error {
			// Genuinely commit a modified parent module set to the DB between Phase 1 (create) and Phase 2 (link)
			return db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				pEntry := dbo4spaceus.NewSpaceEntry(parentID)
				if err := tx.Get(txCtx, pEntry.Record); err != nil {
					return err
				}
				pEntry.Data.Modules = append(pEntry.Data.Modules, "newlivemod")
				return tx.Set(txCtx, pEntry.Record)
			})
		},
	}
	ctxOwner := facade.NewContextWithUserID(facade.WithSneatDB(WithGateOwner(ctx, gateOwner), p2ModDB), sysUID)

	childReq := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Child Space Modules",
		RequestID: "child-req-inherit-modules",
	}

	res, err := CreateChildSpace(ctxOwner, childReq)
	require.NoError(t, err)
	require.NotEmpty(t, res.Space.ID)

	// Verify child space inherited all parent modules including the newly committed module
	childSpace := dbo4spaceus.NewSpaceEntry(res.Space.ID)
	require.NoError(t, db.Get(ctx, childSpace.Record))
	assert.Subset(t, childSpace.Data.Modules, []string{"contactus", "taskus", "custommod", "newlivemod"})
	assert.Contains(t, childSpace.Data.Modules, "newlivemod", "child space must reflect CURRENT parent modules committed between Phase 1 and Phase 2")
}

func TestCreateSpace_SolCoverageGroup3And4(t *testing.T) {
	sysUID := "syssol34"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	// 1. Group 3: GateOwner with empty gate (authority_creation:106)
	emptyGateOwner := TrustedGateOwner{
		GateValue:          "",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op1",
		SystemCreator:      true,
	}
	ctxEmptyGate := facade.NewContextWithUserID(WithGateOwner(ctx, emptyGateOwner), sysUID)
	_, err := CreateSpace(ctxEmptyGate, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Empty Gate Space",
		RequestID: "req-empty-gate",
	})
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedGate)

	// 2. Group 3: GateOwner with empty RequestID (create_space:137)
	validOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op1",
		SystemCreator:      true,
	}
	ctxValidOwner := facade.NewContextWithUserID(WithGateOwner(ctx, validOwner), sysUID)
	_, err = CreateSpace(ctxValidOwner, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Missing RequestID Space",
		RequestID: "",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "requestId is required")

	// 3. Group 4: intended parent where creator does not belong to userIDs (create_space:158)
	parentID := coretypes.SpaceID("parentnocreator")
	seedSpace(t, db, string(parentID), "Parent Without Creator", coretypes.SpaceTypeTeam, "", []string{"otherUserOnly"})
	ctxParentNoCreator := facade.NewContextWithUserID(WithIntendedParentSpaceID(WithGateOwner(ctx, validOwner), string(parentID)), sysUID)
	_, err = CreateSpace(ctxParentNoCreator, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Child Of Excluded Parent",
		RequestID: "req-child-excluded",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "creator does not belong to intended parent space")

	// 4. Line 381: dynamic GateOwner whose OperationID becomes empty on second call
	changingOwner := &changingOperationGateOwner{
		TrustedGateOwner: validOwner,
	}
	ctxChangingOwner := facade.NewContextWithUserID(WithGateOwner(ctx, changingOwner), sysUID)
	_, err = CreateSpace(ctxChangingOwner, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Changing Owner Space",
		RequestID: "req-changing-owner",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid system child receipt")
}

type changingOperationGateOwner struct {
	TrustedGateOwner
	calls int
}

func (c *changingOperationGateOwner) OperationID() string {
	c.calls++
	if c.calls > 1 {
		return ""
	}
	return c.TrustedGateOwner.OperationID()
}

func TestCreateSpace_AdapterContractFaultParentNotExists(t *testing.T) {
	sysUID := "syscontract151"
	ctx, db := setupGateOwnerTestContext(t, sysUID)
	parentID := coretypes.SpaceID("contractparent151")
	parentKey := dalrecord.NewKeyWithID("spaces", string(parentID))

	pDB := &mockPhase2DB{
		DB:        db,
		parentKey: parentKey,
		onParent: func(record dalrecord.Record) error {
			record.SetError(dalrecord.ErrRecordNotFound)
			return nil
		},
	}
	owner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-contract-151",
		SystemCreator:      true,
	}
	ctxFault := facade.NewContextWithUserID(
		WithIntendedParentSpaceID(WithGateOwner(facade.WithSneatDB(ctx, pDB), owner), string(parentID)),
		sysUID,
	)
	_, err := CreateSpace(ctxFault, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Contract Fault Space",
		RequestID: "req-contract-151",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "intended parent space not found")
}

func TestCreateSpace_IntendedParentReadError(t *testing.T) {
	sysUID := "sysparenterr1"
	ctx, db := setupGateOwnerTestContext(t, sysUID)
	parentID := coretypes.SpaceID("parenterrspace")
	parentKey := dalrecord.NewKeyWithID("spaces", string(parentID))

	pDB := &mockPhase2DB{
		DB:        db,
		parentKey: parentKey,
		onParent: func(record dalrecord.Record) error {
			return errors.New("simulated parent db read failure")
		},
	}
	owner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-parent-read-err",
		SystemCreator:      true,
	}
	ctxErr := facade.NewContextWithUserID(
		WithIntendedParentSpaceID(WithGateOwner(facade.WithSneatDB(ctx, pDB), owner), string(parentID)),
		sysUID,
	)
	_, err := CreateSpace(ctxErr, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Parent Error Space",
		RequestID: "req-parent-err-1",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load intended parent space")
}

func TestCreateSpace_IntendedParentGatedWriteDenied(t *testing.T) {
	sysUID := "sysparentdeny1"
	ctx, db := setupGateOwnerTestContext(t, sysUID)
	parentID := coretypes.SpaceID("parentdenyspace")
	parentGate := "commitius.parent_deny_gate"
	seedSpaceWithGate(t, db, string(parentID), "Parent Deny Space", coretypes.SpaceTypeCompany, parentGate, []string{sysUID})

	denyingAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return contract4spaceus.ErrGatedWriteDenied
	})
	owner := TrustedGateOwner{
		GateValue:          parentGate,
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-parent-deny",
		SystemCreator:      true,
	}
	ctxDeny := facade.NewContextWithUserID(
		WithIntendedParentSpaceID(WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, denyingAuth), owner), string(parentID)),
		sysUID,
	)
	_, err := CreateSpace(ctxDeny, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Parent Denied Child Space",
		RequestID: "req-parent-deny-1",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
}

func TestCreateChildSpace_EdgeCases(t *testing.T) {
	sysUID := "sysedge1"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	parentGate := "commitius.parent_edge"
	parentID := coretypes.SpaceID("edgeparent1")
	seedSpace(t, db, string(parentID), "Edge Parent", coretypes.SpaceTypeCompany, "", []string{sysUID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-child-edge",
		SystemCreator:      true,
	}
	childAuthorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	ctxAllowed := facade.NewContextWithUserID(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, childAuthorizer), gateOwner),
		sysUID,
	)

	t.Run("phase 1 parent not found returns err", func(t *testing.T) {
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   coretypes.SpaceID("nonexistentparent1"),
			Title:     "Child Space",
			RequestID: "req-edge-p1-notfound",
		}
		_, err := CreateChildSpace(ctxAllowed, req)
		require.Error(t, err)
	})

	t.Run("phase 1 parent record does not exist returns not found", func(t *testing.T) {
		emptyDB := &mockEmptyParentReadDB{DB: db}
		emptyCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, emptyDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p1-noexist",
		}
		_, err := CreateChildSpace(emptyCtx, req)
		require.Error(t, err)
	})

	t.Run("phase 2 parent reload error", func(t *testing.T) {
		var getCount int
		p2FailDB := &mockPhase2DB{
			DB:        db,
			parentKey: parentSpace.Record.Key(),
			onParent: func(record dalrecord.Record) error {
				getCount++
				if getCount >= 2 {
					return errors.New("reload error")
				}
				return db.Get(ctx, record)
			},
		}
		p2FailCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2FailDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-reload-fail",
		}
		_, err := CreateChildSpace(p2FailCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to reload parent space")
	})

	t.Run("phase 2 parent became a child space", func(t *testing.T) {
		p2ChildDB := &mockPhase2DB{
			DB:        db,
			parentKey: parentSpace.Record.Key(),
			onParent: func(record dalrecord.Record) error {
				if err := db.Get(ctx, record); err != nil {
					return err
				}
				if se, ok := record.Data().(*dbo4spaceus.SpaceDbo); ok {
					se.ParentSpaceID = "grandparent-space"
				}
				return nil
			},
		}
		p2ChildCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2ChildDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-became-child",
		}
		_, err := CreateChildSpace(p2ChildCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot create a child space under a space that is itself a child")
	})

	t.Run("phase 2 gated write rejected", func(t *testing.T) {
		var callCount int
		twoPhaseAuth := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			callCount++
			if callCount < 3 {
				return nil
			}
			return contract4spaceus.ErrGatedWriteDenied
		})
		twoPhaseCtx := facade.NewContextWithUserID(
			WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, twoPhaseAuth), gateOwner),
			sysUID,
		)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-gated-write-reject",
		}
		_, err := CreateChildSpace(twoPhaseCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})

	t.Run("phase 2 receipt read error", func(t *testing.T) {
		p2ReceiptErrDB := &mockPhase2DB{
			DB: db,
			onReceipt: func(record dalrecord.Record) error {
				return errors.New("simulated receipt read error")
			},
		}
		p2ReceiptErrCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2ReceiptErrDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-receipt-read-err",
		}
		_, err := CreateChildSpace(p2ReceiptErrCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to get system child receipt")
	})

	t.Run("phase 2 system child missing receipt", func(t *testing.T) {
		p2MissingReceiptDB := &mockPhase2DB{
			DB: db,
			onReceipt: func(record dalrecord.Record) error {
				return dalrecord.ErrRecordNotFound
			},
		}
		p2MissingReceiptCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2MissingReceiptDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-missing-receipt",
		}
		_, err := CreateChildSpace(p2MissingReceiptCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing required system child receipt")
	})

	t.Run("phase 2 invalid receipt data", func(t *testing.T) {
		p2InvalidReceiptDB := &mockPhase2DB{
			DB: db,
			onReceipt: func(record dalrecord.Record) error {
				if r, ok := record.Data().(*SystemChildReceipt); ok {
					r.Version = 99
				}
				return nil
			},
		}
		p2InvalidReceiptCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2InvalidReceiptDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-invalid-receipt",
		}
		_, err := CreateChildSpace(p2InvalidReceiptCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid system child receipt")
	})

	t.Run("phase 2 parent user removed", func(t *testing.T) {
		p2UserRemovedDB := &mockPhase2DB{
			DB:         db,
			parentKey:  parentSpace.Record.Key(),
			onlyPhase2: true,
			onParent: func(record dalrecord.Record) error {
				if err := db.Get(ctx, record); err != nil {
					return err
				}
				if se, ok := record.Data().(*dbo4spaceus.SpaceDbo); ok {
					se.UserIDs = []string{"otherUserOnly"}
				}
				return nil
			},
		}
		p2UserRemovedCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2UserRemovedDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-user-removed",
		}
		_, err := CreateChildSpace(p2UserRemovedCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "you do not belong to the SpaceIDs")
	})

	t.Run("phase 2 parent became child space", func(t *testing.T) {
		p2ParentChildDB := &mockPhase2DB{
			DB:         db,
			parentKey:  parentSpace.Record.Key(),
			onlyPhase2: true,
			onParent: func(record dalrecord.Record) error {
				if err := db.Get(ctx, record); err != nil {
					return err
				}
				if se, ok := record.Data().(*dbo4spaceus.SpaceDbo); ok {
					se.ParentSpaceID = "grandparent"
				}
				return nil
			},
		}
		p2ParentChildCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2ParentChildDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-parent-became-child",
		}
		_, err := CreateChildSpace(p2ParentChildCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot create a child space under a space that is itself a child")
	})

	t.Run("phase 2 gate owner validator callback error", func(t *testing.T) {
		var txCount int
		p2PrincipalRevokedOwner := TrustedGateOwner{
			GateValue:          "commitius.group_join",
			ModuleValue:        "commitius",
			CreatorUserIDValue: sysUID,
			OperationIDValue:   "op-child-edge",
			SystemCreator:      true,
			Validator: func(ctx context.Context, tx dal.ReadSession) error {
				txCount++
				if txCount > 1 {
					return errors.New("validator callback error in phase 2")
				}
				return nil
			},
		}
		p2PrincipalRevokedCtx := facade.NewContextWithUserID(
			WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, childAuthorizer), p2PrincipalRevokedOwner),
			sysUID,
		)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-validator-err",
		}
		_, err := CreateChildSpace(p2PrincipalRevokedCtx, req)
		require.Error(t, err)
	})

	t.Run("phase 2 receipt parent mismatch", func(t *testing.T) {
		p2DiffReceiptDB := &mockPhase2DB{
			DB: db,
			onReceipt: func(record dalrecord.Record) error {
				if err := db.Get(ctx, record); err != nil {
					return err
				}
				if r, ok := record.Data().(*SystemChildReceipt); ok {
					r.ParentSpaceID = "diffparent1"
				}
				return nil
			},
		}
		p2DiffReceiptCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2DiffReceiptDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-diff-receipt-parent",
		}
		_, err := CreateChildSpace(p2DiffReceiptCtx, req)
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)
		assert.Contains(t, err.Error(), "receipt parent")
	})

	t.Run("phase 2 adapter contract fault parent not exists", func(t *testing.T) {
		p2NotExistsDB := &mockPhase2DB{
			DB:         db,
			parentKey:  parentSpace.Record.Key(),
			onlyPhase2: true,
			onParent: func(record dalrecord.Record) error {
				record.SetError(dalrecord.ErrRecordNotFound)
				return nil
			},
		}
		p2NotExistsCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxAllowed, p2NotExistsDB), sysUID)
		req := dto4spaceus.CreateChildSpaceRequest{
			SpaceID:   parentID,
			Title:     "Child Space",
			RequestID: "req-edge-p2-not-exists",
		}
		_, err := CreateChildSpace(p2NotExistsCtx, req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "parent space not found")
	})
}

type committedRevocationTP struct {
	authorityID string
	gate        string
	marker      string
}

func (c *committedRevocationTP) AuthorityID() string { return c.authorityID }
func (c *committedRevocationTP) Gate() string        { return c.gate }
func (c *committedRevocationTP) Marker() string      { return c.marker }
func (c *committedRevocationTP) VerifyCurrent(vCtx context.Context, reader dal.ReadSession) error {
	var claim contract4authority.ReservedPrincipalClaim
	rec := dalrecord.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(c.authorityID), &claim)
	if err := reader.Get(vCtx, rec); err != nil {
		return err
	}
	if claim.Version != 1 || claim.MembershipGeneration != "gen-1" {
		return contract4authority.ErrTrustedPrincipalDenied
	}
	return nil
}

func TestCreateChildSpace_Phase2CommittedAuthorityRevocation(t *testing.T) {
	sysUID := "sysp2revoked"
	ctx, db := setupGateOwnerTestContext(t, sysUID)

	parentGate := "commitius.p2_revoked"
	parentID := coretypes.SpaceID("p2revparent")
	seedSpace(t, db, string(parentID), "P2 Revocation Parent", coretypes.SpaceTypeCompany, "", []string{sysUID})
	parentSpace := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentSpace.Record))
	parentSpace.Data.InviteGate = parentGate
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, parentSpace.Record)
	}))
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(parentGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil
		},
	)))

	reservedClaimKey := contract4authority.ReservedPrincipalClaimKey(sysUID)
	reservedClaim := contract4authority.ReservedPrincipalClaim{
		Version:              1,
		UID:                  sysUID,
		SpaceID:              string(parentID),
		Gate:                 "commitius.group_join",
		Marker:               "cm",
		Role:                 "system",
		MembershipGeneration: "gen-1",
		BindingGeneration:    "bgen-1",
	}
	principalClaimKey := contract4authority.PrincipalClaimKey(sysUID)
	pClaim := struct {
		Version int    `firestore:"version" json:"version"`
		Gate    string `firestore:"gate" json:"gate"`
		Marker  string `firestore:"marker" json:"marker"`
	}{
		Version: 1,
		Gate:    "commitius.group_join",
		Marker:  "cm",
	}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(txCtx, dalrecord.NewRecordWithData(reservedClaimKey, &reservedClaim)); err != nil {
			return err
		}
		return tx.Set(txCtx, dalrecord.NewRecordWithData(principalClaimKey, &pClaim))
	}))

	gateOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: sysUID,
		OperationIDValue:   "op-child-p2-revocation",
		ParentSpaceIDValue: string(parentID),
		SystemCreator:      true,
	}

	p2RevokeDB := &mockPhase2DB{
		DB: db,
		beforePhase2: func() error {
			// Commit a real authority/generation revocation to the DB between Phase 1 and Phase 2!
			return db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
				revokedClaim := reservedClaim
				revokedClaim.Version = 0
				revokedClaim.MembershipGeneration = "gen-revoked"
				return tx.Set(txCtx, dalrecord.NewRecordWithData(reservedClaimKey, &revokedClaim))
			})
		},
	}

	childAuthorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		return nil
	})
	tp := &committedRevocationTP{
		authorityID: sysUID,
		gate:        "commitius.group_join",
		marker:      "cm",
	}
	ctxWithTP := contract4authority.WithTrustedPrincipal(
		WithGateOwner(contract4spaceus.WithOptedInGate(ctx, parentGate, childAuthorizer), gateOwner),
		tp,
	)
	p2RevokeCtx := facade.NewContextWithUserID(facade.WithSneatDB(ctxWithTP, p2RevokeDB), sysUID)

	req := dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Child Space P2 Revocation",
		RequestID: "req-p2-committed-revocation",
	}

	_, err := CreateChildSpace(p2RevokeCtx, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// First-phase child space is honestly retained in DB
	childSpaceID := idempotentSpaceID(sysUID, req.RequestID)
	childSpace := dbo4spaceus.NewSpaceEntry(childSpaceID)
	require.NoError(t, db.Get(ctx, childSpace.Record))
	assert.Equal(t, childSpaceID, childSpace.ID)

	// First-phase receipt is honestly retained in DB
	var receipt SystemChildReceipt
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(SystemChildReceiptKey(childSpaceID), &receipt)))
	assert.Equal(t, string(parentID), receipt.ParentSpaceID)
	assert.Equal(t, sysUID, receipt.CreatorUserID)

	// First-phase contact is retained
	contactKey := dbo4spaceus.NewSpaceModuleItemKey(childSpaceID, "contactus", "contacts", receipt.CreatorContactID)
	var contact briefs4contactus.ContactBase
	require.NoError(t, db.Get(ctx, dalrecord.NewRecordWithData(contactKey, &contact)))
	assert.Equal(t, dbmodels.StatusActive, contact.Status)

	// Revocation refuses phase two, while the previously authorized phase-one
	// parent binding remains immutable alongside its receipt.
	assert.Equal(t, string(parentID), childSpace.Data.ParentSpaceID, "phase-two refusal preserves the authorized first-phase parent")

	// Parent space must NOT have child link / remains unchanged
	parentReread := dbo4spaceus.NewSpaceEntry(parentID)
	require.NoError(t, db.Get(ctx, parentReread.Record))
	assert.Empty(t, parentReread.Data.ParentSpaceID)
}

type mockEmptyParentReadTx struct {
	dal.ReadTransaction
}

func (m *mockEmptyParentReadTx) Get(ctx context.Context, record dalrecord.Record) error {
	record.SetError(dalrecord.ErrRecordNotFound)
	return nil
}

type mockEmptyParentReadDB struct {
	dal.DB
}

func (m *mockEmptyParentReadDB) RunReadonlyTransaction(ctx context.Context, f dal.ROTxWorker, options ...dal.TransactionOption) error {
	return m.DB.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
		return f(ctx, &mockEmptyParentReadTx{ReadTransaction: tx})
	}, options...)
}

type mockPhase2Tx struct {
	dal.ReadwriteTransaction
	parentKey *dalrecord.Key
	onParent  func(record dalrecord.Record) error
	onReceipt func(record dalrecord.Record) error
}

func (m *mockPhase2Tx) Get(ctx context.Context, record dalrecord.Record) error {
	if m.parentKey != nil && record.Key().String() == m.parentKey.String() {
		if m.onParent != nil {
			return m.onParent(record)
		}
	}
	if _, ok := record.Data().(*SystemChildReceipt); ok {
		if m.onReceipt != nil {
			return m.onReceipt(record)
		}
	}
	return m.ReadwriteTransaction.Get(ctx, record)
}

type mockPhase2DB struct {
	dal.DB
	parentKey    *dalrecord.Key
	onParent     func(record dalrecord.Record) error
	onReceipt    func(record dalrecord.Record) error
	onlyPhase2   bool
	txCount      int
	beforePhase2 func() error
}

func (m *mockPhase2DB) RunReadwriteTransaction(ctx context.Context, f dal.RWTxWorker, options ...dal.TransactionOption) error {
	m.txCount++
	currentTx := m.txCount
	if currentTx == 2 && m.beforePhase2 != nil {
		if err := m.beforePhase2(); err != nil {
			return err
		}
	}
	return m.DB.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return f(ctx, &mockPhase2Tx{
			ReadwriteTransaction: tx,
			parentKey:            m.parentKey,
			onParent: func(record dalrecord.Record) error {
				if m.onlyPhase2 && currentTx <= 1 {
					return tx.Get(ctx, record)
				}
				if m.onParent != nil {
					return m.onParent(record)
				}
				return tx.Get(ctx, record)
			},
			onReceipt: m.onReceipt,
		})
	}, options...)
}
