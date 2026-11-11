package facade4linkage

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpaceLinkOwnerAuthorizer_GatedWritePolicy(t *testing.T) {
	const (
		spaceAID = coretypes.SpaceID("space_link_a")
		spaceBID = coretypes.SpaceID("space_link_b")
		actorID  = "dual_owner_user"
	)

	createFixture := func(t *testing.T, gateA, gateB string) (dal.DB, facade.ContextWithUser, SpaceLinkFacade) {
		t.Helper()
		memDB := sneatcoretesting.NewMemoryDB()
		ctx := facade.WithSneatDB(context.Background(), memDB)

		now := time.Now()
		// Seed user with owner roles on both spaces
		user := &dbo4userus.UserDbo{
			ContactBase: briefs4contactus.ContactBase{
				ContactBrief: briefs4contactus.ContactBrief{
					Type:     briefs4contactus.ContactTypePerson,
					Gender:   "unknown",
					AgeGroup: "unknown",
				},
				Status: dbmodels.StatusActive,
			},
			Spaces: map[string]*dbo4userus.UserSpaceBrief{
				string(spaceAID): {
					UserContactID: "contact_a",
					SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Space A", Status: dbmodels.StatusActive},
					Roles:         []string{"owner"},
				},
				string(spaceBID): {
					UserContactID: "contact_b",
					SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Title: "Space B", Status: dbmodels.StatusActive},
					Roles:         []string{"owner"},
				},
			},
			SpaceIDs: []string{string(spaceAID), string(spaceBID)},
		}
		user.Title = "Dual Owner"
		user.CreatedAt = now
		user.CreatedBy = actorID
		user.UpdatedAt = now
		user.UpdatedBy = actorID
		user.Created = dbmodels.CreatedInfo{
			Client: dbmodels.RemoteClientInfo{
				HostOrApp:  "test-app",
				RemoteAddr: "127.0.0.1",
			},
		}
		user.Version = 1
		userEntry := dbo4userus.NewUserEntryWithDbo(actorID, user)

		// Seed space A
		spaceA := &dbo4spaceus.SpaceDbo{
			InviteGate: gateA,
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeGroup,
				Title:  "Space A",
				Status: dbmodels.StatusActive,
			},
			UserIDs: []string{actorID},
		}
		spaceA.CreatedAt = now
		spaceA.CreatedBy = actorID
		spaceA.UpdatedAt = now
		spaceA.UpdatedBy = actorID
		spaceA.Version = 1
		spaceAEntry := dbo4spaceus.NewSpaceEntryWithDbo(spaceAID, spaceA)

		// Seed space B
		spaceB := &dbo4spaceus.SpaceDbo{
			InviteGate: gateB,
			SpaceBrief: dbo4spaceus.SpaceBrief{
				Type:   coretypes.SpaceTypeGroup,
				Title:  "Space B",
				Status: dbmodels.StatusActive,
			},
			UserIDs: []string{actorID},
		}
		spaceB.CreatedAt = now
		spaceB.CreatedBy = actorID
		spaceB.UpdatedAt = now
		spaceB.UpdatedBy = actorID
		spaceB.Version = 1
		spaceBEntry := dbo4spaceus.NewSpaceEntryWithDbo(spaceBID, spaceB)

		require.NoError(t, memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
			if err := tx.Set(c, userEntry.Record); err != nil {
				return err
			}
			if err := tx.Set(c, spaceAEntry.Record); err != nil {
				return err
			}
			return tx.Set(c, spaceBEntry.Record)
		}))

		uCtx := facade.NewContextWithUserID(ctx, actorID)
		authorizer := NewSpaceLinkOwnerAuthorizer(facade4spaceus.NewCurrentSpaceAccessAuthority())
		linkFacade := NewSpaceLinkFacade(authorizer)
		return memDB, uCtx, linkFacade
	}

	readLinkage := func(ctx context.Context, db dal.DB, spaceID coretypes.SpaceID) (*dbo4linkage.WithRelatedAndIDs, bool, error) {
		key := dbo4spaceus.NewSpaceModuleKey(spaceID, const4linkage.ExtensionID)
		data := new(dbo4linkage.WithRelatedAndIDs)
		rec := dalrecord.NewRecordWithData(key, data)
		err := db.Get(ctx, rec)
		if err != nil {
			if dalrecord.IsNotFound(err) {
				return nil, false, nil
			}
			return nil, false, err
		}
		return data, rec.Exists(), nil
	}

	cmdAdd := dto4linkage.SpaceLinkCommand{
		Action:        dto4linkage.SpaceLinkActionAdd,
		SourceSpaceID: spaceAID,
		TargetSpaceID: spaceBID,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: "project_child",
			Target: "project_parent",
		},
	}
	cmdRemove := dto4linkage.SpaceLinkCommand{
		Action:        dto4linkage.SpaceLinkActionRemove,
		SourceSpaceID: spaceAID,
		TargetSpaceID: spaceBID,
		Roles: dto4linkage.SpaceLinkRolePair{
			Source: "project_child",
			Target: "project_parent",
		},
	}

	t.Run("legacy ungated dual-owner link and unlink succeed", func(t *testing.T) {
		db, uCtx, linkFacade := createFixture(t, "", "")

		// Link
		err := linkFacade.Apply(uCtx, cmdAdd)
		require.NoError(t, err)

		linkA, existsA, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.True(t, existsA)
		assert.NotEmpty(t, linkA.Related)

		linkB, existsB, err := readLinkage(uCtx, db, spaceBID)
		require.NoError(t, err)
		assert.True(t, existsB)
		assert.NotEmpty(t, linkB.Related)

		// Unlink
		err = linkFacade.Apply(uCtx, cmdRemove)
		require.NoError(t, err)

		linkAAfter, _, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.Empty(t, linkAAfter.Related)
	})

	t.Run("opted-in denying gate on source only blocks link and unlink, graphs unchanged", func(t *testing.T) {
		const denyGate = "test_deny_src_gate"
		db, uCtx, linkFacade := createFixture(t, denyGate, "")

		// Register deny policy on source gate
		uCtxWithGate := contract4spaceus.WithOptedInGate(uCtx, denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
			func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
				return contract4spaceus.ErrGatedWriteDenied
			},
		))

		// Attempt link
		err := linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdAdd)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrGatedWriteDenied))

		// Verify neither linkage doc exists
		_, existsA, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.False(t, existsA)
		_, existsB, err := readLinkage(uCtx, db, spaceBID)
		require.NoError(t, err)
		assert.False(t, existsB)

		// Seed a pre-existing link with ungated context first
		err = linkFacade.Apply(uCtx, cmdAdd)
		require.NoError(t, err)
		snapA, existsA, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		require.True(t, existsA)

		// Attempt unlink with denying gate
		err = linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdRemove)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrGatedWriteDenied))

		// Verify link A is unchanged
		linkAAfter, existsAAfter, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.True(t, existsAAfter)
		assert.Equal(t, snapA.Related, linkAAfter.Related)
	})

	t.Run("opted-in denying gate on target only blocks link and unlink, graphs unchanged", func(t *testing.T) {
		const denyGate = "test_deny_tgt_gate"
		db, uCtx, linkFacade := createFixture(t, "", denyGate)

		uCtxWithGate := contract4spaceus.WithOptedInGate(uCtx, denyGate, contract4spaceus.GatedWriteAuthorizerFunc(
			func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
				return contract4spaceus.ErrGatedWriteDenied
			},
		))

		// Attempt link
		err := linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdAdd)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrGatedWriteDenied))

		// Both linkage docs do not exist
		_, existsA, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.False(t, existsA)
		_, existsB, err := readLinkage(uCtx, db, spaceBID)
		require.NoError(t, err)
		assert.False(t, existsB)

		// Seed link with ungated context
		err = linkFacade.Apply(uCtx, cmdAdd)
		require.NoError(t, err)

		// Attempt unlink with denying gate
		err = linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdRemove)
		require.Error(t, err)
		assert.True(t, errors.Is(err, contract4spaceus.ErrGatedWriteDenied))
	})

	t.Run("gate policy receives actual write transaction, actor, action, and payload", func(t *testing.T) {
		const inspectGate = "test_inspect_gate"
		db, uCtx, linkFacade := createFixture(t, inspectGate, "")

		var observedTx dal.ReadSession
		var observedParams contract4spaceus.GatedWriteParams

		uCtxWithGate := contract4spaceus.WithOptedInGate(uCtx, inspectGate, contract4spaceus.GatedWriteAuthorizerFunc(
			func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
				observedTx = tx
				observedParams = params
				// Verify active transaction can read from DB
				sp := dbo4spaceus.NewSpaceEntry(params.SpaceID)
				if err := tx.Get(ctx, sp.Record); err != nil {
					return err
				}
				if !sp.Record.Exists() {
					return errors.New("space missing in tx")
				}
				return nil
			},
		))

		err := linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdAdd)
		require.NoError(t, err)

		assert.NotNil(t, observedTx, "policy must receive the active write transaction")
		assert.Equal(t, contract4spaceus.WriteActionLinkSpace, observedParams.Action)
		assert.Equal(t, actorID, observedParams.ActorUserID)
		assert.Equal(t, inspectGate, observedParams.Gate)
		assert.Equal(t, spaceAID, observedParams.SpaceID)

		payload, ok := observedParams.Payload.(contract4spaceus.SpaceLinkPayload)
		require.True(t, ok)
		assert.Equal(t, string(cmdAdd.Action), payload.Action)
		assert.Equal(t, spaceAID, payload.SourceSpace)
		assert.Equal(t, spaceBID, payload.TargetSpace)
		assert.Equal(t, "project_child", payload.SourceRole)
		assert.Equal(t, "project_parent", payload.TargetRole)

		// Unlink check
		err = linkFacade.Apply(facade.NewContextWithUserID(uCtxWithGate, actorID), cmdRemove)
		require.NoError(t, err)
		assert.Equal(t, contract4spaceus.WriteActionUnlinkSpace, observedParams.Action)

		_, existsA, err := readLinkage(uCtx, db, spaceAID)
		require.NoError(t, err)
		assert.True(t, existsA)
	})

	t.Run("missing space in transaction fails closed", func(t *testing.T) {
		_, uCtx, linkFacade := createFixture(t, "", "")

		cmdBadSource := cmdAdd
		cmdBadSource.SourceSpaceID = "nonexistent_space"
		err := linkFacade.Apply(uCtx, cmdBadSource)
		require.Error(t, err)
	})

	t.Run("reserved role refusal preserved before graph mutation", func(t *testing.T) {
		_, uCtx, linkFacade := createFixture(t, "", "")

		cmdReserved := cmdAdd
		cmdReserved.Roles.Source = const4linkage.SpaceLinkRoleWindowHost
		err := linkFacade.Apply(uCtx, cmdReserved)
		require.Error(t, err)
		assert.True(t, errors.Is(err, facade.ErrForbidden))
	})
}
