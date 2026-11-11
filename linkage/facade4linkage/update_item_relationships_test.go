package facade4linkage

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

func TestUpdateItemRelationships(t *testing.T) {
	type args struct {
		ctx     facade.ContextWithUser
		request dto4linkage.UpdateItemRequest
	}
	const space1ID = "space_1"
	const item1ID = "item_1"
	const collection1ID = "collection_1"
	const module1ID = "module_1"

	tests := []struct {
		name      string
		args      args
		wantItem  record.DataWithID[string, *dbo4linkage.WithRelatedAndIDsAndUserID]
		wantErr   bool
		wantPanic bool
	}{
		{
			name:    "missing_database_provider_fails_closed",
			wantErr: true,
			args: args{
				ctx: facade.NewContextWithUserID(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
					return nil, nil
				}), "123"),
				request: dto4linkage.UpdateItemRequest{
					SpaceRequest: dto4spaceus.SpaceRequest{
						SpaceID: space1ID,
					},
					ItemRef: dbo4linkage.ItemRef{
						ExtID:      const4contactus.ExtensionID,
						Collection: const4contactus.ContactsCollection,
						ItemID:     item1ID,
					},
					UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
						Related: []dbo4linkage.RelationshipItemRolesCommand{
							{
								ItemRef: dbo4linkage.NewItemRefSameSpace(module1ID, collection1ID, item1ID),
								Add: &dbo4linkage.RolesCommand{
									RolesOfItem: []dbo4linkage.RelationshipRoleID{
										dbo4linkage.RelationshipRoleSpouse,
									},
								},
							},
						},
					},
				},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.wantPanic {
				defer func() {
					if r := recover(); r == nil {
						t.Errorf("UpdateItemRelationships() did not panic")
					}
				}()
			}
			gotItem, err := UpdateItemRelationships(tt.args.ctx, tt.args.request)
			if (err != nil) != tt.wantErr {
				t.Errorf("UpdateItemRelationships() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(gotItem, tt.wantItem) {
				t.Errorf("UpdateItemRelationships() gotItem = %v, want %v", gotItem, tt.wantItem)
			}
		})
	}
}

func TestUpdateItemRelationships_M4GatedSpaceDenial(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("gatedrelspace1")
	gate := "test.linkage.m4.gated.deny"
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(gate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionUpdateRelated {
				return contract4spaceus.ErrGatedWriteDenied
			}
			return nil
		},
	)))

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), "user1")

	// Seed Space with InviteGate
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = coretypes.SpaceTypeTeam
	dbo.Title = "Gated Space"
	dbo.Status = dbmodels.StatusActive
	dbo.InviteGate = gate
	dbo.UserIDs = []string{"user1"}
	dbo.CreatedAt = time.Now()
	dbo.CreatedBy = "user1"
	dbo.IncreaseVersion(dbo.CreatedAt, "user1")
	spaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, dbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, spaceEntry.Record)
	}))

	// Seed source item
	srcKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "mod1", "col1", "src1")
	srcItem := record.NewDataWithID("src1", srcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	srcItem.Data.UserID = "user1"
	srcItem.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, srcItem.Record)
	}))

	// Seed target item
	targetKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "mod1", "col1", "target1")
	targetItem := record.NewDataWithID("target1", targetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	targetItem.Data.UserID = "user1"
	targetItem.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, targetItem.Record)
	}))

	// Call UpdateItemRelationships through public facade
	req := dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{
			SpaceID: spaceID,
		},
		ItemRef: dbo4linkage.ItemRef{
			ExtID:      "mod1",
			Collection: "col1",
			ItemID:     "src1",
		},
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					ItemRef: dbo4linkage.NewItemRefSameSpace("mod1", "col1", "target1"),
					Add: &dbo4linkage.RolesCommand{
						RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
					},
				},
			},
		},
	}

	_, err := UpdateItemRelationships(ctx, req)
	require.Error(t, err)
	assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)

	// Native readback: both source and target must be unchanged on denial
	rereadSrc := record.NewDataWithID("src1", srcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	require.NoError(t, db.Get(ctx, rereadSrc.Record))
	assert.Nil(t, rereadSrc.Data.Related, "source record must be unchanged on gated denial")
	rereadTarget := record.NewDataWithID("target1", targetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	require.NoError(t, db.Get(ctx, rereadTarget.Record))
	assert.Nil(t, rereadTarget.Data.Related, "target record must be unchanged on gated denial")

	// Authorized variant: gate policy allows WriteActionUpdateRelated -> succeeds and updates graph
	allowGate := "test.linkage.m4.gated.allow"
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(allowGate, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return nil // allow
		},
	)))
	spaceEntry.Data.InviteGate = allowGate
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, spaceEntry.Record)
	}))
	_, err = UpdateItemRelationships(ctx, req)
	require.NoError(t, err, "authorized gate write must succeed")

	// Read back both source and target after authorized write success: assert exact reciprocal roles and IDs
	require.NoError(t, db.Get(ctx, rereadSrc.Record))
	require.NotNil(t, rereadSrc.Data.Related, "source record must have related after authorized write")
	require.NotNil(t, rereadSrc.Data.Related["mod1"]["col1"]["target1"])
	assert.Contains(t, rereadSrc.Data.Related["mod1"]["col1"]["target1"].RolesOfItem, string(dbo4linkage.RelationshipRoleSpouse))
	expectedSrcRelID := "m=mod1&c=col1&s=" + string(spaceID) + "&i=target1"
	assert.Equal(t, []string{"*", expectedSrcRelID}, rereadSrc.Data.RelatedIDs)

	require.NoError(t, db.Get(ctx, rereadTarget.Record))
	require.NotNil(t, rereadTarget.Data.Related, "target record must have reciprocal related after authorized write")
	require.NotNil(t, rereadTarget.Data.Related["mod1"]["col1"]["src1"])
	assert.Contains(t, rereadTarget.Data.Related["mod1"]["col1"]["src1"].RolesToItem, string(dbo4linkage.RelationshipRoleSpouse))
	expectedTargetRelID := "m=mod1&c=col1&s=" + string(spaceID) + "&i=src1"
	assert.Equal(t, []string{"*", expectedTargetRelID}, rereadTarget.Data.RelatedIDs)

	// Legacy variant: ungated space succeeds
	legacySpaceID := coretypes.SpaceID("legacyspace1")
	legacySpaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Legacy Space", Status: dbmodels.StatusActive},
		UserIDs:    []string{"user1"},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: "user1"},
		},
	}
	legacySpaceDbo.IncreaseVersion(time.Now(), "user1")
	legacySpaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(legacySpaceID, legacySpaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, legacySpaceEntry.Record)
	}))
	legacySrcKey := dbo4spaceus.NewSpaceModuleItemKey(legacySpaceID, "mod1", "col1", "lsrc1")
	legacySrc := record.NewDataWithID("lsrc1", legacySrcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	legacySrc.Data.UserID = "user1"
	legacySrc.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, legacySrc.Record)
	}))
	legacyTargetKey := dbo4spaceus.NewSpaceModuleItemKey(legacySpaceID, "mod1", "col1", "ltarget1")
	legacyTarget := record.NewDataWithID("ltarget1", legacyTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	legacyTarget.Data.UserID = "user1"
	legacyTarget.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, legacyTarget.Record)
	}))
	legacyReq := req
	legacyReq.SpaceID = legacySpaceID
	legacyReq.ItemID = "lsrc1"
	legacyReq.Related[0].ItemRef = dbo4linkage.NewItemRefSameSpace("mod1", "col1", "ltarget1")
	_, err = UpdateItemRelationships(ctx, legacyReq)
	require.NoError(t, err, "legacy ungated space must succeed")

	// Read back both legacy source and target after legacy write success: assert exact reciprocal roles and IDs
	rereadLegacySrc := record.NewDataWithID("lsrc1", legacySrcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	require.NoError(t, db.Get(ctx, rereadLegacySrc.Record))
	require.NotNil(t, rereadLegacySrc.Data.Related, "legacy source record must have related after write")
	require.NotNil(t, rereadLegacySrc.Data.Related["mod1"]["col1"]["ltarget1"])
	assert.Contains(t, rereadLegacySrc.Data.Related["mod1"]["col1"]["ltarget1"].RolesOfItem, string(dbo4linkage.RelationshipRoleSpouse))
	expectedLegacySrcRelID := "m=mod1&c=col1&s=" + string(legacySpaceID) + "&i=ltarget1"
	assert.Equal(t, []string{"*", expectedLegacySrcRelID}, rereadLegacySrc.Data.RelatedIDs)

	rereadLegacyTarget := record.NewDataWithID("ltarget1", legacyTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	require.NoError(t, db.Get(ctx, rereadLegacyTarget.Record))
	require.NotNil(t, rereadLegacyTarget.Data.Related, "legacy target record must have reciprocal related after write")
	require.NotNil(t, rereadLegacyTarget.Data.Related["mod1"]["col1"]["lsrc1"])
	assert.Contains(t, rereadLegacyTarget.Data.Related["mod1"]["col1"]["lsrc1"].RolesToItem, string(dbo4linkage.RelationshipRoleSpouse))
	expectedLegacyTargetRelID := "m=mod1&c=col1&s=" + string(legacySpaceID) + "&i=lsrc1"
	assert.Equal(t, []string{"*", expectedLegacyTargetRelID}, rereadLegacyTarget.Data.RelatedIDs)

	// Missing owning Space: seed VALID source AND target graphs so old fallthrough would have succeeded
	missingSpaceID := coretypes.SpaceID("missing_space_404")
	missingSrcKey := dbo4spaceus.NewSpaceModuleItemKey(missingSpaceID, "mod1", "col1", "msrc1")
	missingSrc := record.NewDataWithID("msrc1", missingSrcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	missingSrc.Data.UserID = "user1"
	missingSrc.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, missingSrc.Record)
	}))
	missingTargetKey := dbo4spaceus.NewSpaceModuleItemKey(missingSpaceID, "mod1", "col1", "mtarget1")
	missingTarget := record.NewDataWithID("mtarget1", missingTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	missingTarget.Data.UserID = "user1"
	missingTarget.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, missingTarget.Record)
	}))

	missingSpaceReq := req
	missingSpaceReq.SpaceID = missingSpaceID
	missingSpaceReq.ItemID = "msrc1"
	missingSpaceReq.Related = []dbo4linkage.RelationshipItemRolesCommand{
		{
			ItemRef: dbo4linkage.NewItemRefSameSpace("mod1", "col1", "mtarget1"),
			Add: &dbo4linkage.RolesCommand{
				RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
			},
		},
	}
	_, err = UpdateItemRelationships(ctx, missingSpaceReq)
	require.Error(t, err, "missing owning space must refuse")
	assert.Contains(t, err.Error(), "spaces/missing_space_404", "error must be specific to missing owning space")

	// Readback: both source AND target graphs remain completely unchanged
	require.NoError(t, db.Get(ctx, missingSrc.Record))
	assert.Nil(t, missingSrc.Data.Related, "source record must remain unchanged on missing space refusal")
	assert.Equal(t, []string{"-"}, missingSrc.Data.RelatedIDs)
	require.NoError(t, db.Get(ctx, missingTarget.Record))
	assert.Nil(t, missingTarget.Data.Related, "target record must remain unchanged on missing space refusal")
	assert.Equal(t, []string{"-"}, missingTarget.Data.RelatedIDs)

	// Deleted owning Space variant: seed Space, source, and target, then delete the Space
	deletedSpaceID := coretypes.SpaceID("deleted_space_500")
	deletedSpaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Deleted Space", Status: dbmodels.StatusActive},
		UserIDs:    []string{"user1"},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: "user1"},
		},
	}
	deletedSpaceDbo.IncreaseVersion(time.Now(), "user1")
	deletedSpaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(deletedSpaceID, deletedSpaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, deletedSpaceEntry.Record)
	}))
	delSrcKey := dbo4spaceus.NewSpaceModuleItemKey(deletedSpaceID, "mod1", "col1", "delsrc1")
	delSrc := record.NewDataWithID("delsrc1", delSrcKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	delSrc.Data.UserID = "user1"
	delSrc.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, delSrc.Record)
	}))
	delTargetKey := dbo4spaceus.NewSpaceModuleItemKey(deletedSpaceID, "mod1", "col1", "deltarget1")
	delTarget := record.NewDataWithID("deltarget1", delTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	delTarget.Data.UserID = "user1"
	delTarget.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, delTarget.Record)
	}))

	// Actually delete the Space record from DB
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Delete(txCtx, deletedSpaceEntry.Record.Key())
	}))

	deletedSpaceReq := req
	deletedSpaceReq.SpaceID = deletedSpaceID
	deletedSpaceReq.ItemID = "delsrc1"
	deletedSpaceReq.Related = []dbo4linkage.RelationshipItemRolesCommand{
		{
			ItemRef: dbo4linkage.NewItemRefSameSpace("mod1", "col1", "deltarget1"),
			Add: &dbo4linkage.RolesCommand{
				RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
			},
		},
	}
	_, err = UpdateItemRelationships(ctx, deletedSpaceReq)
	require.Error(t, err, "deleted owning space must refuse")
	assert.Contains(t, err.Error(), "spaces/deleted_space_500", "error must be specific to deleted owning space")

	// Readback: both source AND target graphs remain completely unchanged
	require.NoError(t, db.Get(ctx, delSrc.Record))
	assert.Nil(t, delSrc.Data.Related, "source record must remain unchanged on deleted space refusal")
	assert.Equal(t, []string{"-"}, delSrc.Data.RelatedIDs)
	require.NoError(t, db.Get(ctx, delTarget.Record))
	assert.Nil(t, delTarget.Data.Related, "target record must remain unchanged on deleted space refusal")
	assert.Equal(t, []string{"-"}, delTarget.Data.RelatedIDs)

	// Reciprocal update on missing space must refuse: seed target so fallthrough would have succeeded
	recipMissingTargetKey := dbo4spaceus.NewSpaceModuleItemKey("missing_reciprocal_space", "m1", "c1", "t1")
	recipMissingTarget := record.NewDataWithID("t1", recipMissingTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	recipMissingTarget.Data.UserID = "user1"
	recipMissingTarget.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, recipMissingTarget.Record)
	}))

	err = updateItemWithLatestRelationshipsFromRelatedItem(
		ctx, "missing_reciprocal_space",
		dbo4linkage.NewItemRefSameSpace("m1", "c1", "t1"),
		dbo4linkage.NewItemRefSameSpace("m1", "c1", "s1"),
		dbo4linkage.RelatedModules{
			"m1": {
				"c1": {
					"t1": {
						RolesToItem: dbo4linkage.RelationshipRoles{
							dbo4linkage.RelationshipRoleSpouse: &dbo4linkage.RelationshipRole{},
						},
					},
				},
			},
		},
	)
	require.Error(t, err, "reciprocal update on missing space must refuse")
	assert.Contains(t, err.Error(), "spaces/missing_reciprocal_space")

	// Readback: reciprocal target record remains unchanged
	require.NoError(t, db.Get(ctx, recipMissingTarget.Record))
	assert.Nil(t, recipMissingTarget.Data.Related, "reciprocal target record must remain unchanged on missing space")
	assert.Equal(t, []string{"-"}, recipMissingTarget.Data.RelatedIDs)

	// Reciprocal update on gated space with policy denial
	gatedRecipSpaceID := coretypes.SpaceID("gated_recip_space")
	denyGateRecip := "test.linkage.recip.deny"
	require.NoError(t, contract4spaceus.OptInGateWritePolicy(denyGateRecip, contract4spaceus.GatedWriteAuthorizerFunc(
		func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			return contract4spaceus.ErrGatedWriteDenied
		},
	)))
	gatedRecipSpaceDbo := &dbo4spaceus.SpaceDbo{
		SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Title: "Gated Recip Space", Status: dbmodels.StatusActive},
		UserIDs:    []string{"user1"},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
			CreatedByField: with.CreatedByField{CreatedBy: "user1"},
		},
		InviteGate: denyGateRecip,
	}
	gatedRecipSpaceDbo.IncreaseVersion(time.Now(), "user1")
	gatedRecipSpaceEntry := dbo4spaceus.NewSpaceEntryWithDbo(gatedRecipSpaceID, gatedRecipSpaceDbo)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, gatedRecipSpaceEntry.Record)
	}))

	recipTargetKey := dbo4spaceus.NewSpaceModuleItemKey(gatedRecipSpaceID, "mod1", "col1", "rtarget1")
	recipTarget := record.NewDataWithID("rtarget1", recipTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	recipTarget.Data.UserID = "user1"
	recipTarget.Data.RelatedIDs = []string{"-"}
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(txCtx, recipTarget.Record)
	}))

	err = updateItemWithLatestRelationshipsFromRelatedItem(
		ctx, gatedRecipSpaceID,
		dbo4linkage.NewItemRefSameSpace("mod1", "col1", "rtarget1"),
		dbo4linkage.NewItemRefSameSpace("mod1", "col1", "rsrc1"),
		dbo4linkage.RelatedModules{
			"mod1": {
				"col1": {
					"rtarget1": {
						RolesToItem: dbo4linkage.RelationshipRoles{
							dbo4linkage.RelationshipRoleSpouse: &dbo4linkage.RelationshipRole{},
						},
					},
				},
			},
		},
	)
	require.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied, "reciprocal update on gated space must refuse when policy denies")

	// Readback: target record unchanged
	rereadRecipTarget := record.NewDataWithID("rtarget1", recipTargetKey, dbo4linkage.NewWithRelatedAndIDsAndUserID())
	require.NoError(t, db.Get(ctx, rereadRecipTarget.Record))
	assert.Nil(t, rereadRecipTarget.Data.Related, "reciprocal target record must remain unchanged on policy denial")
}
