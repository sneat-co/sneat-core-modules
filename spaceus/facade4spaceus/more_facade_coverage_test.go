package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/dalgo/mocks/mock_dal"
	dalrecord "github.com/dal-go/record"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dal4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/extension"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/slugs"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
	"go.uber.org/mock/gomock"
)

func TestMoreAccessAuthority(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	authority := NewCurrentSpaceAccessAuthority()
	ctx := context.Background()

	// 1. VerifyActiveOrdinarySpace:
	// a. invalid spaceID or unsafe label
	assert.ErrorIs(t, authority.VerifyActiveOrdinarySpace(ctx, "", "module"), facade.ErrUnauthorized)
	assert.ErrorIs(t, authority.VerifyActiveOrdinarySpace(ctx, "valid_space", "INVALID!LABEL"), facade.ErrUnauthorized)

	// b. GetSneatDB fails
	ctxNoDB := facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	})
	assert.Error(t, authority.VerifyActiveOrdinarySpace(ctxNoDB, "valid_space", "module"))

	// c. Space unavailable (db.Get fails or not exists or invalid)
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).Times(1)
	ctxMockDB := facade.WithSneatDB(ctx, dal.NewDB(mockBackend))
	assert.ErrorIs(t, authority.VerifyActiveOrdinarySpace(ctxMockDB, "valid_space", "module"), facade.ErrUnauthorized)

	// d. Space invalid validateOrdinarySpace (e.g. status not active)
	memDB := sneatcoretesting.NewMemoryDB()
	inactiveSpace := dbo4spaceus.NewSpaceEntryWithDbo("inactive_s", newValidSpaceDbo([]string{"u1"}))
	inactiveSpace.Data.Status = "archived"
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, inactiveSpace.Record)
	})
	ctxMemDB := facade.WithSneatDB(ctx, memDB)
	assert.Error(t, authority.VerifyActiveOrdinarySpace(ctxMemDB, "inactive_s", "module"))

	// e. Module not contained in space
	activeSpace := dbo4spaceus.NewSpaceEntryWithDbo("active_s", newValidSpaceDbo([]string{"u1"}))
	activeSpace.Data.Modules = []string{"other_module"}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, activeSpace.Record)
	})
	assert.ErrorIs(t, authority.VerifyActiveOrdinarySpace(ctxMemDB, "active_s", "module"), facade.ErrUnauthorized)

	// 2. AuthorizeCurrentRoles:
	// a. Invalid inputs: empty roles, bad spaceID, empty actorID
	assert.ErrorIs(t, authority.AuthorizeCurrentRoles(ctx, "valid_space", "u1", nil), facade.ErrUnauthorized)
	assert.ErrorIs(t, authority.AuthorizeCurrentRoles(ctx, "", "u1", []string{const4contactus.SpaceMemberRoleOwner}), facade.ErrUnauthorized)
	assert.ErrorIs(t, authority.AuthorizeCurrentRoles(ctx, "valid_space", "", []string{const4contactus.SpaceMemberRoleOwner}), facade.ErrUnauthorized)

	// b. GetSneatDB fails
	assert.Error(t, authority.AuthorizeCurrentRoles(ctxNoDB, "valid_space", "u1", []string{const4contactus.SpaceMemberRoleOwner}))

	// c. Space or actor unavailable (db.GetMulti fails)
	mockBackend2 := mock_dal.NewMockBackend(mockCtrl)
	mockBackend2.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend2.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail")).Times(1)
	ctxMockDB2 := facade.WithSneatDB(ctx, dal.NewDB(mockBackend2))
	assert.ErrorIs(t, authority.AuthorizeCurrentRoles(ctxMockDB2, "valid_space", "u1", []string{const4contactus.SpaceMemberRoleOwner}), facade.ErrUnauthorized)

	// d. Ordinary space validation fails on space
	assert.Error(t, authority.AuthorizeCurrentRoles(ctxMemDB, "inactive_s", "u1", []string{const4contactus.SpaceMemberRoleOwner}))
}

func TestMoreCapabilityAuthorityHelpers(t *testing.T) {
	// isSafeAuthorityLabel branches
	assert.False(t, isSafeAuthorityLabel(""))
	assert.False(t, isSafeAuthorityLabel(strings.Repeat("a", 65)))
	assert.False(t, isSafeAuthorityLabel(" has spaces "))
	assert.False(t, isSafeAuthorityLabel("UpperCase"))
	assert.False(t, isSafeAuthorityLabel("has$symbol"))
	assert.True(t, isSafeAuthorityLabel("valid.label_1-2"))

	// isOpaqueReservationID branches
	assert.False(t, isOpaqueReservationID("short"))
	assert.False(t, isOpaqueReservationID(strings.Repeat("?", 43))) // matches length (43) but invalid base64
	// valid 32 byte base64 raw URL encoded is 43 chars
	validID, err := newOpaqueReservationID()
	require.NoError(t, err)
	assert.True(t, isOpaqueReservationID(validID))

	// newOpaqueReservationID randRead failure
	origRand := randRead
	defer func() { randRead = origRand }()
	randRead = func(b []byte) (n int, err error) {
		return 0, errors.New("entropy error")
	}
	_, err = newOpaqueReservationID()
	assert.Error(t, err)
	randRead = origRand

	// sameCapabilityActivationTransaction nil checks
	assert.False(t, sameCapabilityActivationTransaction(nil, nil))
}

func TestMoreCapabilityAuthority_PlanAndApply(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	authority := NewCapabilityAuthority()
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("club_plan")
	actorID := "u1"

	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	space := dbo4spaceus.NewSpaceEntry(spaceID)
	require.NoError(t, db.Get(ctx, space.Record))

	user := newUserForRename(actorID, space, const4contactus.SpaceMemberRoleOwner)
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, user.Record)
	}))

	ctxWithUser := facade.NewContextWithUser(facade.WithSneatDB(ctx, db), userCtx)
	req := contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: contract4spaceus.ReserveCapabilityRequest{
			SpaceID:    spaceID,
			Capability: "games",
			Purpose:    "testing",
			Stage:      "unit",
			CommandID:  "cmd1",
		},
		RequiredRoles: []string{const4contactus.SpaceMemberRoleOwner},
	}
	now := time.Now()

	// 1. PlanRoleCapabilityActivationInTransaction:
	// a. unauthenticated context
	_, err := authority.PlanRoleCapabilityActivationInTransaction(nil, nil, req, now)
	assert.Error(t, err)

	// b. tx == nil
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, nil, req, now)
	assert.Error(t, err)

	// c. observedAt is zero
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMock, req, time.Time{})
	assert.Error(t, err)

	// d. validateCapabilityRequest fails (bad space ID)
	badReq := req
	badReq.SpaceID = "BAD SPACE ID!"
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMock, badReq, now)
	assert.Error(t, err)

	// e. normalizedRequiredRoles fails
	badRoleReq := req
	badRoleReq.RequiredRoles = []string{"invalid_role"}
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMock, badRoleReq, now)
	assert.Error(t, err)

	// f. tx.GetMulti fails
	txMock.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail")).Times(1)
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMock, req, now)
	assert.Error(t, err)

	// g. validateOrdinarySpace fails (e.g. inactive space)
	txMockInactive := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockInactive.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, records []dalrecord.Record) error {
		for _, r := range records {
			if r.Key().Collection() == dbo4spaceus.SpacesCollection {
				sd := r.Data().(*dbo4spaceus.SpaceDbo)
				*sd = *newValidSpaceDbo([]string{actorID})
				sd.Status = "inactive"
			}
		}
		return nil
	}).Times(1)
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMockInactive, req, now)
	assert.Error(t, err)

	// h. validateCurrentRoles fails (e.g. user missing required role)
	txMockWrongRole := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMockWrongRole.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, records []dalrecord.Record) error {
		for _, r := range records {
			if r.Key().Collection() == dbo4spaceus.SpacesCollection {
				sd := r.Data().(*dbo4spaceus.SpaceDbo)
				*sd = *newValidSpaceDbo([]string{actorID})
				sd.Type = coretypes.SpaceTypeClub
			} else if r.Key().Collection() == dbo4userus.UsersCollection {
				ud := r.Data().(*dbo4userus.UserDbo)
				*ud = *user.Data
				ud.Spaces[string(spaceID)].Roles = []string{const4contactus.SpaceMemberRoleSpectator}
			}
		}
		return nil
	}).Times(1)
	_, err = authority.PlanRoleCapabilityActivationInTransaction(ctxWithUser, txMockWrongRole, req, now)
	assert.Error(t, err)

	// 2. preparedRoleCapabilityActivation.Apply:
	pActivation := &preparedRoleCapabilityActivation{
		space:      space,
		modules:    []string{"games"},
		observedAt: now,
		changed:    false,
		tx:         txMock,
	}
	// a. Apply with nil tx
	assert.Error(t, pActivation.Apply(ctx, nil))
	// b. Apply with zero observedAt
	pActivationZeroTime := &preparedRoleCapabilityActivation{space: space, tx: txMock}
	assert.Error(t, pActivationZeroTime.Apply(ctx, txMock))
	// c. Apply with different tx
	txMockOther := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	assert.Error(t, pActivation.Apply(ctx, txMockOther))
	// d. Apply when not changed returns nil
	assert.NoError(t, pActivation.Apply(ctx, txMock))
	// e. Apply second time returns already applied error
	assert.Error(t, pActivation.Apply(ctx, txMock))

	// f. Apply when changed but space data is invalid
	invalidSpace := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, &dbo4spaceus.SpaceDbo{}) // missing fields
	pActivationInvalid := &preparedRoleCapabilityActivation{
		space:      invalidSpace,
		modules:    []string{"games"},
		observedAt: now,
		changed:    true,
		tx:         txMock,
	}
	assert.Error(t, pActivationInvalid.Apply(ctx, txMock))
}

func TestMoreCapabilityAuthority_ReserveBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	authority := NewCapabilityAuthority()
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("club_reserve")
	actorID := "u1"

	db := sneatcoretesting.NewMemoryDB()
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, actorID)
	ctxWithUser := facade.NewContextWithUser(facade.WithSneatDB(ctx, db), userCtx)

	req := contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    spaceID,
		Capability: "games",
		Purpose:    "testing",
		Stage:      "unit",
		CommandID:  "cmd1",
	}

	// 1. Reserve unauthenticated
	_, err := authority.Reserve(nil, req)
	assert.Error(t, err)

	// 2. Reserve invalid request
	badReq := req
	badReq.Capability = "INVALID!"
	_, err = authority.Reserve(ctxWithUser, badReq)
	assert.Error(t, err)

	// 3. authority not configured (a.now == nil or a.newID == nil)
	unconfAuth := &CapabilityAuthority{}
	_, err = unconfAuth.Reserve(ctxWithUser, req)
	assert.Error(t, err)

	// 4. Invalid TTL (> MaxReservationTTL or <= 0 with negative)
	ttlReq := req
	ttlReq.TTL = 1000 * time.Hour
	_, err = authority.Reserve(ctxWithUser, ttlReq)
	assert.Error(t, err)

	// 5. a.newID error on first call (reservation ID)
	failIDAuth := NewCapabilityAuthority()
	failIDAuth.newID = func() (string, error) {
		return "", errors.New("new id error")
	}
	_, err = failIDAuth.Reserve(ctxWithUser, req)
	assert.Error(t, err)

	// 6. a.newID error on second call (evidence ID)
	callCount := 0
	failEvidenceIDAuth := NewCapabilityAuthority()
	failEvidenceIDAuth.newID = func() (string, error) {
		callCount++
		if callCount == 2 {
			return "", errors.New("evidence id error")
		}
		return newOpaqueReservationID()
	}
	_, err = failEvidenceIDAuth.Reserve(ctxWithUser, req)
	assert.Error(t, err)

	// 7. ReserveRoleCapability / ReserveExistingRoleCapability invalid roles
	roleReq := contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: req,
		RequiredRoles:            []string{"bad_role"},
	}
	_, err = authority.ReserveRoleCapability(ctxWithUser, roleReq)
	assert.Error(t, err)
	_, err = authority.ReserveExistingRoleCapability(ctxWithUser, roleReq)
	assert.Error(t, err)

	// 8. ValidateReservation a.now == nil
	assert.Error(t, unconfAuth.ValidateReservation(ctx, contract4spaceus.Reservation{}))

	// 9. ValidateReservationInTransaction:
	// a. a.now == nil
	assert.Error(t, unconfAuth.ValidateReservationInTransaction(ctx, nil, contract4spaceus.Reservation{}, time.Now()))
	// b. tx == nil
	assert.Error(t, authority.ValidateReservationInTransaction(ctx, nil, contract4spaceus.Reservation{}, time.Now()))
	// c. observedAt is zero
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	assert.Error(t, authority.ValidateReservationInTransaction(ctx, txMock, contract4spaceus.Reservation{}, time.Time{}))
	// d. malformed reservation
	assert.Error(t, authority.ValidateReservationInTransaction(ctx, txMock, contract4spaceus.Reservation{SpaceID: "invalid space!"}, time.Now()))
}

func TestMoreGetSpaceAndListChildSpaces(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("user1")
	spaceID := coretypes.SpaceID("space_get")

	// GetSpace:
	// 1. GetSneatDB fails
	ctxNoDB := facade.NewContextWithUser(facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	}), userCtx)
	_, err := GetSpace(ctxNoDB, spaceID)
	assert.Error(t, err)

	// 2. GetSpaceByID fails (record not found)
	memDB := sneatcoretesting.NewMemoryDB()
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	_, err = GetSpace(ctxMemDB, spaceID)
	assert.Error(t, err)

	// 3. User does not belong to space
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"other_user"}))
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})
	_, err = GetSpace(ctxMemDB, spaceID)
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 4. TxGetSpaceByID
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMock.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).Times(1)
	gotSpace, err := TxGetSpaceByID(ctx, txMock, spaceID)
	assert.NoError(t, err)
	assert.Equal(t, spaceID, gotSpace.ID)

	// ListChildSpaces:
	// 1. GetSpace fails (user does not belong)
	_, err = ListChildSpaces(ctxMemDB, spaceID)
	assert.Error(t, err)

	// 2. GetSpace succeeds but dal.ExecuteQueryAndReadAllToRecords fails
	spaceBelong := dbo4spaceus.NewSpaceEntryWithDbo("space_belong", newValidSpaceDbo([]string{"user1"}))
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceBelong.Record)
	})
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, r dalrecord.Record) error {
		sd := r.Data().(*dbo4spaceus.SpaceDbo)
		*sd = *spaceBelong.Data
		return nil
	}).Times(1)
	mockBackend.EXPECT().ExecuteQueryToRecordsReader(gomock.Any(), gomock.Any()).Return(nil, errors.New("query error")).Times(1)
	ctxQueryFail := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackend)), userCtx)
	_, err = ListChildSpaces(ctxQueryFail, "space_belong")
	assert.Error(t, err)
}

func TestMorePublicSlugBranches(t *testing.T) {
	registerPublicSlugProfile()
	ctx := context.Background()
	userCtx := facade.NewUserContext("user1")
	spaceID := coretypes.SpaceID("space_slug")

	// 1. ResolvePublicSlug using memDB:
	memDB := sneatcoretesting.NewMemoryDB()

	// a. TargetKind is not space (claim with different target kind)
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "other-target", "id1", "other_target_kind")
		return err
	})
	_, err := ResolvePublicSlug(ctx, memDB, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "other-target")
	assert.Error(t, err)

	// b. Claim is tombstoned (via rename)
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "old-slug", "space1", dbo4spaceus.PublicSlugTargetKind)
		if err != nil {
			return err
		}
		_, err = slugs.Rename(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "old-slug", "new-slug", "space1", dbo4spaceus.PublicSlugTargetKind)
		return err
	})
	resolved, err := ResolvePublicSlug(ctx, memDB, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "old-slug")
	assert.NoError(t, err)
	assert.True(t, resolved.Tombstoned)
	assert.Equal(t, slugs.Slug("new-slug"), resolved.SuccessorSlug)

	// c. GetSpaceByID fails (claim points to nonexistent space)
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "ghost-space", "ghost_space_id", dbo4spaceus.PublicSlugTargetKind)
		return err
	})
	_, err = ResolvePublicSlug(ctx, memDB, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "ghost-space")
	assert.Error(t, err)

	// 2. ClaimPublicSlug:
	// a. Request.Validate fails
	_, err = ClaimPublicSlug(nil, dto4spaceus.ClaimPublicSlugRequest{})
	assert.Error(t, err)

	// b. params.GetRecords fails (space not found)
	memDB = sneatcoretesting.NewMemoryDB()
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	claimReq := dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		Slug:         "slug1",
	}
	_, err = ClaimPublicSlug(ctxMemDB, claimReq)
	assert.Error(t, err)

	// c. space already has PublicSlug
	spaceWithSlug := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"user1"}))
	spaceWithSlug.Data.Modules = []string{"communitycentrum"}
	spaceWithSlug.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Scope: slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, Slug: "existing-slug"}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceWithSlug.Record)
	})
	_, err = ClaimPublicSlug(ctxMemDB, claimReq)
	assert.ErrorIs(t, err, ErrPublicSlugAlreadyClaimed)

	// 3. RenamePublicSlug:
	// a. Request.Validate fails
	_, err = RenamePublicSlug(nil, dto4spaceus.RenamePublicSlugRequest{})
	assert.Error(t, err)

	// b. params.GetRecords fails
	renameReq := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "nonexistent"},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "new-slug",
	}
	_, err = RenamePublicSlug(ctxMemDB, renameReq)
	assert.Error(t, err)

	// c. current == nil
	spaceNoSlug := dbo4spaceus.NewSpaceEntryWithDbo("space_no_slug", newValidSpaceDbo([]string{"user1"}))
	spaceNoSlug.Data.Modules = []string{"communitycentrum"}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, spaceNoSlug.Record)
	})
	renameReqNoSlug := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "space_no_slug"},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "new-slug",
	}
	_, err = RenamePublicSlug(ctxMemDB, renameReqNoSlug)
	assert.ErrorIs(t, err, ErrNoPublicSlugToRename)

	// d. namespace mismatch
	renameReqWrongNS := dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    slugs.Namespace{ExtensionID: "other", Kind: "space"},
		NewSlug:      "new-slug",
	}
	_, err = RenamePublicSlug(ctxMemDB, renameReqWrongNS)
	assert.ErrorIs(t, err, facade.ErrBadRequest)
}

func TestMoreSimpleFacadeFunctions(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("user1")
	spaceID := coretypes.SpaceID("space_simple")

	// 1. CreateSpaceItemRequest.Validate
	reqItem := CreateSpaceItemRequest{}
	assert.Error(t, reqItem.Validate())
	reqItem.SpaceRequest = dto4spaceus.SpaceRequest{SpaceID: "s1"}
	assert.NoError(t, reqItem.Validate())

	// 2. SetSpaceTimezone:
	loc, err := time.LoadLocation("UTC")
	require.NoError(t, err)

	memDB := sneatcoretesting.NewMemoryDB()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"user1"}))
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	assert.Panics(t, func() { _, _ = SetSpaceTimezone(nil, "s1", loc) })
	assert.Panics(t, func() { _, _ = SetSpaceTimezone(ctxMemDB, "s1", nil) })

	// a. spaceID is empty
	_, err = SetSpaceTimezone(ctxMemDB, "", loc)
	assert.Error(t, err)

	// b. update timezone
	_, err = SetSpaceTimezone(ctxMemDB, spaceID, loc)
	assert.NoError(t, err)
	// Setting same again has len(updates) == 0
	_, err = SetSpaceTimezone(ctxMemDB, spaceID, loc)
	assert.NoError(t, err)

	// 3. RegisterSpace:
	// a. Validate fails
	_, err = RegisterSpace(ctxMemDB, dto4spaceus.RegisterSpaceRequest{})
	assert.Error(t, err)

	// 4. CreateChildSpace:
	// a. Validate fails
	_, err = CreateChildSpace(ctxMemDB, dto4spaceus.CreateChildSpaceRequest{})
	assert.Error(t, err)

	// b. parent space is already a child space
	childOfChild := dbo4spaceus.NewSpaceEntryWithDbo("child_space", newValidSpaceDbo([]string{"user1"}))
	childOfChild.Data.ParentSpaceID = "grandparent"
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, childOfChild.Record)
	})
	_, err = CreateChildSpace(ctxMemDB, dto4spaceus.CreateChildSpaceRequest{
		SpaceID: "child_space",
		Title:   "Team 1",
	})
	assert.Error(t, err)
}

func TestMoreManagedSpaceDirectory(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	directory := NewCurrentManagedSpaceDirectory()
	userCtx1 := facade.NewUserContext("u1")
	userCtx2 := facade.NewUserContext("u2")

	// 1. Invalid roles or unsafe label
	_, err := directory.ListActiveOrdinarySpacesForRoles(facade.NewContextWithUser(ctx, userCtx1), "INVALID!", []string{const4contactus.SpaceMemberRoleOwner})
	assert.ErrorIs(t, err, facade.ErrUnauthorized)
	_, err = directory.ListActiveOrdinarySpacesForRoles(facade.NewContextWithUser(ctx, userCtx1), "module", []string{"invalid_role"})
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 2. GetSneatDB fails
	ctxNoDB := facade.NewContextWithUser(facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		return nil, errors.New("no db")
	}), userCtx1)
	_, err = directory.ListActiveOrdinarySpacesForRoles(ctxNoDB, "module", []string{const4contactus.SpaceMemberRoleOwner})
	assert.Error(t, err)

	// 3. Actor not found
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).Times(1)
	ctxMockDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackend)), userCtx1)
	_, err = directory.ListActiveOrdinarySpacesForRoles(ctxMockDB, "module", []string{const4contactus.SpaceMemberRoleOwner})
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	newValidUserBrief := func() *dbo4userus.UserSpaceBrief {
		return &dbo4userus.UserSpaceBrief{
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeFamily,
				Status: dbmodels.StatusActive,
			},
			UserContactID: "c1",
			Roles:         []string{const4contactus.SpaceMemberRoleOwner},
		}
	}

	// 4. Actor has invalid space ID
	memDB := sneatcoretesting.NewMemoryDB()
	user := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		SpaceIDs: []string{"INVALID SPACE!"},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			"INVALID SPACE!": newValidUserBrief(),
		},
	})
	user.Data.CountryID = with.UnknownCountryID
	user.Data.Status = "active"
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.CreatedAt = time.Now()
	user.Data.Title = "User 1"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, user.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx1)
	_, err = directory.ListActiveOrdinarySpacesForRoles(ctxMemDB, "module", []string{const4contactus.SpaceMemberRoleOwner})
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 5. Sorting branches: Title comparison (<, >), SpaceID comparison (<, >, ==)
	user2 := dbo4userus.NewUserEntryWithDbo("u2", &dbo4userus.UserDbo{
		SpaceIDs: []string{"s_b", "s_a", "s_c", "s_d"},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			"s_b": newValidUserBrief(),
			"s_a": newValidUserBrief(),
			"s_c": newValidUserBrief(),
			"s_d": newValidUserBrief(),
		},
	})
	user2.Data.CountryID = with.UnknownCountryID
	user2.Data.Status = "active"
	user2.Data.Type = briefs4contactus.ContactTypePerson
	user2.Data.Gender = "unknown"
	user2.Data.AgeGroup = "unknown"
	user2.Data.CreatedAt = time.Now()
	user2.Data.Title = "User 2"
	user2.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	// Create spaces: s_b has title "Alpha", s_a has title "Beta", s_c has title "Beta" (same title as s_a, test SpaceID sort)
	spaceB := dbo4spaceus.NewSpaceEntryWithDbo("s_b", newValidSpaceDbo([]string{"u2"}))
	spaceB.Data.Title = "Alpha"
	spaceB.Data.Modules = []string{"mod"}
	spaceA := dbo4spaceus.NewSpaceEntryWithDbo("s_a", newValidSpaceDbo([]string{"u2"}))
	spaceA.Data.Title = "Beta"
	spaceA.Data.Modules = []string{"mod"}
	spaceC := dbo4spaceus.NewSpaceEntryWithDbo("s_c", newValidSpaceDbo([]string{"u2"}))
	spaceC.Data.Title = "Beta"
	spaceC.Data.Modules = []string{"mod"}
	spaceD := dbo4spaceus.NewSpaceEntryWithDbo("s_d", newValidSpaceDbo([]string{"u2"}))
	spaceD.Data.Title = "Gamma"
	spaceD.Data.Modules = []string{"mod"}

	errTx := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, user2.Record); err != nil {
			return fmt.Errorf("user2 set: %w", err)
		}
		if err := tx.Set(c, spaceB.Record); err != nil {
			return fmt.Errorf("spaceB set: %w", err)
		}
		if err := tx.Set(c, spaceA.Record); err != nil {
			return fmt.Errorf("spaceA set: %w", err)
		}
		if err := tx.Set(c, spaceC.Record); err != nil {
			return fmt.Errorf("spaceC set: %w", err)
		}
		if err := tx.Set(c, spaceD.Record); err != nil {
			return fmt.Errorf("spaceD set: %w", err)
		}
		return nil
	})
	require.NoError(t, errTx)
	ctxMemDB2 := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx2)
	managed, err := directory.ListActiveOrdinarySpacesForRoles(ctxMemDB2, "mod", []string{const4contactus.SpaceMemberRoleOwner})
	assert.NoError(t, err)
	assert.Len(t, managed, 4)
	assert.Equal(t, coretypes.SpaceID("s_b"), managed[0].SpaceID) // "Alpha" first
	assert.Equal(t, coretypes.SpaceID("s_a"), managed[1].SpaceID) // "Beta", s_a < s_c
	assert.Equal(t, coretypes.SpaceID("s_c"), managed[2].SpaceID) // "Beta", s_c > s_a
	assert.Equal(t, coretypes.SpaceID("s_d"), managed[3].SpaceID) // "Gamma"

	// actorHasAnyRole nil brief
	assert.False(t, actorHasAnyRole(nil, []string{"owner"}))
}

func TestMoreUpdateSpaceTitle(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_title")

	// 1. ctx == nil panics
	assert.Panics(t, func() {
		_, _ = UpdateSpaceTitle(nil, dto4spaceus.UpdateSpaceTitleRequest{})
	})

	// 2. Validate fails
	memDB := sneatcoretesting.NewMemoryDB()
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	_, err := UpdateSpaceTitle(ctxMemDB, dto4spaceus.UpdateSpaceTitleRequest{})
	assert.Error(t, err)

	// 3. params.GetRecords fails (space not found)
	req := dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New Title",
	}
	_, err = UpdateSpaceTitle(ctxMemDB, req)
	assert.Error(t, err)

	// 4. Acting user has no space brief -> ErrUnauthorized
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"u1", "u2"}))
	userWithoutBrief := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{},
	})
	userWithoutBrief.Data.CountryID = with.UnknownCountryID
	userWithoutBrief.Data.Status = "active"
	userWithoutBrief.Data.Type = briefs4contactus.ContactTypePerson
	userWithoutBrief.Data.Gender = "unknown"
	userWithoutBrief.Data.AgeGroup = "unknown"
	userWithoutBrief.Data.CreatedAt = time.Now()
	userWithoutBrief.Data.Title = "User 1"
	userWithoutBrief.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	errTx := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, space.Record); err != nil {
			return err
		}
		return tx.Set(c, userWithoutBrief.Record)
	})
	require.NoError(t, errTx)
	_, err = UpdateSpaceTitle(ctxMemDB, req)
	assert.ErrorIs(t, err, facade.ErrUnauthorized)

	// 5. Other user has no brief (continue) or user record not exists (continue) or title matches (continue)
	userWithBrief := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		SpaceIDs: []string{string(spaceID)},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			string(spaceID): {
				SpaceBrief: dbo4spaceus.SpaceBrief{
					Type:   coretypes.SpaceTypeFamily,
					Status: dbmodels.StatusActive,
					Title:  "New Title",
				},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
	})
	userWithBrief.Data.CountryID = with.UnknownCountryID
	userWithBrief.Data.Status = "active"
	userWithBrief.Data.Type = briefs4contactus.ContactTypePerson
	userWithBrief.Data.Gender = "unknown"
	userWithBrief.Data.AgeGroup = "unknown"
	userWithBrief.Data.CreatedAt = time.Now()
	userWithBrief.Data.Title = "User 1"
	userWithBrief.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	// u2 has no space record in DB (!user.Record.Exists() -> continue)
	errTx = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, userWithBrief.Record)
	})
	require.NoError(t, errTx)
	updatedSpace, err := UpdateSpaceTitle(ctxMemDB, req)
	assert.NoError(t, err)
	assert.Equal(t, "New Title", updatedSpace.Data.Title)
}

func TestMoreAddAndRemoveMetrics(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_metrics")

	// 1. AddMetric:
	// a. Validate fails
	assert.Error(t, AddMetric(nil, AddSpaceMetricRequest{}))

	memDB := sneatcoretesting.NewMemoryDB()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"u1"}))
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	// b. AddMetric success
	addReq := AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metric: dbo4spaceus.SpaceMetric{
			Title: "Test Metric",
			Type:  "int",
			Mode:  "personal",
		},
	}
	err := AddMetric(ctxMemDB, addReq)
	assert.NoError(t, err)

	// c. Duplicate metric slug error
	err = AddMetric(ctxMemDB, addReq)
	assert.Error(t, err)

	// 2. RemoveMetrics:
	// a. Validate fails
	assert.Error(t, RemoveMetrics(nil, dto4spaceus.SpaceMetricsRequest{}))

	// b. Remove nonexistent metric (no changed)
	err = RemoveMetrics(ctxMemDB, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metrics:      []string{"nonexistent_metric"},
	})
	assert.NoError(t, err)

	// c. Remove metric (len(metrics) == 0 -> update.DeleteField)
	err = RemoveMetrics(ctxMemDB, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metrics:      []string{"test_metric"},
	})
	assert.NoError(t, err)
}

func TestMoreCreateSpaceBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("creator1")

	// 1. Title == "" and Type == family or personal with existing brief in User.Data
	userWithFamily := dbo4userus.NewUserEntryWithDbo("creator1", &dbo4userus.UserDbo{
		SpaceIDs: []string{"existing_fam"},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			"existing_fam": {
				SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
	})
	userWithFamily.Data.CountryID = with.UnknownCountryID
	userWithFamily.Data.Status = "active"
	userWithFamily.Data.Type = briefs4contactus.ContactTypePerson
	userWithFamily.Data.Gender = "unknown"
	userWithFamily.Data.AgeGroup = "unknown"
	userWithFamily.Data.CreatedAt = time.Now()
	userWithFamily.Data.Title = "Creator 1"
	userWithFamily.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	memDB := sneatcoretesting.NewMemoryDB()
	existingFamSpace := dbo4spaceus.NewSpaceEntryWithDbo("existing_fam", newValidSpaceDbo([]string{"creator1"}))
	errTx := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, userWithFamily.Record); err != nil {
			return err
		}
		return tx.Set(c, existingFamSpace.Record)
	})
	require.NoError(t, errTx)
	ctxFam := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	famRes, err := CreateSpace(ctxFam, dto4spaceus.CreateSpaceRequest{
		Type: coretypes.SpaceTypeFamily,
	})
	assert.NoError(t, err)
	assert.Equal(t, coretypes.SpaceID("existing_fam"), famRes.Space.ID)

	// 2. RequestID tx.Get unexpected error
	mockBackend := mock_dal.NewMockBackend(mockCtrl)
	mockBackend.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockBackend.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, f dal.RWTxWorker, opts ...dal.TransactionOption) error {
		txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
		txMock.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, rec dalrecord.Record) error {
			if rec.Key().String() == contract4authority.PrincipalClaimKey(userWithFamily.ID).String() {
				return dalrecord.ErrRecordNotFound
			}
			if rec.Key().Collection() == dbo4userus.UsersCollection {
				ud := rec.Data().(*dbo4userus.UserDbo)
				*ud = *userWithFamily.Data
				return nil
			}
			return errors.New("unexpected get error")
		}).AnyTimes()
		return f(c, txMock)
	}).Times(1)
	ctxReqIDErr := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockBackend)), userCtx)
	_, err = CreateSpace(ctxReqIDErr, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeClub,
		Title:     "Club 1",
		RequestID: "req_err",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to resolve create-space request")

	// 3. RequestID replay errors:
	// a. creator absent from space userIDs
	spaceNoCreator := dbo4spaceus.NewSpaceEntryWithDbo("sp_replay", newValidSpaceDbo([]string{"other_user"}))
	spaceNoCreator.Data.Type = coretypes.SpaceTypeClub
	spaceNoCreator.Data.Title = "Club Replay"
	spaceNoCreator.Data.CreatedBy = "creator1"
	err = validateIdempotentSpaceReplay(dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeClub,
		Title:     "Club Replay",
		RequestID: "req1",
	}, userWithFamily, spaceNoCreator)
	assert.Error(t, err)

	// b. creator membership incomplete (no brief)
	spaceWithCreator := dbo4spaceus.NewSpaceEntryWithDbo("sp_replay", newValidSpaceDbo([]string{"creator1"}))
	spaceWithCreator.Data.Type = coretypes.SpaceTypeClub
	spaceWithCreator.Data.Title = "Club Replay"
	spaceWithCreator.Data.CreatedBy = "creator1"
	err = validateIdempotentSpaceReplay(dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeClub,
		Title:     "Club Replay",
		RequestID: "req1",
	}, userWithFamily, spaceWithCreator)
	assert.Error(t, err)

	// 4. generateMemberContactID seam error
	origGen := generateMemberContactID
	defer func() { generateMemberContactID = origGen }()
	generateMemberContactID = func(name *person.NameFields, existingIDs []string) (id string, err error) {
		return "", errors.New("generate contact id fail")
	}
	createParams := CreateSpaceParams{User: userWithFamily}
	txDummy := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txDummy.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec dalrecord.Record) error {
		require.Equal(t, contract4authority.PrincipalClaimKey(userWithFamily.ID).String(), rec.Key().String())
		return dalrecord.ErrRecordNotFound
	}).Times(1)
	err = CreateSpaceTxWorker(ctx, txDummy, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeClub,
		Title: "Club Test",
	}, &createParams)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to generate  member ContactID")
	generateMemberContactID = origGen

	// 5. contactusSpaceContributor == nil
	prevContributor := contactusSpaceContributor
	defer func() { contactusSpaceContributor = prevContributor }()
	contactusSpaceContributor = nil

	createParams2 := CreateSpaceParams{User: userWithFamily}
	txGetUnique := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txGetUnique.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
	err = CreateSpaceTxWorker(ctx, txGetUnique, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeClub,
		Title: "Club No Contributor",
	}, &createParams2)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "contactus space contributor is not registered")
	contactusSpaceContributor = prevContributor

	// 6. getUniqueSpaceID max attempts exceeded
	readSessionColliding := mock_dal.NewMockReadSession(mockCtrl)
	readSessionColliding.EXPECT().Get(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	_, err = getUniqueSpaceID(ctx, readSessionColliding, "colliding")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "too many attempts")

	// 7. Request.Type == "work" metrics
	paramsWork := CreateSpaceParams{User: userWithFamily}
	_ = CreateSpaceTxWorker(ctx, txGetUnique, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  "work",
		Title: "Work Space",
	}, &paramsWork)
	assert.NotEmpty(t, paramsWork.Space.Data.Metrics)
}

func TestMoreAccessAuthoritySuspended(t *testing.T) {
	ctx := context.Background()
	userCtx := facade.NewUserContext("user_auth")
	spaceID := coretypes.SpaceID("space_auth")
	memDB := sneatcoretesting.NewMemoryDB()

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"user_auth"}))
	space.Data.Status = "suspended"
	user := dbo4userus.NewUserEntryWithDbo("user_auth", &dbo4userus.UserDbo{
		SpaceIDs: []string{string(spaceID)},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			string(spaceID): {
				SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
	})
	user.Data.CountryID = with.UnknownCountryID
	user.Data.Status = "active"
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.CreatedAt = time.Now()
	user.Data.Title = "User Auth"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Set(c, space.Record)
		return tx.Set(c, user.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	authority := NewCurrentSpaceAccessAuthority()
	err := authority.AuthorizeCurrentRoles(ctxMemDB, spaceID, "user_auth", []string{const4contactus.SpaceMemberRoleOwner})
	assert.Error(t, err)
}

func TestTxUpdateSpaceFailures(t *testing.T) {
	registerPublicSlugProfile()
	origTxUpdate := dal4spaceus.TxUpdateSpace
	defer func() { dal4spaceus.TxUpdateSpace = origTxUpdate }()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_tx_fail")
	memDB := sneatcoretesting.NewMemoryDB()

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"u1"}))
	space.Data.Modules = []string{"communitycentrum"}
	space.Data.PublicSlug = &dbo4spaceus.PublicSlugInfo{Scope: slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, Slug: "old-slug"}
	space.Data.Metrics = []*dbo4spaceus.SpaceMetric{
		{ID: "m1", Title: "Metric 1", Type: "int", Mode: "personal"},
		{ID: "m2", Title: "Metric 2", Type: "int", Mode: "personal"},
	}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	dal4spaceus.TxUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, started time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
		return errors.New("simulated tx update failure")
	}

	// 1. AddMetric TxUpdateSpace fails
	err := AddMetric(ctxMemDB, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metric:       dbo4spaceus.SpaceMetric{Title: "New M", Type: "int", Mode: "personal"},
	})
	assert.Error(t, err)

	// 2. RemoveMetrics TxUpdateSpace fails (also covers len(metrics) > 0 at line 42)
	err = RemoveMetrics(ctxMemDB, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metrics:      []string{"m1"},
	})
	assert.Error(t, err)

	// 3. SetSpaceTimezone TxUpdateSpace fails
	loc, _ := time.LoadLocation("UTC")
	_, err = SetSpaceTimezone(ctxMemDB, spaceID, loc)
	assert.Error(t, err)

	// 4. ClaimPublicSlug TxUpdateSpace fails
	space.Data.PublicSlug = nil
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})
	_, err = ClaimPublicSlug(ctxMemDB, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		Slug:         "new-claim-slug",
	})
	assert.Error(t, err)

	// 5. RenamePublicSlug TxUpdateSpace fails
	dal4spaceus.TxUpdateSpace = origTxUpdate
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "old-slug", string(spaceID), dbo4spaceus.PublicSlugTargetKind)
		return err
	})
	dal4spaceus.TxUpdateSpace = func(ctx context.Context, tx dal.ReadwriteTransaction, started time.Time, space dbo4spaceus.SpaceEntry, updates []update.Update, opts ...dal.Precondition) error {
		return errors.New("simulated tx update failure")
	}
	_, err = RenamePublicSlug(ctxMemDB, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "renamed-slug",
	})
	assert.Error(t, err)

	// 6. RenamePublicSlug renameErr != nil (line 66)
	dal4spaceus.TxUpdateSpace = origTxUpdate
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_, err := slugs.Claim(c, tx, slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"}, "taken-slug", "other_space", dbo4spaceus.PublicSlugTargetKind)
		return err
	})
	_, err = RenamePublicSlug(ctxMemDB, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    slugs.Namespace{ExtensionID: "communitycentrum", Kind: "space"},
		NewSlug:      "taken-slug",
	})
	assert.Error(t, err)

	// 7. AddMetric Validate fails on metric (line 28)
	err = AddMetric(ctxMemDB, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Metric:       dbo4spaceus.SpaceMetric{Title: ""},
	})
	assert.Error(t, err)

	// 8. AddMetric params.GetRecords fails (line 41)
	err = AddMetric(ctxMemDB, AddSpaceMetricRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "nonexistent_space"},
		Metric:       dbo4spaceus.SpaceMetric{Title: "Some Metric", Type: "int", Mode: "personal"},
	})
	assert.Error(t, err)

	// 9. RemoveMetrics params.GetRecords fails (line 20)
	err = RemoveMetrics(ctxMemDB, dto4spaceus.SpaceMetricsRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: "nonexistent_space"},
		Metrics:      []string{"m1"},
	})
	assert.Error(t, err)
}

type emptyUserIDUser struct{}

func (emptyUserIDUser) GetUserID() string { return "   " }

type failWriteTx struct {
	dal.ReadwriteTransaction
	failInsert               bool
	failSet                  bool
	failSetSpace             bool
	failUpdateSpace          bool
	corruptEvidenceValidate  bool
	corruptEvidenceIntegrity bool
}

func (f failWriteTx) GetMulti(ctx context.Context, records []dalrecord.Record) error {
	if err := f.ReadwriteTransaction.GetMulti(ctx, records); err != nil {
		return err
	}
	for _, r := range records {
		if r.Key().Collection() == dbo4spaceus.CapabilityReservationsCollection {
			if f.corruptEvidenceValidate {
				ev := r.Data().(*dbo4spaceus.CapabilityReservationDbo)
				ev.Capability = ""
			}
			if f.corruptEvidenceIntegrity {
				ev := r.Data().(*dbo4spaceus.CapabilityReservationDbo)
				ev.BindingDigest = "WRONG_DIGEST"
			}
		}
	}
	return nil
}

func (f failWriteTx) Insert(ctx context.Context, record dalrecord.Record, opts ...dal.InsertOption) error {
	if f.failInsert && record.Key().Collection() == dbo4spaceus.CapabilityReservationsCollection {
		return errors.New("simulated insert failure")
	}
	return f.ReadwriteTransaction.Insert(ctx, record, opts...)
}

func (f failWriteTx) Set(ctx context.Context, record dalrecord.Record) error {
	if f.failSet && record.Key().Collection() == dbo4spaceus.CapabilityReservationsCollection {
		return errors.New("simulated set failure")
	}
	if f.failSetSpace && record.Key().Collection() == dbo4spaceus.SpacesCollection {
		return errors.New("simulated space set failure")
	}
	return f.ReadwriteTransaction.Set(ctx, record)
}

func (f failWriteTx) Update(ctx context.Context, key *dalrecord.Key, updates []update.Update, preconditions ...dal.Precondition) error {
	if f.failUpdateSpace && key.Collection() == dbo4spaceus.SpacesCollection {
		return errors.New("simulated space update failure")
	}
	return f.ReadwriteTransaction.Update(ctx, key, updates, preconditions...)
}

type failWriteDB struct {
	dal.DB
	failInsert               bool
	failSet                  bool
	failSetSpace             bool
	failUpdateSpace          bool
	corruptEvidenceValidate  bool
	corruptEvidenceIntegrity bool
}

func (f failWriteDB) RunReadwriteTransaction(ctx context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
	return f.DB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return worker(c, failWriteTx{
			ReadwriteTransaction:     tx,
			failInsert:               f.failInsert,
			failSet:                  f.failSet,
			failSetSpace:             f.failSetSpace,
			failUpdateSpace:          f.failUpdateSpace,
			corruptEvidenceValidate:  f.corruptEvidenceValidate,
			corruptEvidenceIntegrity: f.corruptEvidenceIntegrity,
		})
	}, opts...)
}

func TestMoreCapabilityAuthorityExtraBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_cap_extra")
	authority := NewCapabilityAuthority()

	// 1. actorIDFromUserContext empty user ID (line 423)
	emptyCtx := facade.NewContextWithUser(ctx, emptyUserIDUser{})
	_, err := authority.Reserve(emptyCtx, contract4spaceus.ReserveCapabilityRequest{})
	assert.ErrorIs(t, err, facade.ErrUnauthenticated)

	// 2. validateCapabilityRequest empty SpaceID (line 430)
	_, err = authority.Reserve(facade.NewContextWithUser(ctx, userCtx), contract4spaceus.ReserveCapabilityRequest{
		SpaceID: "",
	})
	assert.Error(t, err)

	// 3. validateOrdinarySpace(nil) (line 447)
	assert.Error(t, validateOrdinarySpace(nil))

	// 4. validateCurrentReservationAuthority validateOrdinarySpace fails (line 488)
	badSpace := &dbo4spaceus.SpaceDbo{Status: "suspended"}
	assert.Error(t, validateCurrentReservationAuthority(spaceID, badSpace, nil, "u1", "mod", nil))

	// 5. validateCurrentRoles branches (lines 501, 505)
	validSpace := newValidSpaceDbo([]string{"u1"})
	assert.Error(t, validateCurrentRoles(spaceID, validSpace, nil, "u1", []string{"owner"}))
	actorNoSpaces := &dbo4userus.UserDbo{}
	assert.Error(t, validateCurrentRoles(spaceID, validSpace, actorNoSpaces, "u1", []string{"owner"}))
	actorWithSpaces := &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{},
	}
	assert.Error(t, validateCurrentRoles(spaceID, validSpace, actorWithSpaces, "u1", []string{"owner"}))

	// Setup validDB with space and user for subtests 6, 7, 8, 9
	validDB := sneatcoretesting.NewMemoryDB()
	validSpaceID := coretypes.SpaceID("space_valid_cap")
	insertCapabilitySpace(t, validDB, validSpaceID, coretypes.SpaceTypeClub, dbmodels.StatusActive, "u1")
	spEntry := dbo4spaceus.NewSpaceEntry(validSpaceID)
	_ = validDB.Get(ctx, spEntry.Record)
	uEntry := newUserForRename("u1", spEntry, const4contactus.SpaceMemberRoleOwner)
	_ = validDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, uEntry.Record)
	})
	ctxValid := facade.NewContextWithUserID(facade.WithSneatDB(ctx, validDB), "u1")

	_, err = authority.Reserve(ctxValid, contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    validSpaceID,
		Capability: "mod",
		Purpose:    "test",
		Stage:      "active",
		CommandID:  "cmd_repeat",
	})
	require.NoError(t, err)

	// 6. Stored evidence.Data.Validate() fails (line 252)
	dbCorruptVal := failWriteDB{DB: validDB, corruptEvidenceValidate: true}
	ctxCorruptVal := facade.NewContextWithUserID(facade.WithSneatDB(ctx, dbCorruptVal), "u1")
	_, err = authority.Reserve(ctxCorruptVal, contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    validSpaceID,
		Capability: "mod",
		Purpose:    "test",
		Stage:      "active",
		CommandID:  "cmd_repeat",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "stored capability evidence is invalid")

	// 7. Stored evidence integrity fails (line 255)
	dbCorruptInt := failWriteDB{DB: validDB, corruptEvidenceIntegrity: true}
	ctxCorruptInt := facade.NewContextWithUserID(facade.WithSneatDB(ctx, dbCorruptInt), "u1")
	_, err = authority.Reserve(ctxCorruptInt, contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    validSpaceID,
		Capability: "mod",
		Purpose:    "test",
		Stage:      "active",
		CommandID:  "cmd_repeat",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "capability reservation evidence binding digest is invalid")

	// 8. a. tx.Insert fails (line 289)
	dbFailInsert := failWriteDB{DB: validDB, failInsert: true}
	ctxFailInsert := facade.NewContextWithUserID(facade.WithSneatDB(ctx, dbFailInsert), "u1")
	_, err = authority.Reserve(ctxFailInsert, contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    validSpaceID,
		Capability: "mod",
		Purpose:    "test",
		Stage:      "active",
		CommandID:  "cmd_insert_fail_line289",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "persist capability reservation")

	// 8. b. tx.Set fails during renew (line 269)
	origNow := authority.now
	authority.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	dbFailSet := failWriteDB{DB: validDB, failSet: true}
	ctxFailSet := facade.NewContextWithUserID(facade.WithSneatDB(ctx, dbFailSet), "u1")
	_, err = authority.Reserve(ctxFailSet, contract4spaceus.ReserveCapabilityRequest{
		SpaceID:    validSpaceID,
		Capability: "mod",
		Purpose:    "test",
		Stage:      "active",
		CommandID:  "cmd_repeat",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "renew capability reservation")
	authority.now = origNow

	// 9. ValidateReservationTx lines 353, 356, 366
	validReservationWithRole, err := authority.ReserveRoleCapability(ctxValid, contract4spaceus.ReserveRoleCapabilityRequest{
		ReserveCapabilityRequest: contract4spaceus.ReserveCapabilityRequest{
			SpaceID:    validSpaceID,
			Capability: "mod",
			Purpose:    "test",
			Stage:      "active",
			CommandID:  "cmd_with_role",
		},
		RequiredRoles: []string{const4contactus.SpaceMemberRoleOwner},
	})
	require.NoError(t, err)

	mockTxValidate := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	// a. line 353: GetMulti error
	mockTxValidate.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti fail"))
	err = authority.ValidateReservationInTransaction(ctx, mockTxValidate, validReservationWithRole, time.Now())
	assert.ErrorIs(t, err, ErrCapabilityReservationNotFound)

	// b. line 356: space.Data.Validate() fails
	mockTxValidate.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, records []dalrecord.Record) error {
		for _, r := range records {
			r.SetError(nil)
		}
		return nil
	})
	err = authority.ValidateReservationInTransaction(ctx, mockTxValidate, validReservationWithRole, time.Now())
	assert.ErrorIs(t, err, ErrCapabilityReservationNotFound)

	// c. line 366: actor not found when requiredRoles is not empty
	mockTxValidate.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, records []dalrecord.Record) error {
		return validDB.RunReadwriteTransaction(c, func(tc context.Context, tx dal.ReadwriteTransaction) error {
			return tx.GetMulti(tc, records)
		})
	})
	mockTxValidate.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound)
	err = authority.ValidateReservationInTransaction(ctx, mockTxValidate, validReservationWithRole, time.Now())
	assert.ErrorIs(t, err, ErrCapabilityReservationNotFound)
}

func TestCheckSpaceRoleAuthority_Suspended(t *testing.T) {
	ctx := context.Background()
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("space_suspended_role")
	insertCapabilitySpace(t, db, spaceID, coretypes.SpaceTypeClub, dbmodels.StatusArchived, "u1")
	sp := dbo4spaceus.NewSpaceEntry(spaceID)
	_ = db.Get(ctx, sp.Record)
	user := newUserForRename("u1", sp, const4contactus.SpaceMemberRoleOwner)
	_ = db.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Insert(c, user.Record)
	})
	ctxDB := facade.WithSneatDB(ctx, db)
	auth := NewCurrentSpaceAccessAuthority()
	err := auth.AuthorizeCurrentRoles(ctxDB, spaceID, "u1", []string{const4contactus.SpaceMemberRoleOwner})
	assert.Error(t, err)
}

func TestMoreCreateChildSpaceBranches(t *testing.T) {
	ctx := context.Background()
	// Register the contributor this test needs, and restore the global afterwards,
	// so the result does not depend on which test ran before it (-shuffle).
	registeredBefore := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(registeredBefore) })
	userCtx := facade.NewUserContext("u1")
	parentID := coretypes.SpaceID("space_child_parent")
	memDB := sneatcoretesting.NewMemoryDB()

	parent := dbo4spaceus.NewSpaceEntryWithDbo(parentID, newValidSpaceDbo([]string{"u1"}))
	user := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		SpaceIDs: []string{string(parentID)},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			string(parentID): {
				SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
	})
	user.Data.CountryID = with.UnknownCountryID
	user.Data.Status = "active"
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Gender = "unknown"
	user.Data.AgeGroup = "unknown"
	user.Data.CreatedAt = time.Now()
	user.Data.Title = "User 1"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Set(c, parent.Record)
		return tx.Set(c, user.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)

	// 1. CreateSpace fails when contactusSpaceContributor == nil (line 56)
	prevContributor := contactusSpaceContributor
	contactusSpaceContributor = nil
	_, err := CreateChildSpace(ctxMemDB, dto4spaceus.CreateChildSpaceRequest{
		SpaceID: parentID,
		Title:   "Child Team",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create child space")
	contactusSpaceContributor = prevContributor

	// 2. Idempotent replay resolves to space under a different parent (line 73)
	// Create an existing space under a different parent
	otherChildID := idempotentSpaceID("u1", "req_diff_parent")
	otherChild := dbo4spaceus.NewSpaceEntryWithDbo(otherChildID, newValidSpaceDbo([]string{"u1"}))
	otherChild.Data.Type = coretypes.SpaceTypeTeam
	otherChild.Data.Title = "Different Parent Team"
	otherChild.Data.ParentSpaceID = "different_parent_space"
	otherChild.Data.CreatedBy = "u1"
	user.Data.SpaceIDs = append(user.Data.SpaceIDs, string(otherChildID))
	user.Data.Spaces[string(otherChildID)] = &dbo4userus.UserSpaceBrief{
		SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeTeam, Status: dbmodels.StatusActive, Title: "Different Parent Team"},
		UserContactID: "c1",
		Roles:         []string{const4contactus.SpaceMemberRoleOwner},
	}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Set(c, user.Record)
		return tx.Set(c, otherChild.Record)
	})
	_, err = CreateChildSpace(ctxMemDB, dto4spaceus.CreateChildSpaceRequest{
		SpaceID:   parentID,
		Title:     "Different Parent Team",
		RequestID: "req_diff_parent",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "resolves to a space under a different parent")

	// 3. params.GetRecords fails after CreateSpace (lines 65-66)
	callCount := 0
	ctxFailOnChildLoad := facade.NewContextWithUser(facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		callCount++
		if callCount <= 2 {
			return memDB, nil
		}
		mockDBFail := mock_dal.NewMockBackend(gomock.NewController(t))
		mockDBFail.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
		mockTxFail := mock_dal.NewMockReadwriteTransaction(gomock.NewController(t))
		mockDBFail.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
			func(c context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
				return worker(c, mockTxFail)
			})
		mockTxFail.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, r dalrecord.Record) error {
			if r.Key().Collection() == dbo4userus.UsersCollection {
				r.SetError(nil)
				u := r.Data().(*dbo4userus.UserDbo)
				*u = *user.Data
				return nil
			}
			return dalrecord.ErrRecordNotFound
		}).AnyTimes()
		mockTxFail.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("child space getmulti fail"))
		return dal.NewDB(mockDBFail), nil
	}), userCtx)
	_, err = CreateChildSpace(ctxFailOnChildLoad, dto4spaceus.CreateChildSpaceRequest{
		SpaceID: parentID,
		Title:   "Child Load Fail",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load the child space just created")
}

type errorContactusContributor struct{}

func (errorContactusContributor) BuildSpaceCreationRecords(
	coretypes.SpaceID, string, briefs4contactus.ContactBrief, time.Time, string,
) ([]dalrecord.Record, error) {
	return nil, errors.New("build records failed")
}

func TestMoreCreateSpaceExtraBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	prevContributor := contactusSpaceContributor
	RegisterContactusSpaceContributor(noopContactusContributor{})
	t.Cleanup(func() { RegisterContactusSpaceContributor(prevContributor) })

	ctx := context.Background()
	userCtx := facade.NewUserContext("u_creator")
	memDB := sneatcoretesting.NewMemoryDB()

	user := dbo4userus.NewUserEntryWithDbo("u_creator", &dbo4userus.UserDbo{
		ContactBase: briefs4contactus.ContactBase{
			ContactBrief: briefs4contactus.ContactBrief{
				Type:     briefs4contactus.ContactTypePerson,
				Gender:   "", // triggers line 192: spaceContactBrief.Gender == ""
				AgeGroup: "unknown",
			},
		},
		CreatedFields: with.CreatedFields{
			CreatedAtField: with.CreatedAtField{CreatedAt: time.Now()},
		},
	})
	user.Data.Defaults = &dbo4userus.UserDefaults{
		ShortNames: []briefs4contactus.ShortName{{Name: "Shorty"}}, // triggers line 195
	}
	user.Data.CountryID = with.UnknownCountryID
	user.Data.Status = "active"
	user.Data.Title = "Creator"
	user.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, user.Record)
	})

	// 1. getUniqueSpaceID error (lines 168 & 296)
	mockGetter := mock_dal.NewMockReadSession(mockCtrl)
	mockGetter.EXPECT().Get(gomock.Any(), gomock.Any()).Return(errors.New("db read fail"))
	_, err := getUniqueSpaceID(ctx, mockGetter, "test")
	assert.Error(t, err)

	mockTxGetErr := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockTxGetErr.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, rec dalrecord.Record) error {
		if rec.Key().String() == contract4authority.PrincipalClaimKey(user.ID).String() {
			return dalrecord.ErrRecordNotFound
		}
		return errors.New("db read fail")
	}).AnyTimes()
	paramsGetErr := &CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
	err = CreateSpaceTxWorker(ctx, mockTxGetErr, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeTeam,
		Title: "GetUniqueSpaceID Fail",
	}, paramsGetErr)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to get an unique spaceID")

	// 2. CreateSpaceTxWorker with gender == "" and ShortNames
	txMock := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	txMock.EXPECT().Get(gomock.Any(), gomock.Any()).Return(dalrecord.ErrRecordNotFound).AnyTimes()
	params := &CreateSpaceParams{
		User:    user,
		Changes: new(dalrecord.Changes),
	}
	err = CreateSpaceTxWorker(ctx, txMock, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeTeam,
		Title: "Team With ShortName",
	}, params)
	assert.NoError(t, err)

	// 3. validateIdempotentSpaceReplay space.Data.Validate fails (line 238)
	invalidSpace := dbo4spaceus.NewSpaceEntryWithDbo("sp_inv", &dbo4spaceus.SpaceDbo{})
	err = validateIdempotentSpaceReplay(dto4spaceus.CreateSpaceRequest{}, user, invalidSpace)
	assert.Error(t, err)

	// 4. validateIdempotentSpaceReplay mismatch (line 94)
	validReplaySpace := dbo4spaceus.NewSpaceEntryWithDbo("sp_replay", newValidSpaceDbo([]string{"u_creator"}))
	err = validateIdempotentSpaceReplay(dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeClub}, user, validReplaySpace)
	assert.Error(t, err)

	// 5. params.User.Data.Validate() fails in CreateSpaceTxWorker (line 200)
	userBad := dbo4userus.NewUserEntryWithDbo("u_bad", &dbo4userus.UserDbo{})
	paramsBadUser := &CreateSpaceParams{User: userBad, Changes: new(dalrecord.Changes)}
	err = CreateSpaceTxWorker(ctx, txMock, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeTeam,
		Title: "Bad User Space",
	}, paramsBadUser)
	assert.Error(t, err)

	// 6. contactusSpaceContributor.BuildSpaceCreationRecords fails (line 210)
	RegisterContactusSpaceContributor(errorContactusContributor{})
	paramsContribFail := &CreateSpaceParams{
		User:    user,
		Changes: new(dalrecord.Changes),
	}
	err = CreateSpaceTxWorker(ctx, txMock, time.Now(), dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeFamily,
		Title: "Contrib Fail",
	}, paramsContribFail)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to build contactus records")
	RegisterContactusSpaceContributor(noopContactusContributor{})

	// 7. dal.ApplyChanges fails in CreateSpace (line 62)
	mockDB := mock_dal.NewMockBackend(mockCtrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockTxFailInsert := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(c context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
			return worker(c, mockTxFailInsert)
		})
	mockTxFailInsert.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, r dalrecord.Record) error {
		if r.Key().Collection() == dbo4userus.UsersCollection {
			r.SetError(nil)
			u := r.Data().(*dbo4userus.UserDbo)
			*u = *user.Data
			u.Gender = "unknown"
			u.AgeGroup = "unknown"
			return nil
		}
		r.SetError(dalrecord.ErrRecordNotFound)
		return dalrecord.ErrRecordNotFound
	}).AnyTimes()
	mockTxFailInsert.EXPECT().InsertMulti(gomock.Any(), gomock.Any()).Return(errors.New("apply changes insert error")).AnyTimes()
	mockTxFailInsert.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(errors.New("apply changes insert error")).AnyTimes()
	ctxMockFail := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), userCtx)
	_, err = CreateSpace(ctxMockFail, dto4spaceus.CreateSpaceRequest{
		Type:  coretypes.SpaceTypeTeam,
		Title: "Apply Changes Fail",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to apply changes returned by CreateSpaceTxWorker")

	// 8. validateIdempotentSpaceReplay fails inside CreateSpace (line 94)
	dummySpace := dbo4spaceus.NewSpaceEntryWithDbo("dummy_sp", newValidSpaceDbo([]string{"u_creator"}))
	uCreator := newUserForRename("u_creator", dummySpace, const4contactus.SpaceMemberRoleOwner)
	otherUserReplaySpace := dbo4spaceus.NewSpaceEntryWithDbo("sp_diff_user", newValidSpaceDbo([]string{"other_user"}))
	otherUserReplaySpace.Data.CreatedBy = "other_user"
	otherUserReplaySpace.Data.Type = coretypes.SpaceTypeTeam
	otherUserReplaySpace.Data.Title = "Replay Title"
	replaySpaceID := idempotentSpaceID("u_creator", "req_replay_diff")
	existingReplaySpace := dbo4spaceus.NewSpaceEntryWithDbo(replaySpaceID, otherUserReplaySpace.Data)
	require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, uCreator.Record); err != nil {
			return err
		}
		return tx.Set(c, existingReplaySpace.Record)
	}))
	ctxMemUser := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	_, err = CreateSpace(ctxMemUser, dto4spaceus.CreateSpaceRequest{
		Type:      coretypes.SpaceTypeTeam,
		Title:     "Replay Title",
		RequestID: "req_replay_diff",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "was already used for a different space creation request")
}

func TestMoreListChildSpacesDBError(t *testing.T) {
	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_child_db_err")
	memDB := sneatcoretesting.NewMemoryDB()

	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"u1"}))
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(c, space.Record)
	})

	callCount := 0
	ctxDB := facade.NewContextWithUser(facade.WithSneatDBProvider(ctx, func(context.Context) (dal.DB, error) {
		callCount++
		if callCount == 1 {
			return memDB, nil
		}
		return nil, errors.New("second call db error")
	}), userCtx)

	_, err := ListChildSpaces(ctxDB, spaceID)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "second call db error")
}

func TestMoreDirectoryGetMultiError(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	directory := NewCurrentManagedSpaceDirectory()

	mockDB := mock_dal.NewMockBackend(mockCtrl)

	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockDB.EXPECT().Get(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, r dalrecord.Record) error {
		r.SetError(nil)
		u := r.Data().(*dbo4userus.UserDbo)
		u.SpaceIDs = []string{"s1"}
		u.Spaces = map[string]*dbo4userus.UserSpaceBrief{
			"s1": {
				SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		}
		u.CountryID = with.UnknownCountryID
		u.Status = "active"
		u.Type = briefs4contactus.ContactTypePerson
		u.Gender = "unknown"
		u.AgeGroup = "unknown"
		u.CreatedAt = time.Now()
		u.Title = "User 1"
		u.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}
		return nil
	})
	mockDB.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("getmulti directory error"))

	ctxMock := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), userCtx)
	_, err := directory.ListActiveOrdinarySpacesForRoles(ctxMock, "mod", []string{const4contactus.SpaceMemberRoleOwner})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "read current Space directory")
}

func TestMoreRegisterSpaceFailures(t *testing.T) {
	ctxReg := setupRegisterSpace(t)

	// 1. CreateSpace fails in RegisterSpace (line 74)
	extension.NewExtension(coretypes.ExtID("ext_reg_fail"), extension.RegisterSpaceProfile(extension.SpaceRegistrationProfile{
		SpaceType: coretypes.SpaceTypeCompany,
	}))
	prevContributor := contactusSpaceContributor
	contactusSpaceContributor = nil
	_, err := RegisterSpace(ctxReg, dto4spaceus.RegisterSpaceRequest{
		ExtensionID: "ext_reg_fail",
		Title:       "Company Fail",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create space for extension")
	contactusSpaceContributor = prevContributor

	// 2. configureRegisteredSpace params.GetRecords fails (line 99)
	resp := dto4spaceus.RegisterSpaceResponse{SpaceID: "nonexistent_space"}
	err = configureRegisteredSpace(ctxReg, dto4spaceus.RegisterSpaceRequest{ExtensionID: "ext_reg_fail", Title: "Test"}, extension.SpaceRegistrationProfile{}, &resp)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load the space just created")
}

func TestMoreUpdateSpaceTitleExtraBranches(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	defer mockCtrl.Finish()

	ctx := context.Background()
	userCtx := facade.NewUserContext("u1")
	spaceID := coretypes.SpaceID("space_title_extra")

	// 1. tx.GetMulti fails (line 45)
	mockDB := mock_dal.NewMockBackend(mockCtrl)
	mockDB.EXPECT().Adapter().Return(dal.NewAdapter("test", "0")).AnyTimes()
	mockTx := mock_dal.NewMockReadwriteTransaction(mockCtrl)
	mockDB.EXPECT().RunReadwriteTransaction(gomock.Any(), gomock.Any()).DoAndReturn(
		func(c context.Context, worker dal.RWTxWorker, opts ...dal.TransactionOption) error {
			return worker(c, mockTx)
		})
	mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).DoAndReturn(func(c context.Context, records []dalrecord.Record) error {
		for _, r := range records {
			r.SetError(nil)
			if r.Key().Collection() == dbo4spaceus.SpacesCollection {
				sp := r.Data().(*dbo4spaceus.SpaceDbo)
				*sp = *newValidSpaceDbo([]string{"u1"})
			}
		}
		return nil
	})
	mockTx.EXPECT().GetMulti(gomock.Any(), gomock.Any()).Return(errors.New("userrecords getmulti error"))
	ctxMock := facade.NewContextWithUser(facade.WithSneatDB(ctx, dal.NewDB(mockDB)), userCtx)
	_, err := UpdateSpaceTitle(ctxMock, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "New Title",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load space users")

	// 2. Other user has brief == nil (line 60 continue)
	memDB := sneatcoretesting.NewMemoryDB()
	space := dbo4spaceus.NewSpaceEntryWithDbo(spaceID, newValidSpaceDbo([]string{"u1", "u2"}))
	u1 := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{
		SpaceIDs: []string{string(spaceID)},
		Spaces: map[string]*dbo4userus.UserSpaceBrief{
			string(spaceID): {
				SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeFamily, Status: dbmodels.StatusActive, Title: "Old Title"},
				UserContactID: "c1",
				Roles:         []string{const4contactus.SpaceMemberRoleOwner},
			},
		},
	})
	u1.Data.CountryID = with.UnknownCountryID
	u1.Data.Status = "active"
	u1.Data.Type = briefs4contactus.ContactTypePerson
	u1.Data.Gender = "unknown"
	u1.Data.AgeGroup = "unknown"
	u1.Data.CreatedAt = time.Now()
	u1.Data.Title = "User 1"
	u1.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	// u2 has NO space brief for spaceID (Spaces is empty)
	u2 := dbo4userus.NewUserEntryWithDbo("u2", &dbo4userus.UserDbo{
		Spaces: map[string]*dbo4userus.UserSpaceBrief{},
	})
	u2.Data.CountryID = with.UnknownCountryID
	u2.Data.Status = "active"
	u2.Data.Type = briefs4contactus.ContactTypePerson
	u2.Data.Gender = "unknown"
	u2.Data.AgeGroup = "unknown"
	u2.Data.CreatedAt = time.Now()
	u2.Data.Title = "User 2"
	u2.Data.Created.Client = dbmodels.RemoteClientInfo{HostOrApp: "app", RemoteAddr: "127.0.0.1"}

	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		_ = tx.Set(c, space.Record)
		_ = tx.Set(c, u1.Record)
		return tx.Set(c, u2.Record)
	})
	ctxMemDB := facade.NewContextWithUser(facade.WithSneatDB(ctx, memDB), userCtx)
	updated, err := UpdateSpaceTitle(ctxMemDB, dto4spaceus.UpdateSpaceTitleRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Title:        "Updated New Title",
	})
	assert.NoError(t, err)
	assert.Equal(t, "Updated New Title", updated.Data.Title)
}

func TestMoreRenamePublicSlugBranches(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	spaceID := coretypes.SpaceID("sp_rename_branches")
	space := newSpaceForPublicSlug(spaceID, testUserID)
	insertPublicSlugFixtures(t, db, space.Record)

	otherSpaceID := coretypes.SpaceID("sp_other_slug")
	otherSpace := newSpaceForPublicSlug(otherSpaceID, testUserID)
	insertPublicSlugFixtures(t, db, otherSpace.Record)

	ctx := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), db), testUserID)
	_, err := ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "slug-original",
	})
	require.NoError(t, err)

	_, err = ClaimPublicSlug(ctx, dto4spaceus.ClaimPublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: otherSpaceID},
		Namespace:    publicSlugNamespace,
		Slug:         "slug-taken",
	})
	require.NoError(t, err)

	// 1. renameErr != nil (line 66)
	_, err = RenamePublicSlug(ctx, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "slug-taken",
	})
	assert.Error(t, err)
	assert.True(t, slugs.IsSlugTaken(err))

	// 2. TxUpdateSpace fails (line 74)
	dbFailSet := failWriteDB{DB: db, failUpdateSpace: true}
	ctxFailSet := facade.NewContextWithUserID(facade.WithSneatDB(context.Background(), dbFailSet), testUserID)
	_, err = RenamePublicSlug(ctxFailSet, dto4spaceus.RenamePublicSlugRequest{
		SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spaceID},
		Namespace:    publicSlugNamespace,
		NewSlug:      "slug-new-valid",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to store renamed public slug on space record")
}
