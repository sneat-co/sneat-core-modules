// Copyright 2026 Sneat.app

package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

func TestSystemChildReceipt_Validate(t *testing.T) {
	var nilReceipt *SystemChildReceipt
	assert.Error(t, nilReceipt.Validate())

	valid := SystemChildReceipt{
		Version:          1,
		SpaceID:          "sp1",
		Gate:             "commitius.group_join",
		Module:           "commitius",
		CreatorUserID:    "system-uid",
		CreatorContactID: "contact-1",
		OperationID:      "op-1",
		RequestID:        "req-1",
		CreatedAt:        time.Now(),
	}
	assert.NoError(t, valid.Validate())

	badVersion := valid
	badVersion.Version = 2
	assert.Error(t, badVersion.Validate())

	noSpace := valid
	noSpace.SpaceID = ""
	assert.Error(t, noSpace.Validate())

	noGate := valid
	noGate.Gate = ""
	assert.Error(t, noGate.Validate())

	noModule := valid
	noModule.Module = ""
	assert.Error(t, noModule.Validate())

	noCreator := valid
	noCreator.CreatorUserID = ""
	assert.Error(t, noCreator.Validate())

	noContact := valid
	noContact.CreatorContactID = ""
	assert.Error(t, noContact.Validate())

	noOp := valid
	noOp.OperationID = ""
	assert.Error(t, noOp.Validate())

	noReq := valid
	noReq.RequestID = ""
	assert.Error(t, noReq.Validate())

	noCreatedAt := valid
	noCreatedAt.CreatedAt = time.Time{}
	assert.Error(t, noCreatedAt.Validate())
}

func TestValidateSystemChildReceiptReplay(t *testing.T) {
	ctx := context.Background()
	sid := coretypes.SpaceID("spchild1")
	spaceEntry := dbo4spaceus.NewSpaceEntry(sid)
	spaceEntry.Data = &dbo4spaceus.SpaceDbo{
		InviteGate: "commitius.group_join",
		SpaceBrief: dbo4spaceus.SpaceBrief{
			Type:   coretypes.SpaceTypeTeam,
			Title:  "Peer Group 1",
			Status: dbmodels.StatusActive,
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{
				CreatedAt: time.Now(),
			},
		},
	}
	spaceEntry.Data.IncreaseVersion(time.Now(), "sysuid1")
	spaceEntry.Data.CreatedBy = "sysuid1"
	spaceEntry.Data.UserIDs = []string{"sysuid1"}

	receipt := &SystemChildReceipt{
		Version:          1,
		SpaceID:          string(sid),
		Module:           "commitius",
		Gate:             "commitius.group_join",
		CreatorUserID:    "sysuid1",
		CreatorContactID: "contactsys1",
		OperationID:      "op-peer-1",
		RequestID:        "req-create-1",
		CreatedAt:        time.Now(),
	}

	contactKey := dbo4spaceus.NewSpaceModuleItemKey(sid, "contactus", "contacts", "contactsys1")
	creatorContact := briefs4contactus.ContactBase{
		ContactBrief: briefs4contactus.ContactBrief{
			Type:     briefs4contactus.ContactTypePerson,
			UserID:   "sysuid1",
			Names:    &person.NameFields{FirstName: "System", LastName: "User"},
			Gender:   dbmodels.GenderMale,
			AgeGroup: dbmodels.AgeGroupAdult,
			Roles:    []string{const4contactus.SpaceMemberRoleOwner, const4contactus.SpaceMemberRoleMember},
		},
		Status: dbmodels.StatusActive,
	}

	db := sneatcoretesting.NewMemoryDB()
	receiptRec := dalrecord.NewRecordWithData(SystemChildReceiptKey(sid), receipt)
	contactRec := dalrecord.NewRecordWithData(contactKey, &creatorContact)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(txCtx, receiptRec); err != nil {
			return err
		}
		return tx.Insert(txCtx, contactRec)
	}))

	// 1. Success matching replay
	res, err := ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	require.NoError(t, err)
	assert.Equal(t, receipt.SpaceID, res.SpaceID)

	// 2. Nil session
	_, err = ValidateSystemChildReceiptReplay(ctx, nil, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 3. Missing receipt
	missingDB := sneatcoretesting.NewMemoryDB()
	_, err = ValidateSystemChildReceiptReplay(ctx, missingDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 4. Mismatched module
	_, err = ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "commitius.group_join", "othermodule", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedModule)

	// 5. Mismatched gate
	_, err = ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "other.gate", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedGate)

	// Mismatched gate on space itself
	badSpaceGate := dbo4spaceus.NewSpaceEntry(sid)
	badSpaceGate.Data = &dbo4spaceus.SpaceDbo{
		InviteGate: "mismatched.gate",
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Gated", Status: dbmodels.StatusActive},
	}
	badSpaceGate.Data.CreatedBy = "sysuid1"
	badSpaceGate.Data.UserIDs = []string{"sysuid1"}
	_, err = ValidateSystemChildReceiptReplay(ctx, db, badSpaceGate, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedGate)

	// 6. Mismatched creator
	_, err = ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "commitius.group_join", "commitius", "wrong-user", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedCreator)

	// Mismatched creator on space createdBy
	badSpaceCreator := dbo4spaceus.NewSpaceEntry(sid)
	badSpaceCreator.Data = &dbo4spaceus.SpaceDbo{
		InviteGate: "commitius.group_join",
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Creator", Status: dbmodels.StatusActive},
	}
	badSpaceCreator.Data.CreatedBy = "other-creator"
	badSpaceCreator.Data.UserIDs = []string{"sysuid1"}
	_, err = ValidateSystemChildReceiptReplay(ctx, db, badSpaceCreator, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedCreator)

	// 7. Mismatched operation
	_, err = ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "wrong-operation", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedOperation)

	// 8. Mismatched request ID
	_, err = ValidateSystemChildReceiptReplay(ctx, db, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "wrong-request")
	assert.ErrorIs(t, err, facade.ErrBadRequest)

	// 9. Creator contact not owner
	notOwnerContact := creatorContact
	notOwnerContact.Roles = []string{const4contactus.SpaceMemberRoleMember}
	notOwnerDB := sneatcoretesting.NewMemoryDB()
	require.NoError(t, notOwnerDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(txCtx, receiptRec); err != nil {
			return err
		}
		return tx.Insert(txCtx, dalrecord.NewRecordWithData(contactKey, &notOwnerContact))
	}))
	_, err = ValidateSystemChildReceiptReplay(ctx, notOwnerDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 10. Creator contact inactive
	inactiveContact := creatorContact
	inactiveContact.Status = dbmodels.StatusArchived
	inactiveDB := sneatcoretesting.NewMemoryDB()
	require.NoError(t, inactiveDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(txCtx, receiptRec); err != nil {
			return err
		}
		return tx.Insert(txCtx, dalrecord.NewRecordWithData(contactKey, &inactiveContact))
	}))
	_, err = ValidateSystemChildReceiptReplay(ctx, inactiveDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 11. Creator contact wrong user
	wrongUserContact := creatorContact
	wrongUserContact.UserID = "otheruid1"
	wrongUserDB := sneatcoretesting.NewMemoryDB()
	require.NoError(t, wrongUserDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Insert(txCtx, receiptRec); err != nil {
			return err
		}
		return tx.Insert(txCtx, dalrecord.NewRecordWithData(contactKey, &wrongUserContact))
	}))
	_, err = ValidateSystemChildReceiptReplay(ctx, wrongUserDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 12. Invalid receipt data returned by DB
	invalidReceipt := *receipt
	invalidReceipt.CreatorUserID = ""
	invalidSession := &invalidReceiptSession{receipt: &invalidReceipt}
	invalidSpace := dbo4spaceus.NewSpaceEntry(sid)
	invalidSpace.Data = spaceEntry.Data
	_, err = ValidateSystemChildReceiptReplay(ctx, invalidSession, invalidSpace, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 13. DB read error (not not-found)
	failingDB := &failingGetDB{err: errors.New("db connection failure")}
	_, err = ValidateSystemChildReceiptReplay(ctx, failingDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read system child receipt")

	// 14. Receipt SpaceID does not match space
	mismatchedReceiptSpace := *receipt
	mismatchedReceiptSpace.SpaceID = "other-space-id"
	mismatchedSpaceSession := &invalidReceiptSession{receipt: &mismatchedReceiptSpace}
	_, err = ValidateSystemChildReceiptReplay(ctx, mismatchedSpaceSession, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 15. Invalid space data fails Space.Data.Validate()
	badSpaceData := dbo4spaceus.NewSpaceEntry(sid)
	badSpaceData.Data = &dbo4spaceus.SpaceDbo{
		InviteGate: "commitius.group_join",
		CreatedBy:  "sysuid1",
		UserIDs:    []string{"sysuid1"},
	}
	_, err = ValidateSystemChildReceiptReplay(ctx, db, badSpaceData, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 16. Creator contact not found in space
	contactNotFoundDB := sneatcoretesting.NewMemoryDB()
	require.NoError(t, contactNotFoundDB.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(txCtx, receiptRec)
	}))
	_, err = ValidateSystemChildReceiptReplay(ctx, contactNotFoundDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 17. DB read error on creator contact (not not-found)
	contactFailingDB := &contactFailingSession{
		receipt: receipt,
		err:     errors.New("db failure getting contact"),
	}
	_, err = ValidateSystemChildReceiptReplay(ctx, contactFailingDB, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read creator contact")

	// 18. Conflicting intended parent in context and GateOwner
	conflictingOwner := TrustedGateOwner{
		GateValue:          "commitius.group_join",
		ModuleValue:        "commitius",
		CreatorUserIDValue: "sysuid1",
		OperationIDValue:   "op-peer-1",
		ParentSpaceIDValue: "parentA",
	}
	ctxConflictingParent := WithIntendedParentSpaceID(WithGateOwner(ctx, conflictingOwner), "parentB")
	_, err = ValidateSystemChildReceiptReplay(ctxConflictingParent, db, spaceEntry, "commitius.group_join", "commitius", "sysuid1", "op-peer-1", "req-create-1")
	assert.ErrorIs(t, err, contract4spaceus.ErrMismatchedParent)
}

type contactFailingSession struct {
	dal.ReadSession
	receipt *SystemChildReceipt
	err     error
}

func (s *contactFailingSession) Get(ctx context.Context, record dalrecord.Record) error {
	if r, ok := record.Data().(*SystemChildReceipt); ok {
		*r = *s.receipt
		return nil
	}
	return s.err
}

type invalidReceiptSession struct {
	dal.ReadSession
	receipt *SystemChildReceipt
}

func (s *invalidReceiptSession) Get(ctx context.Context, record dalrecord.Record) error {
	if r, ok := record.Data().(*SystemChildReceipt); ok {
		*r = *s.receipt
	}
	return nil
}

type failingGetDB struct {
	dal.ReadSession
	err error
}

func (f *failingGetDB) Get(ctx context.Context, record dalrecord.Record) error {
	return f.err
}
