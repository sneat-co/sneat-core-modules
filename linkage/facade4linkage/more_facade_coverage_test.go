package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/linkage/contract4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/acl/dbo4acl"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
)

func seedLinkageSpace(t *testing.T, db dal.DB, id, title string, userIDs []string) {
	t.Helper()
	dbo := &dbo4spaceus.SpaceDbo{}
	dbo.Type = coretypes.SpaceTypeTeam
	dbo.Title = title
	dbo.UserIDs = userIDs
	dbo.Status = dbmodels.StatusActive
	dbo.CreatedAt = time.Date(2026, 8, 24, 0, 0, 0, 0, time.UTC)
	dbo.CreatedBy = "seed"
	dbo.IncreaseVersion(dbo.CreatedAt, "seed")
	entry := dbo4spaceus.NewSpaceEntryWithDbo(coretypes.SpaceID(id), dbo)
	if err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(ctx, entry.Record)
	}); err != nil {
		t.Fatalf("seed space %s: %v", id, err)
	}
}

func TestMoreRelatedSubPathResolver(t *testing.T) {
	assert.Panics(t, func() {
		WithRelatedSubPathResolver(context.Background(), nil)
	})
}

func TestMoreCallerSuppliedRefGuard(t *testing.T) {
	const spaceID = coretypes.SpaceID("s1")

	// 1. ValidateCallerSuppliedRelatedRefs with nil item
	relNilItem := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": nil,
			},
		},
	}
	err := ValidateCallerSuppliedRelatedRefs(spaceID, relNilItem)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "nil related item")

	// 2. ValidateCallerSuppliedRelatedRefs with subpath error
	relSubPath := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": &dbo4linkage.RelatedItem{
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": {},
					},
				},
			},
		},
	}
	err = ValidateCallerSuppliedRelatedRefs(spaceID, relSubPath)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "names an embedded subpath")
}

func TestMoreUpdateRelationshipsInRelatedItems(t *testing.T) {
	now := time.Now()
	const (
		userID  = "u1"
		spaceID = coretypes.SpaceID("s1")
	)

	// 1. len(related) == 0 returns nil
	dbo := &dbo4linkage.WithRelatedAndIDs{}
	assert.NoError(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, nil))

	// 2. relatedItem == nil returns error
	relNil := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": nil,
			},
		},
	}
	assert.Error(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relNil))

	// 3. child == nil in SubPaths returns error
	relNilChild := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": &dbo4linkage.RelatedItem{
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": nil,
					},
				},
			},
		},
	}
	assert.Error(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relNilChild))

	// 4. empty roles in relatedItem (command.Add == nil) returns nil
	relEmptyRoles := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": &dbo4linkage.RelatedItem{
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": {},
					},
				},
			},
		},
	}
	assert.NoError(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relEmptyRoles))

	// 5. valid roles in relatedItem and child
	relValid := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": &dbo4linkage.RelatedItem{
					RolesOfItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
					},
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": {
							RolesToItem: dbo4linkage.RelationshipRoles{
								dbo4linkage.RelationshipRoleChild: &dbo4linkage.RelationshipRole{},
							},
						},
					},
				},
			},
		},
	}
	assert.NoError(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relValid))

	// 6. addEnumeratedRelationship error (invalid parentRef)
	relBadRef := dbo4linkage.RelatedModules{
		"": {
			"": {
				"": &dbo4linkage.RelatedItem{
					RolesOfItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
					},
				},
			},
		},
	}
	assert.Error(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relBadRef))

	// 7. addEnumeratedRelationship error for child
	relBadChildRole := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"i1": &dbo4linkage.RelatedItem{
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"bad_subpath_no_slash": {
							RolesOfItem: dbo4linkage.RelationshipRoles{
								dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
							},
						},
					},
				},
			},
		},
	}
	assert.Error(t, UpdateRelationshipsInRelatedItems(now, userID, spaceID, dbo, relBadChildRole))
}

func TestMoreSetRelated(t *testing.T) {
	now := time.Now()
	const (
		userID  = "u1"
		spaceID = coretypes.SpaceID("s1")
	)
	validRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "i1")
	validCmd := dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i2"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
		},
	}

	// 1. objectRef.Validate fails
	_, err := SetRelated(now, userID, spaceID, &dbo4linkage.WithRelatedAndIDsAndUserID{}, dbo4linkage.ItemRef{}, validCmd)
	assert.Error(t, err)

	// 2. command.Validate fails
	_, err = SetRelated(now, userID, spaceID, &dbo4linkage.WithRelatedAndIDsAndUserID{}, validRef, dbo4linkage.RelationshipItemRolesCommand{})
	assert.Error(t, err)

	// 3. success with object.GetRelated().Related == nil
	relatable := &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{},
	}
	res, err := SetRelated(now, userID, spaceID, relatable, validRef, validCmd)
	assert.NoError(t, err)
	assert.NotEmpty(t, res.ItemUpdates)
}

func TestMoreSpaceLinkReader(t *testing.T) {
	ctx := context.Background()
	reader := NewSpaceLinkReader()

	// 1. validateDirectedLink errors
	_, err := reader.HasDirectedSpaceLink(ctx, contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "",
		TargetSpaceID: "s2",
	})
	assert.Error(t, err)

	_, err = reader.HasDirectedSpaceLink(ctx, contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "s1",
		TargetSpaceID: "s1",
	})
	assert.Error(t, err)

	_, err = reader.HasDirectedSpaceLink(ctx, contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "bad space ID with spaces",
		TargetSpaceID: "s2",
	})
	assert.Error(t, err)

	_, err = reader.HasDirectedSpaceLink(ctx, contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "s1",
		TargetSpaceID: "bad target space ID",
	})
	assert.Error(t, err)

	_, err = reader.HasDirectedSpaceLink(ctx, contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "s1",
		TargetSpaceID: "s2",
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: "",
			Target: dbo4linkage.RelationshipRoleParent,
		},
	})
	assert.Error(t, err)

	validLink := contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "s1",
		TargetSpaceID: "s2",
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleParent,
			Target: dbo4linkage.RelationshipRoleChild,
		},
	}

	// 2. facade.GetSneatDB error
	ctxErrDB := facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		return nil, errors.New("db provider fail")
	})
	has, err := reader.HasDirectedSpaceLink(ctxErrDB, validLink)
	assert.Error(t, err)
	assert.False(t, has)

	// 3. Not found in DB returns false, nil
	memDB := sneatcoretesting.NewMemoryDB()
	ctxMem := facade.WithSneatDB(ctx, memDB)
	has, err = reader.HasDirectedSpaceLink(ctxMem, validLink)
	assert.NoError(t, err)
	assert.False(t, has)

	// 4. db.GetMulti unexpected error
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("db fail"))
	ctxMock := facade.WithSneatDB(ctx, dal.NewDB(mockBackend))
	has, err = reader.HasDirectedSpaceLink(ctxMock, validLink)
	assert.Error(t, err)
	assert.False(t, has)

	// 5. Records exist but invalid data or missing exact endpoint returns false, nil
	sourceRec := newSpaceLinkageReaderRecord("s1")
	targetRec := newSpaceLinkageReaderRecord("s2")
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Insert(c, sourceRec.record)
		return tx.Insert(c, targetRec.record)
	})
	has, err = reader.HasDirectedSpaceLink(ctxMem, validLink)
	assert.NoError(t, err)
	assert.False(t, has)

	// 6. Exactly matching link returns true, nil
	now := time.Now()
	_, _ = sourceRec.data.ApplyDirectedRelationshipAndID(now, "u1", "s1", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewLinkedSpaceItemRef("s2"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild},
			RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
		},
	})
	_, _ = targetRec.data.ApplyDirectedRelationshipAndID(now, "u1", "s2", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewLinkedSpaceItemRef("s1"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
			RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild},
		},
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Set(c, sourceRec.record)
		return tx.Set(c, targetRec.record)
	})
	has, err = reader.HasDirectedSpaceLink(ctxMem, validLink)
	assert.NoError(t, err)
	assert.True(t, has)
}

type fakeLinkAuthorizer struct {
	err error
}

func (f fakeLinkAuthorizer) AuthorizeSpaceLink(context.Context, dal.ReadwriteTransaction, SpaceLinkAuthorizationRequest) error {
	return f.err
}

func TestMoreSpaceLinks(t *testing.T) {
	assert.Panics(t, func() {
		NewSpaceLinkFacade(nil)
	})

	facadeInstance := NewSpaceLinkFacade(fakeLinkAuthorizer{})
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	ctxWithUser := facade.NewContextWithUser(ctx, userCtx)

	validCmd := dto4linkage.SpaceLinkCommand{
		SourceSpaceID: "s1",
		TargetSpaceID: "s2",
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleParent,
			Target: dbo4linkage.RelationshipRoleChild,
		},
	}

	// 1. Apply: command.Validate fails
	assert.Error(t, facadeInstance.Apply(ctxWithUser, dto4linkage.SpaceLinkCommand{}))

	// 2. Apply: ctx.User() is nil
	assert.Error(t, facadeInstance.Apply(facade.NewContextWithUser(ctx, nil), validCmd))

	// 3. ApplyTx: command.Validate fails
	assert.Error(t, facadeInstance.ApplyTx(ctxWithUser, nil, dto4linkage.SpaceLinkCommand{}))

	// 4. ApplyTx: authorizer is nil
	nilAuthFacade := SpaceLinkFacade{}
	assert.Error(t, nilAuthFacade.ApplyTx(ctxWithUser, nil, validCmd))

	// 5. ApplyTx: user is nil
	assert.Error(t, facadeInstance.ApplyTx(facade.NewContextWithUser(ctx, nil), nil, validCmd))

	// 6. ApplyTx: tx is nil
	assert.Error(t, facadeInstance.ApplyTx(ctxWithUser, nil, validCmd))

	// 7. ApplyTx: loadSpaceLinkageRecord source fail
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db read fail"))
	assert.Error(t, facadeInstance.ApplyTx(ctxWithUser, mockTx, validCmd))

	// 8. ApplyTx: loadSpaceLinkageRecord target fail
	mockTx2 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db read target fail"))
	assert.Error(t, facadeInstance.ApplyTx(ctxWithUser, mockTx2, validCmd))

	// 9. validateRolePair error: existing edge has different role pair
	memDB := sneatcoretesting.NewMemoryDB()
	sourceRec := newSpaceLinkageReaderRecord("s1")
	now := time.Now()
	_, applyErr := sourceRec.data.ApplyDirectedRelationshipAndID(now, "u1", "s1", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewLinkedSpaceItemRef("s2"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
			RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
		},
	})
	if applyErr != nil {
		t.Fatalf("applyErr: %v", applyErr)
	}
	insertErr := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, sourceRec.record)
	})
	if insertErr != nil {
		t.Fatalf("insertErr: %v", insertErr)
	}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		err := facadeInstance.ApplyTx(ctxWithUser, tx, validCmd)
		if assert.Error(t, err) {
			assert.Contains(t, err.Error(), "invalid source Space Linkage role pair")
		}
		return nil
	})

	// 10. target.validateRolePair error
	targetRec2 := newSpaceLinkageReaderRecord("s4")
	_, _ = targetRec2.data.ApplyDirectedRelationshipAndID(now, "u1", "s4", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: NewLinkedSpaceItemRef("s3"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
			RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
		},
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, targetRec2.record)
	})
	cmd3 := validCmd
	cmd3.SourceSpaceID = "s3"
	cmd3.TargetSpaceID = "s4"
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		err := facadeInstance.ApplyTx(ctxWithUser, tx, cmd3)
		if assert.Error(t, err) {
			assert.Contains(t, err.Error(), "invalid target Space Linkage role pair")
		}
		return nil
	})

	// 11. AuthorizeSpaceLink error
	denyFacade := NewSpaceLinkFacade(fakeLinkAuthorizer{err: errors.New("denied")})
	cmdAuth := validCmd
	cmdAuth.SourceSpaceID = "s_auth_1"
	cmdAuth.TargetSpaceID = "s_auth_2"
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		err := denyFacade.ApplyTx(ctxWithUser, tx, cmdAuth)
		if assert.Error(t, err) {
			assert.Contains(t, err.Error(), "space link authorization denied")
		}
		return nil
	})

	// 12. Remove action on non-existent records returns nil
	cmdRemove := validCmd
	cmdRemove.SourceSpaceID = "s_nonexistent_1"
	cmdRemove.TargetSpaceID = "s_nonexistent_2"
	cmdRemove.Action = dto4linkage.SpaceLinkActionRemove
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		assert.NoError(t, facadeInstance.ApplyTx(ctxWithUser, tx, cmdRemove))
		return nil
	})

	// 13. loadSpaceLinkageRecord: data.Validate() fails
	mockTxBadData := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxBadData.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, r dalrecord.Record) error {
		r.Data().(*dbo4linkage.WithRelatedAndIDs).RelatedIDs = []string{"invalid_id"}
		return nil
	})
	cmdBadData := validCmd
	cmdBadData.SourceSpaceID = "s_bad_data"
	errBadData := facadeInstance.ApplyTx(ctxWithUser, mockTxBadData, cmdBadData)
	if assert.Error(t, errBadData) {
		assert.Contains(t, errBadData.Error(), "invalid persisted Linkage record")
	}

	// 14. apply with unknown action returns error
	badRec := spaceLinkageRecord{spaceID: "s1", exists: true, data: new(dbo4linkage.WithRelatedAndIDs)}
	assert.Error(t, badRec.apply(ctx, nil, now, "u1", "invalid_action", "p", "c", "s2"))
}

type fakeResolver struct {
	planned []dalrecord.Updates
	err     error
}

func (f fakeResolver) PlanRelatedSubPathUpdate(context.Context, dal.ReadwriteTransaction, RelatedSubPathUpdateRequest) ([]dalrecord.Updates, error) {
	return f.planned, f.err
}

func TestMoreUpdateRelatedItem(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	const (
		userID  = "u1"
		spaceID = coretypes.SpaceID("s1")
	)
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	validObjectRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "i1")
	validCmd := dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i2"),
		Add: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
		},
		Remove: &dbo4linkage.RolesCommand{
			RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild},
		},
	}

	// 1. objectRef.Validate fails
	_, err := UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, dbo4linkage.ItemRef{}, validCmd)
	assert.Error(t, err)

	// 2. command.Validate fails
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, validObjectRef, dbo4linkage.RelationshipItemRolesCommand{})
	assert.Error(t, err)

	// 3. objectRef == command.ItemRef
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, validObjectRef, dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: validObjectRef,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
	})
	assert.Error(t, err)

	// 4. classifyRelatedItemRef cross-space error
	crossSpaceCmd := validCmd
	crossSpaceCmd.ItemRef = dbo4linkage.ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i2@other_space"}
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, validObjectRef, crossSpaceCmd)
	assert.Error(t, err)

	// 5. subpath with spaceless error
	spacelessSubpathCmd := validCmd
	spacelessSubpathCmd.ItemRef = dbo4linkage.ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i2", SubPath: "/sub"}
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, "", validObjectRef, spacelessSubpathCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "embedded related item must be bound to the authorized Space")

	// 6. subpath without resolver error
	subpathCmd := validCmd
	subpathCmd.ItemRef.SubPath = "/sub"
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, validObjectRef, subpathCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "related item subpath requires a host-bound owner resolver")

	// 7. subpath with resolver success
	ctxWithResolver := WithRelatedSubPathResolver(ctx, fakeResolver{})
	updates, err := UpdateRelatedItemTx(ctxWithResolver, mockTx, now, userID, spaceID, validObjectRef, subpathCmd)
	assert.NoError(t, err)
	assert.Empty(t, updates)

	// 8. tx.Get error
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("tx get fail"))
	_, err = UpdateRelatedItemTx(ctx, mockTx, now, userID, spaceID, validObjectRef, validCmd)
	assert.Error(t, err)

	// 9. related.Data.Validate error
	mockTxBadData := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxBadData.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.RelatedIDs = []string{"not_normalized_without_hyphen"}
		return nil
	})
	_, err = UpdateRelatedItemTx(ctx, mockTxBadData, now, userID, spaceID, validObjectRef, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "record is not valid after loading from DB")

	// 10. spaceless unauthorized error
	mockTxSpaceless := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxSpaceless.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.WithRelatedIDs = dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}
		d.ACL = &dbo4acl.ACL{} // no edit grant for u1
		return nil
	})
	spacelessCmd := validCmd
	spacelessCmd.ItemRef = dbo4linkage.ItemRef{ExtID: "m1", Collection: "c1", ItemID: "i2"}
	_, err = UpdateRelatedItemTx(ctx, mockTxSpaceless, now, userID, "", validObjectRef, spacelessCmd)
	assert.Error(t, err)

	// 12. success with updates
	mockTxSuccess := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxSuccess.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.WithRelatedIDs = dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}
		return nil
	})
	recordsUpdates, err := UpdateRelatedItemTx(ctx, mockTxSuccess, now, userID, spaceID, validObjectRef, validCmd)
	assert.NoError(t, err)
	assert.NotEmpty(t, recordsUpdates)
}

func TestMoreUpdateRelatedField(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	const (
		userID  = "u1"
		spaceID = coretypes.SpaceID("s1")
	)
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)

	validObjectRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "i1")
	item := &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	}

	// 1. command.ItemRef == objectRef error
	reqSameRef := dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{ItemRef: validObjectRef},
		},
	}
	_, err := UpdateRelatedFields(ctx, mockTx, now, userID, spaceID, validObjectRef, reqSameRef, item, func([]update.Update) {})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "same as source")

	// 2. SetRelated fails
	reqSetRelatedFail := dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i2"),
				Add:     &dbo4linkage.RolesCommand{},
			},
		},
	}
	_, err = UpdateRelatedFields(ctx, mockTx, now, userID, spaceID, validObjectRef, reqSetRelatedFail, item, func([]update.Update) {})
	assert.Error(t, err)

	// 3. UpdateRelatedItemTx fails
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("get fail"))
	reqUpdateItemFail := dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i2"),
				Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
			},
		},
	}
	_, err = UpdateRelatedFields(ctx, mockTx, now, userID, spaceID, validObjectRef, reqUpdateItemFail, item, func([]update.Update) {})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "get fail")

	// 4. Success
	mockTxSuccess := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxSuccess.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.WithRelatedIDs = dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}
		return nil
	})
	var itemUpdates []update.Update
	itemSuccess := &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	}
	recordsUpdates, err := UpdateRelatedFields(ctx, mockTxSuccess, now, userID, spaceID, validObjectRef, reqUpdateItemFail, itemSuccess, func(u []update.Update) {
		itemUpdates = append(itemUpdates, u...)
	})
	assert.NoError(t, err)
	assert.NotEmpty(t, recordsUpdates)
	assert.NotEmpty(t, itemUpdates)
}

func TestMoreUpdateRelated(t *testing.T) {
	// 1. RegisterDboFactory panics on duplicate
	assert.Panics(t, func() {
		RegisterDboFactory("dup_mod", "col", NewDboFactory(
			func() SpaceItemDboWithRelatedAndIDs { return new(fakeSpaceItemDbo) },
			func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
		))
		RegisterDboFactory("dup_mod", "col", NewDboFactory(
			func() SpaceItemDboWithRelatedAndIDs { return new(fakeSpaceItemDbo) },
			func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
		))
	})

	// 2. getDboFactory returns nil for unknown module
	assert.Nil(t, getDboFactory("unknown_mod_12345", "col"))

	// 3. UpdateRelatedAndIDsOfSpaceItem: unknown factory
	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("u1"))
	err := UpdateRelatedAndIDsOfSpaceItem(ctx, dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest: dto4spaceus.SpaceItemRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
			ID:           "item1",
		},
		ModuleID:   "unknown_module_xyz",
		Collection: "contacts",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown moduleID or collection")

	// 4. UpdateRelatedAndIDsOfSpaceItem: params.GetRecords fails
	modID := coretypes.ExtID("test_mod_records")
	RegisterDboFactory(modID, "items", NewDboFactory(
		func() SpaceItemDboWithRelatedAndIDs { return new(fakeSpaceItemDbo) },
		func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
	))
	memDB := sneatcoretesting.NewMemoryDB()
	ctxMem := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), memDB), facade.NewUserContext("u1"))
	err = UpdateRelatedAndIDsOfSpaceItem(ctxMem, dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest: dto4spaceus.SpaceItemRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "s1"},
			ID:           "item1",
		},
		ModuleID:   modID,
		Collection: "items",
	})
	assert.Error(t, err) // records not found in memDB
}

func TestMoreUpdateRelatedItems(t *testing.T) {
	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("u1"))
	const spaceID = coretypes.SpaceID("s1")

	// 1. UpdateRelatedItemsWithLatestRelationships with error
	sourceRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "src")
	reqWithErr := dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		ItemRef:      sourceRef,
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					// Cross space reference will fail classifyRelatedItemRef
					ItemRef: dbo4linkage.ItemRef{ExtID: "m1", Collection: "c1", ItemID: "target@other_space"},
				},
			},
		},
	}
	itemData := dbo4linkage.WithRelatedAndIDs{
		Related: dbo4linkage.RelatedModules{
			"m1": {
				"c1": {
					"target@other_space": {
						RolesToItem: dbo4linkage.RelationshipRoles{
							dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
						},
					},
				},
			},
		},
	}
	err := UpdateRelatedItemsWithLatestRelationships(ctx, reqWithErr, itemData)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update 1 related items")

	// 2. updateItemWithLatestRelationshipsFromRelatedItem: facade.GetSneatDB error
	targetRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "target")
	itemDataTarget := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"target": {
					RolesToItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
					},
				},
			},
		},
	}
	ctxNoDB := facade.NewContextWithUser(facade.WithSneatDBProvider(context.Background(), func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	}), facade.NewUserContext("u1"))
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxNoDB, spaceID, targetRef, sourceRef, itemDataTarget)
	assert.Error(t, err)

	// 3. SubPath branches: resolver error and planning error
	subpathTargetRef := targetRef
	subpathTargetRef.SubPath = "/sub"
	itemDataSubPath := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"target": {
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": {
							RolesToItem: dbo4linkage.RelationshipRoles{
								dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
							},
						},
					},
				},
			},
		},
	}
	memDB := sneatcoretesting.NewMemoryDB()
	seedLinkageSpace(t, memDB, string(spaceID), "S1", []string{"u1"})
	ctxMem := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), memDB), facade.NewUserContext("u1"))
	// Without resolver:
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxMem, spaceID, subpathTargetRef, sourceRef, itemDataSubPath)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "related item subpath requires a host-bound owner resolver")

	// With failing resolver:
	ctxWithFailResolver := facade.NewContextWithUser(WithRelatedSubPathResolver(ctxMem, fakeResolver{err: errors.New("plan error")}), facade.NewUserContext("u1"))
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxWithFailResolver, spaceID, subpathTargetRef, sourceRef, itemDataSubPath)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "plan error")

	// With success resolver applying updates:
	key := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, targetRef)
	targetRec := dalrecord.NewRecordWithData(key, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	})
	_ = memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, targetRec)
	})
	ctxWithGoodResolver := facade.NewContextWithUser(WithRelatedSubPathResolver(ctxMem, fakeResolver{
		planned: []dalrecord.Updates{
			{
				Record:  targetRec,
				Updates: []update.Update{update.ByFieldName("v", 1)},
			},
		},
	}), facade.NewUserContext("u1"))
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxWithGoodResolver, spaceID, subpathTargetRef, sourceRef, itemDataSubPath)
	assert.NoError(t, err)

	// 4. Non-subpath: tx.Get error
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxMem, spaceID, dbo4linkage.NewItemRefSameSpace("m1", "c1", "nonexistent"), sourceRef, dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"nonexistent": {
					RolesToItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
					},
				},
			},
		},
	})
	assert.Error(t, err)

	// 5. Non-subpath: spaceless authorization error
	spacelessTargetRef := dbo4linkage.ItemRef{ExtID: "m1", Collection: "c1", ItemID: "spaceless_item@"}
	keySpaceless := dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, spacelessTargetRef)
	spacelessRec := dalrecord.NewRecordWithData(keySpaceless, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
		ACL: &dbo4acl.ACL{}, // u1 not authorized
	})
	_ = memDB.RunReadwriteTransaction(context.Background(), func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, spacelessRec)
	})
	itemDataSpaceless := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"spaceless_item@": {
					RolesToItem: dbo4linkage.RelationshipRoles{
						dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
					},
				},
			},
		},
	}
	err = updateItemWithLatestRelationshipsFromRelatedItem(ctxMem, spaceID, spacelessTargetRef, sourceRef, itemDataSpaceless)
	assert.Error(t, err)
}

func TestMoreUpdateItemRelationships(t *testing.T) {
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("s_uir")
	memDB := sneatcoretesting.NewMemoryDB()

	// Setup valid user and space in memDB
	user := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "unknown",
				AgeGroup: "unknown",
			},
			Status: dbmodels.StatusActive,
		},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			string(spaceID): {
				SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Status: dbmodels.StatusActive},
				Roles:      []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
		SpaceIDs: []string{string(spaceID)},
	})
	user.Data.Title = "U1"
	seedLinkageSpace(t, memDB, string(spaceID), "Space S_UIR", []string{"u1"})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, user.Record)
	})

	ctxMem := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	itemRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "item1")
	key := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "m1", "c1", "item1")
	itemRec := dalrecord.NewRecordWithData(key, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, itemRec)
	})

	targetRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "item2")
	targetKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "m1", "c1", "item2")
	targetRec := dalrecord.NewRecordWithData(targetKey, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, targetRec)
	})

	req := dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		ItemRef:      itemRef,
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					ItemRef: targetRef,
					Add: &dbo4linkage.RolesCommand{
						RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent},
					},
				},
			},
		},
	}

	item, err := UpdateItemRelationships(ctxMem, req)
	assert.NoError(t, err)
	assert.NotNil(t, item)

	// txUpdateItemRelationships Get error
	reqBadItem := req
	reqBadItem.ItemID = "nonexistent_item"
	_, err = UpdateItemRelationships(ctxMem, reqBadItem)
	assert.Error(t, err)
}

type errHierarchyAdapter struct {
	*hierarchyTestAdapter
	loadErr        error
	loadRefErr     *dbo4linkage.ItemRef
	authErr        error
	updateErr      error
	updateChildErr error
	auditErr       error
	auditEmptyID   bool
	storeErr       error
	replayLoadErr  error
}

func (e *errHierarchyAdapter) LoadHierarchyEndpoint(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, ref dbo4linkage.ItemRef) (contract4linkage.HierarchyEndpoint, error) {
	if e.loadErr != nil {
		return contract4linkage.HierarchyEndpoint{}, e.loadErr
	}
	if e.loadRefErr != nil && ref == *e.loadRefErr {
		return contract4linkage.HierarchyEndpoint{}, errors.New("load ancestor fail")
	}
	return e.hierarchyTestAdapter.LoadHierarchyEndpoint(ctx, tx, spaceID, ref)
}

func (e *errHierarchyAdapter) AuthorizeHierarchyAttachment(ctx context.Context, tx dal.ReadwriteTransaction, req contract4linkage.HierarchyAttachmentAuthorizationRequest) error {
	if e.authErr != nil {
		return e.authErr
	}
	return e.hierarchyTestAdapter.AuthorizeHierarchyAttachment(ctx, tx, req)
}

func (e *errHierarchyAdapter) UpdateHierarchyEndpoint(ctx context.Context, tx dal.ReadwriteTransaction, endpoint contract4linkage.HierarchyEndpoint, expected int, links dbo4linkage.WithRelatedAndIDs) error {
	if e.updateErr != nil {
		return e.updateErr
	}
	if e.updateChildErr != nil && endpoint.Ref.ItemID == "child" {
		return e.updateChildErr
	}
	return e.hierarchyTestAdapter.UpdateHierarchyEndpoint(ctx, tx, endpoint, expected, links)
}

func (e *errHierarchyAdapter) AuditHierarchyAttachment(ctx context.Context, tx dal.ReadwriteTransaction, req contract4linkage.HierarchyAttachmentAuthorizationRequest, res contract4linkage.HierarchyAttachmentResult) (string, error) {
	if e.auditErr != nil {
		return "", e.auditErr
	}
	if e.auditEmptyID {
		return "", nil
	}
	return e.hierarchyTestAdapter.AuditHierarchyAttachment(ctx, tx, req, res)
}

func (e *errHierarchyAdapter) StoreAttachmentReplay(ctx context.Context, tx dal.ReadwriteTransaction, res contract4linkage.HierarchyAttachmentResult) error {
	if e.storeErr != nil {
		return e.storeErr
	}
	return e.hierarchyTestAdapter.StoreAttachmentReplay(ctx, tx, res)
}

func (e *errHierarchyAdapter) LoadAttachmentReplay(ctx context.Context, tx dal.ReadwriteTransaction, spaceID coretypes.SpaceID, id string) (*contract4linkage.HierarchyAttachmentResult, error) {
	if e.replayLoadErr != nil {
		return nil, e.replayLoadErr
	}
	return e.hierarchyTestAdapter.LoadAttachmentReplay(ctx, tx, spaceID, id)
}

func TestMoreHierarchyAttachment(t *testing.T) {
	assert.Panics(t, func() {
		NewHierarchyAttachmentFacade(nil)
	})

	parent, child := hierarchyRef("parent"), hierarchyRef("child")
	baseAdapter := newHierarchyTestAdapter(parent, child)
	linker := NewHierarchyAttachmentFacade(baseAdapter)
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), sneatcoretesting.NewMemoryDB()), "organizer")

	validCmd := hierarchyCommand(parent, child, 0, 0, "r_more")

	// 1. Apply: ctx.User() is nil
	ctxNoUser := facade.NewContextWithUser(context.Background(), nil)
	_, err := linker.Apply(ctxNoUser, validCmd)
	assert.Error(t, err)

	// 2. ApplyTx: command.Validate error
	_, err = linker.ApplyTx(ctx, nil, dto4linkage.HierarchyAttachmentCommand{})
	assert.Error(t, err)

	// 3. ApplyTx: tx == nil || v.adapter == nil
	_, err = linker.ApplyTx(ctx, nil, validCmd)
	assert.Error(t, err)

	nilAdapterLinker := HierarchyAttachmentFacade{}
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	_, err = nilAdapterLinker.ApplyTx(ctx, mockTx, validCmd)
	assert.Error(t, err)

	// 4. ApplyTx: ctx.User() is nil
	_, err = linker.ApplyTx(ctxNoUser, mockTx, validCmd)
	assert.Error(t, err)

	// 5. LoadAttachmentReplay error
	errAdapter := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), replayLoadErr: errors.New("replay load fail")}
	errLinker := NewHierarchyAttachmentFacade(errAdapter)
	_, err = errLinker.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "load hierarchy replay")

	// 6. loadEndpoint child error
	adapterChildErr := newHierarchyTestAdapter(parent)
	linkerChildErr := NewHierarchyAttachmentFacade(adapterChildErr)
	_, err = linkerChildErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "load hierarchy child")

	// 7. ErrHierarchyCorrupt (hierarchyRelation returns existing link)
	adapterCorrupt := newHierarchyTestAdapter(parent, child)
	// Add existing parent role on child pointing to parent
	childEp := adapterCorrupt.endpoints[child]
	_, _ = childEp.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: parent,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterCorrupt.endpoints[child] = childEp
	linkerCorrupt := NewHierarchyAttachmentFacade(adapterCorrupt)
	_, err = linkerCorrupt.Apply(ctx, validCmd)
	assert.ErrorIs(t, err, ErrHierarchyCorrupt)

	// 8. AuthorizeHierarchyAttachment error
	adapterAuthErr := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), authErr: errors.New("auth denied")}
	linkerAuthErr := NewHierarchyAttachmentFacade(adapterAuthErr)
	_, err = linkerAuthErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "hierarchy attachment authorization denied")

	// 9. UpdateHierarchyEndpoint parent error
	adapterParentUpdateErr := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), updateErr: errors.New("parent update fail")}
	linkerParentUpdateErr := NewHierarchyAttachmentFacade(adapterParentUpdateErr)
	_, err = linkerParentUpdateErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "update hierarchy parent")

	// 10. AuditHierarchyAttachment error & empty audit ID
	adapterAuditErr := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), auditErr: errors.New("audit fail")}
	linkerAuditErr := NewHierarchyAttachmentFacade(adapterAuditErr)
	_, err = linkerAuditErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "audit hierarchy attachment")

	adapterAuditEmpty := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), auditEmptyID: true}
	linkerAuditEmpty := NewHierarchyAttachmentFacade(adapterAuditEmpty)
	_, err = linkerAuditEmpty.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "hierarchy attachment audit returned an empty ID")

	// 11. StoreAttachmentReplay error
	adapterStoreErr := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), storeErr: errors.New("store replay fail")}
	linkerStoreErr := NewHierarchyAttachmentFacade(adapterStoreErr)
	_, err = linkerStoreErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "store hierarchy replay")

	// 12. loadEndpoint invalid persisted linkage
	adapterBadLinkage := newHierarchyTestAdapter(parent, child)
	adapterBadLinkage.endpoints[parent] = contract4linkage.HierarchyEndpoint{
		SpaceID: "room",
		Ref:     parent,
		Linkage: dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{"bad_ids"}},
		},
	}
	linkerBadLinkage := NewHierarchyAttachmentFacade(adapterBadLinkage)
	_, err = linkerBadLinkage.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid persisted linkage")

	// 13. UpdateHierarchyEndpoint child error
	adapterChildUpdateErr := &errHierarchyAdapter{hierarchyTestAdapter: newHierarchyTestAdapter(parent, child), updateChildErr: errors.New("child update fail")}
	linkerChildUpdateErr := NewHierarchyAttachmentFacade(adapterChildUpdateErr)
	_, err = linkerChildUpdateErr.Apply(ctx, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "update hierarchy child")

	// 14. rejectCycle multipleParents -> ErrHierarchyCorrupt
	p1, p2, p3 := hierarchyRef("p1"), hierarchyRef("p2"), hierarchyRef("p3")
	adapterMultiParent := newHierarchyTestAdapter(p1, p2, p3, child)
	p1EpMulti := adapterMultiParent.endpoints[p1]
	_, _ = p1EpMulti.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	_, _ = p1EpMulti.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p3,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterMultiParent.endpoints[p1] = p1EpMulti
	linkerMultiParent := NewHierarchyAttachmentFacade(adapterMultiParent)
	_, err = linkerMultiParent.Apply(ctx, hierarchyCommand(p1, child, 0, 0, "r_multi"))
	assert.ErrorIs(t, err, ErrHierarchyCorrupt)

	// 15. rejectCycle ancestor cycle (p1 -> p2 -> p3 -> p2)
	adapterAncestorCycle := newHierarchyTestAdapter(p1, p2, p3, child)
	p1EpCycle := adapterAncestorCycle.endpoints[p1]
	_, _ = p1EpCycle.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterAncestorCycle.endpoints[p1] = p1EpCycle

	p2EpCycle := adapterAncestorCycle.endpoints[p2]
	_, _ = p2EpCycle.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p3,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterAncestorCycle.endpoints[p2] = p2EpCycle

	p3EpCycle := adapterAncestorCycle.endpoints[p3]
	_, _ = p3EpCycle.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterAncestorCycle.endpoints[p3] = p3EpCycle

	linkerAncestorCycle := NewHierarchyAttachmentFacade(adapterAncestorCycle)
	_, err = linkerAncestorCycle.Apply(ctx, hierarchyCommand(p1, child, 0, 0, "r_anc_cycle"))
	assert.Error(t, err)
	// 15b. rejectCycle attachment makes parent its own descendant (*parentRef == parent.Ref)
	adapterParentDescendant := newHierarchyTestAdapter(p1, p2, child)
	p1EpDesc := adapterParentDescendant.endpoints[p1]
	_, _ = p1EpDesc.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterParentDescendant.endpoints[p1] = p1EpDesc
	p2EpDesc := adapterParentDescendant.endpoints[p2]
	_, _ = p2EpDesc.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p1,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterParentDescendant.endpoints[p2] = p2EpDesc
	linkerParentDescendant := NewHierarchyAttachmentFacade(adapterParentDescendant)
	_, err = linkerParentDescendant.Apply(ctx, hierarchyCommand(p1, child, 0, 0, "r_anc_desc"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "attachment makes parent its own descendant")

	// 16. rejectCycle load ancestor error
	adapterLoadAncestorErr := &errHierarchyAdapter{
		hierarchyTestAdapter: newHierarchyTestAdapter(p1, p2, child),
		loadRefErr:           &p2,
	}
	p1EpLoadErr := adapterLoadAncestorErr.endpoints[p1]
	_, _ = p1EpLoadErr.Linkage.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}, RolesToItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleChild}},
	})
	adapterLoadAncestorErr.endpoints[p1] = p1EpLoadErr
	linkerLoadAncestorErr := NewHierarchyAttachmentFacade(adapterLoadAncestorErr)
	_, err = linkerLoadAncestorErr.Apply(ctx, hierarchyCommand(p1, child, 0, 0, "r_anc_load"))
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "load hierarchy ancestor")

	// 17. hierarchyRelation returns nil for non-hierarchy roles
	linksNonHierarchy := dbo4linkage.WithRelatedAndIDs{}
	_, _ = linksNonHierarchy.ApplyDirectedRelationshipAndID(time.Now(), "u1", "room", dbo4linkage.RelationshipItemRolesCommand{
		ItemRef: p2,
		Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse}},
	})
	assert.Nil(t, hierarchyRelation(linksNonHierarchy, p2))
}

func TestMoreSpaceLinkReader_NotFound(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	mockDB := dal.NewDB(mockBackend)
	ctx := facade.WithSneatDB(context.Background(), mockDB)
	link := contract4linkage.DirectedSpaceLink{
		SourceSpaceID: "s1",
		TargetSpaceID: "s2",
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleParent,
			Target: dbo4linkage.RelationshipRoleChild,
		},
	}
	reader := NewSpaceLinkReader()
	hasLink, err := reader.HasDirectedSpaceLink(ctx, link)
	assert.NoError(t, err)
	assert.False(t, hasLink)
}

func TestMoreSpaceLinks_ApplyErrors(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	facadeInstance := NewSpaceLinkFacade(fakeLinkAuthorizer{})
	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("u1"))
	validCmd := dto4linkage.SpaceLinkCommand{
		SourceSpaceID: "s1",
		TargetSpaceID: "s2",
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: dbo4linkage.RelationshipRoleParent,
			Target: dbo4linkage.RelationshipRoleChild,
		},
	}
	// source.apply error (Insert fails)
	mockTxSourceErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxSourceErr.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).Times(2)
	mockTxSourceErr.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("insert source fail"))
	err := facadeInstance.ApplyTx(ctx, mockTxSourceErr, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update source Space Linkage record")

	// target.apply error (second Insert fails)
	mockTxTargetErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxTargetErr.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).Times(2)
	mockTxTargetErr.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)
	mockTxTargetErr.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("insert target fail"))
	err = facadeInstance.ApplyTx(ctx, mockTxTargetErr, validCmd)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update target Space Linkage record")
}

func TestMoreUpdateRelatedItems_Remaining(t *testing.T) {
	spaceID := coretypes.SpaceID("s1")
	targetRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "target")
	sourceRef := dbo4linkage.NewItemRefSameSpace("m1", "c1", "source")
	ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext("u1"))

	// 1. len(RolesToItem) == 0 -> returns nil (line 44)
	itemDataEmptyRoles := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"target": {
					RolesToItem: nil,
				},
			},
		},
	}
	assert.NoError(t, updateItemWithLatestRelationshipsFromRelatedItem(ctx, spaceID, targetRef, sourceRef, itemDataEmptyRoles))

	// 2. tx.Update fails in subpath resolver loop (line 83)
	subpathTargetRef := targetRef
	subpathTargetRef.SubPath = "/sub"
	itemDataSubPath := dbo4linkage.RelatedModules{
		"m1": {
			"c1": {
				"target": {
					SubPaths: map[string]*dbo4linkage.RelatedItem{
						"/sub": {
							RolesToItem: dbo4linkage.RelationshipRoles{
								dbo4linkage.RelationshipRoleParent: &dbo4linkage.RelationshipRole{},
							},
						},
					},
				},
			},
		},
	}
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec dalrecord.Record) error {
		if s, ok := rec.Data().(*dbo4spaceus.SpaceDbo); ok {
			s.Type = coretypes.SpaceTypeTeam
			s.Title = "Space S1"
		}
		return nil
	}).AnyTimes()
	mockTx.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update fail"))
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
		return worker(ctx, mockTx)
	})
	mockDB := dal.NewDB(mockBackend)
	ctxWithDB := facade.NewContextWithUser(facade.WithSneatDB(context.Background(), mockDB), facade.NewUserContext("u1"))
	targetRec := dalrecord.NewRecordWithData(dbo4spaceus.NewSpaceModuleItemKeyFromItemRef(spaceID, targetRef), new(dbo4linkage.WithRelatedAndIDsAndUserID))
	ctxWithResolver := facade.NewContextWithUser(WithRelatedSubPathResolver(ctxWithDB, fakeResolver{
		planned: []dalrecord.Updates{
			{
				Record:  targetRec,
				Updates: []update.Update{update.ByFieldName("field", 1)},
			},
		},
	}), facade.NewUserContext("u1"))
	err := updateItemWithLatestRelationshipsFromRelatedItem(ctxWithResolver, spaceID, subpathTargetRef, sourceRef, itemDataSubPath)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "tx update fail")
}

func TestMoreUpdateItemRelationships_Errors(t *testing.T) {
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("s1")
	req := dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{
			SpaceID: spaceID,
		},
		ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i1"),
	}
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	// 1. txUpdateItemRelationships: UpdateRelatedFields returns error (same ref error)
	reqSameRef := req
	reqSameRef.UpdateRelatedFieldRequest = dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{ItemRef: req.ItemRef},
		},
	}
	mockTx1 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx1.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil)
	params1 := dal4spaceus.NewSpaceWorkerParams(userCtx, spaceID)
	_, err := txUpdateItemRelationships(ctx, mockTx1, params1, reqSameRef)
	assert.Error(t, err)

	// 2. txUpdateItemRelationships: tx.Update fails
	reqSuccess := req
	reqSuccess.UpdateRelatedFieldRequest = dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{
				ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "other"),
				Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
			},
		},
	}
	mockTx2 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx2.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.WithRelatedAndIDs = &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		}
		return nil
	}).Times(2)
	mockTx2.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("tx update fail"))
	params2 := dal4spaceus.NewSpaceWorkerParams(userCtx, spaceID)
	_, err = txUpdateItemRelationships(ctx, mockTx2, params2, reqSuccess)
	assert.Error(t, err)

	// 3. UpdateItemRelationships: UpdateRelatedItemsWithLatestRelationships fails
	memDB := sneatcoretesting.NewMemoryDB()
	spaceKey := dbo4spaceus.NewSpaceKey(spaceID)
	spaceDbo := &dbo4spaceus.SpaceDbo{}
	spaceDbo.Type = coretypes.SpaceTypeFamily
	spaceDbo.Status = dbmodels.StatusActive
	spaceDbo.UserIDs = []string{"u1"}
	spaceDbo.CreatedBy = "u1"
	spaceDbo.CreatedAt = time.Now()
	spaceDbo.UpdatedBy = "u1"
	spaceDbo.UpdatedAt = time.Now()
	spaceDbo.Version = 1
	itemKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, "m1", "c1", "i1")
	itemRec := dalrecord.NewRecordWithData(itemKey, &dbo4linkage.WithRelatedAndIDsAndUserID{
		WithRelatedAndIDs: &dbo4linkage.WithRelatedAndIDs{
			WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
		},
	})
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Insert(c, dalrecord.NewRecordWithData(spaceKey, spaceDbo))
		return tx.Insert(c, itemRec)
	})
	ctxMem := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	// 3. UpdateItemRelationships: UpdateRelatedItemsWithLatestRelationships fails
	mockDB := mock_dal.NewMockBackend(mockCtrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockTx3 := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx3.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record) error {
		if rec.Key().Parent() == nil {
			if s, ok := rec.Data().(*dbo4spaceus.SpaceDbo); ok {
				s.Type = coretypes.SpaceTypeTeam
				s.Title = "Space S1"
			}
			return nil
		}
		rec.SetError(nil)
		if d, ok := rec.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID); ok {
			d.WithRelatedAndIDs = &dbo4linkage.WithRelatedAndIDs{
				WithRelatedIDs: dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}},
				Related: dbo4linkage.RelatedModules{
					"m1": {
						"c1": {
							"i2": &dbo4linkage.RelatedItem{
								RolesToItem: dbo4linkage.RelationshipRoles{
									"spouse": &dbo4linkage.RelationshipRole{},
								},
							},
						},
					},
				},
			}
		}
		return nil
	}).AnyTimes()
	mockTx3.EXPECT().Update(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
		return f(ctx, mockTx3)
	}).Times(1)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).Return(errors.New("tx2 failed")).Times(1)

	ctxMock := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), userCtx)
	reqMock := dto4linkage.UpdateItemRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		ItemRef:      dbo4linkage.NewItemRefSameSpace("m1", "c1", "i1"),
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "i2"),
					Add: &dbo4linkage.RolesCommand{
						RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleSpouse},
					},
				},
			},
		},
	}
	_, err = UpdateItemRelationships(ctxMock, reqMock)
	assert.Error(t, err)

	// 4. UpdateItemRelationships: success when Related is empty
	gotItem, err := UpdateItemRelationships(ctxMem, req)
	assert.NoError(t, err)
	assert.NotNil(t, gotItem.Data)
}

func TestMoreUpdateRelated_TxWorkerAndWorker(t *testing.T) {
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("s1")
	now := time.Now()
	ctxWithUser := facade.NewContextWithUser(ctx, userCtx)

	// 1. updateRelatedTxWorker: UpdateRelatedFields error (same ref error)
	reqSameRef := dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest:    dto4spaceus.SpaceItemRequest{SpaceID: spaceID, ID: "i1"},
		ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: "m1", Collection: "c1"},
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{ItemRef: dbo4linkage.ItemRef{ExtID: const4contactus.ExtensionID, Collection: const4contactus.ContactsCollection, ItemID: "i1"}},
			},
		},
	}
	itemDbo := new(fakeSpaceItemDbo)
	_, _, err := updateRelatedTxWorker(ctxWithUser, nil, now, reqSameRef, new(fakeSpaceModuleDbo), itemDbo)
	assert.Error(t, err)

	// 2. updateRelatedTxWorker: success
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTx.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		d := r.Data().(*dbo4linkage.WithRelatedAndIDsAndUserID)
		d.WithRelatedIDs = dbo4linkage.WithRelatedIDs{RelatedIDs: []string{dbo4linkage.NoRelatedID}}
		return nil
	})
	reqSuccess := dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest:    dto4spaceus.SpaceItemRequest{SpaceID: spaceID, ID: "i1"},
		ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: "m1", Collection: "c1"},
		UpdateRelatedFieldRequest: dto4linkage.UpdateRelatedFieldRequest{
			Related: []dbo4linkage.RelationshipItemRolesCommand{
				{
					ItemRef: dbo4linkage.NewItemRefSameSpace("m1", "c1", "other"),
					Add:     &dbo4linkage.RolesCommand{RolesOfItem: []dbo4linkage.RelationshipRoleID{dbo4linkage.RelationshipRoleParent}},
				},
			},
		},
	}
	itemDboSuccess := new(fakeSpaceItemDbo)
	itemUpdates, recordUpdates, err := updateRelatedTxWorker(ctxWithUser, mockTx, now, reqSuccess, new(fakeSpaceModuleDbo), itemDboSuccess)
	assert.NoError(t, err)
	assert.NotEmpty(t, itemUpdates)
	assert.NotEmpty(t, recordUpdates)

	// 3. UpdateRelatedAndIDsOfSpaceItem: GetRecords fails and worker fails
	factoryMod := coretypes.ExtID("worker_mod")
	RegisterDboFactory(factoryMod, "col1", NewDboFactory(
		func() SpaceItemDboWithRelatedAndIDs { return new(fakeSpaceItemDbo) },
		func() dal4spaceus.SpaceModuleDbo { return new(fakeSpaceModuleDbo) },
	))
	spaceKey := dbo4spaceus.NewSpaceKey(spaceID)
	spaceDbo := &dbo4spaceus.SpaceDbo{}
	spaceDbo.Type = coretypes.SpaceTypeFamily
	spaceDbo.Status = dbmodels.StatusActive
	spaceDbo.UserIDs = []string{"u1"}
	spaceDbo.CreatedBy = "u1"
	spaceDbo.CreatedAt = now
	spaceDbo.UpdatedBy = "u1"
	spaceDbo.UpdatedAt = now
	spaceDbo.Version = 1

	// Records GetRecords fails with mockDB
	mockDB := mock_dal.NewMockBackend(mockCtrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record) error {
		sp := rec.Data().(*dbo4spaceus.SpaceDbo)
		sp.Type = coretypes.SpaceTypeFamily
		sp.UserIDs = []string{"u1"}
		return nil
	}).Times(1)
	mockTxWorker := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	// 1st GetMulti is loadSpaceAndModuleRecords
	mockTxWorker.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	// 2nd GetMulti is params.GetRecords
	mockTxWorker.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("params getrecords err")).Times(1)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, f func(context.Context, dal.ReadwriteTransaction) error, options ...dal.TransactionOption) error {
		return f(ctx, mockTxWorker)
	}).Times(1)
	ctxMockDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), userCtx)
	reqWorker := dto4linkage.UpdateRelatedRequest{
		SpaceItemRequest:    dto4spaceus.SpaceItemRequest{SpaceID: spaceID, ID: "item1"},
		ModuleCollectionRef: coretypes.ModuleCollectionRef{ModuleID: factoryMod, Collection: "col1"},
	}
	assert.Error(t, UpdateRelatedAndIDsOfSpaceItem(ctxMockDB, reqWorker))

	// Worker fails (e.g. updateRelatedTxWorker returns error)
	memDB := sneatcoretesting.NewMemoryDB()
	spaceDbo.UpdatedBy = "u1"
	spaceDbo.UpdatedAt = now
	spaceDbo.Version = 1
	modKey := dbo4spaceus.NewSpaceModuleKey(spaceID, factoryMod)
	itemKey := dbo4spaceus.NewSpaceModuleItemKey(spaceID, factoryMod, "col1", "item1")
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Insert(c, dalrecord.NewRecordWithData(spaceKey, spaceDbo))
		_ = tx.Insert(c, dalrecord.NewRecordWithData(modKey, new(fakeSpaceModuleDbo)))
		return tx.Insert(c, dalrecord.NewRecordWithData(itemKey, new(fakeSpaceItemDbo)))
	})
	ctxWorkerMem := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	reqWorkerFail := reqWorker
	reqWorkerFail.UpdateRelatedFieldRequest = dto4linkage.UpdateRelatedFieldRequest{
		Related: []dbo4linkage.RelationshipItemRolesCommand{
			{ItemRef: dbo4linkage.ItemRef{ExtID: const4contactus.ExtensionID, Collection: const4contactus.ContactsCollection, ItemID: "item1"}},
		},
	}
	assert.Error(t, UpdateRelatedAndIDsOfSpaceItem(ctxWorkerMem, reqWorkerFail))

	// Success with memDB
	reqWorkerSuccess := reqWorker
	assert.NoError(t, UpdateRelatedAndIDsOfSpaceItem(ctxWorkerMem, reqWorkerSuccess))

	// Test gated write policy on UpdateRelatedAndIDsOfSpaceItem (M4)
	gate := "test.gated.linkage"
	spaceDbo.InviteGate = gate
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, dalrecord.NewRecordWithData(spaceKey, spaceDbo))
	})

	// Without authorizer on opted-in gate: denied
	ctxGatedWorker := facade.NewContextWithUser(
		facade.WithSneatDB(contract4spaceus.WithOptedInGate(ctx, gate, nil), memDB),
		userCtx,
	)
	assert.ErrorIs(t, UpdateRelatedAndIDsOfSpaceItem(ctxGatedWorker, reqWorkerSuccess), contract4spaceus.ErrGatedWriteDenied)

	// With authorizer allowing update_related on opted-in gate: succeeds
	authorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
		if params.Action == contract4spaceus.WriteActionUpdateRelated {
			return nil
		}
		return contract4spaceus.ErrGatedWriteDenied
	})
	ctxGatedAllowed := facade.NewContextWithUser(
		facade.WithSneatDB(contract4spaceus.WithOptedInGate(ctx, gate, authorizer), memDB),
		userCtx,
	)
	assert.NoError(t, UpdateRelatedAndIDsOfSpaceItem(ctxGatedAllowed, reqWorkerSuccess))
}
