// Copyright 2026 Sneat.app

package facade4invitus

import (
	"context"
	"testing"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/invitus/dbo4invitus"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/with"
)

func TestGatedWrite_RevokeSpaceInvites(t *testing.T) {
	gate := "test.gated.revoke"

	t.Run("ungated space: revoke succeeds", func(t *testing.T) {
		f := newRevokeFixture(t, revokeOwnerID)
		resp, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID},
			InviteID:     "pending",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, resp.RevokedCount)
		assert.Equal(t, dbo4invitus.InviteStatusRevoked, f.status(t, "pending"))
	})

	t.Run("non-opted-in gate (DataTug): revoke succeeds (legacy compatible)", func(t *testing.T) {
		f := newRevokeFixture(t, revokeOwnerID)
		space := dbo4spaceus.NewSpaceEntry(revokeSpaceID)
		require.NoError(t, f.db.Get(f.ctx, space.Record))
		space.Data.InviteGate = "datatug.project_join"
		require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))

		resp, err := RevokeSpaceInvites(f.ctx, RevokeSpaceInvitesRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID},
			InviteID:     "pending",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, resp.RevokedCount)
		assert.Equal(t, dbo4invitus.InviteStatusRevoked, f.status(t, "pending"))
	})

	t.Run("opted-in gate: revoke without authorizer is denied (M2)", func(t *testing.T) {
		f := newRevokeFixture(t, revokeOwnerID)
		space := dbo4spaceus.NewSpaceEntry(revokeSpaceID)
		require.NoError(t, f.db.Get(f.ctx, space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))

		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(f.ctx, gate, nil), revokeOwnerID)
		_, err := RevokeSpaceInvites(ctxGated, RevokeSpaceInvitesRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID},
			InviteID:     "pending",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
		assert.Equal(t, dbo4invitus.InviteStatusPending, f.status(t, "pending"))
	})

	t.Run("opted-in gate: GateOwner alone does NOT grant revoke permission (M2)", func(t *testing.T) {
		f := newRevokeFixture(t, revokeOwnerID)
		space := dbo4spaceus.NewSpaceEntry(revokeSpaceID)
		require.NoError(t, f.db.Get(f.ctx, space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))

		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(f.ctx, gate, nil), revokeOwnerID)
		ctxWithOwner := facade.NewContextWithUserID(contract4spaceus.WithGateOwner(ctxGated, contract4spaceus.TrustedGateOwner{
			GateValue:          gate,
			ModuleValue:        "commitius",
			CreatorUserIDValue: revokeOwnerID,
		}), revokeOwnerID)

		_, err := RevokeSpaceInvites(ctxWithOwner, RevokeSpaceInvitesRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID},
			InviteID:     "pending",
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
		assert.Equal(t, dbo4invitus.InviteStatusPending, f.status(t, "pending"))
	})

	t.Run("opted-in gate: explicit authorizer allows revoke", func(t *testing.T) {
		f := newRevokeFixture(t, revokeOwnerID)
		space := dbo4spaceus.NewSpaceEntry(revokeSpaceID)
		require.NoError(t, f.db.Get(f.ctx, space.Record))
		space.Data.InviteGate = gate
		require.NoError(t, f.db.RunReadwriteTransaction(f.ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(txCtx, space.Record)
		}))

		authorizer := contract4spaceus.GatedWriteAuthorizerFunc(func(ctx context.Context, tx dal.ReadSession, params contract4spaceus.GatedWriteParams) error {
			if params.Action == contract4spaceus.WriteActionRevokeInvites {
				return nil
			}
			return contract4spaceus.ErrGatedWriteDenied
		})
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(f.ctx, gate, authorizer), revokeOwnerID)

		resp, err := RevokeSpaceInvites(ctxGated, RevokeSpaceInvitesRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: revokeSpaceID},
			InviteID:     "pending",
		})
		require.NoError(t, err)
		assert.Equal(t, 1, resp.RevokedCount)
		assert.Equal(t, dbo4invitus.InviteStatusRevoked, f.status(t, "pending"))
	})
}

func TestGatedWrite_CreateMassInvite(t *testing.T) {
	gate := "test.gated.mass"

	t.Run("opted-in gated space refuses mass invite without authorizer (M2)", func(t *testing.T) {
		db := sneatcoretesting.NewMemoryDB()
		spID := coretypes.SpaceID("spmasscm")
		space := revokeTestSpace(revokeOwnerID)
		space.ID = spID
		space.Data.InviteGate = gate
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Insert(ctx, space.Record)
		}))

		ctx := newRevokeFixture(t, revokeOwnerID).ctx
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), revokeOwnerID)
		service := &Service{
			db: db,
			contactusAccess: &gatedWriteFakeContactusAccess{
				runSpaceContactsTx: func(ctx facade.ContextWithUser, req dto4spaceus.SpaceRequest, fn func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error) error {
					return fn(ctx, nil, &gatedWriteFakeSpaceContactsSession{space: space})
				},
			},
		}

		_, err := service.CreateMassInvite(ctxGated, CreateMassInviteRequest{
			Invite: dbo4invitus.InviteDbo{
				InviteBase: dbo4invitus.InviteBase{
					Type:    dbo4invitus.InviteTypeMass,
					Channel: "email",
				},
				SpaceID:    spID,
				Status:     dbo4invitus.InviteStatusPending,
				Pin:        "1234",
				MemberRole: const4contactus.SpaceMemberRoleMember,
				Roles:      []string{"contributor"},
				Created: dbmodels.CreatedInfo{
					Client: dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"},
				},
			},
		}, func() dbmodels.RemoteClientInfo {
			return dbmodels.RemoteClientInfo{HostOrApp: "test-app", RemoteAddr: "127.0.0.1"}
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})
}

func TestGatedWrite_CreateInviteToContact(t *testing.T) {
	const gate = "test.gated.contact"
	spID := coretypes.SpaceID("spoptedingroup")
	const inviterUID = "user-inviter"
	const inviterContactID = "contact-inviter"
	const targetContactID = "contact-target"

	session := &fakeContactSession{
		space: dbo4spaceus.NewSpaceEntryWithDbo(spID, &dbo4spaceus.SpaceDbo{
			InviteGate: gate,
			SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypeGroup, Status: dbmodels.StatusActive},
		}),
		contacts: map[string]*briefs4contactus.ContactBrief{
			inviterContactID: {
				UserID:     inviterUID,
				RolesField: with.RolesField{Roles: []string{"owner", "member"}},
			},
		},
	}

	service := NewService(
		sneatcoretesting.NewMemoryDB(),
		WithContactusAccess(&fakeOneShotContactusAccess{session: session}),
	)

	req := InviteContactRequest{
		ContactRequest: ContactRequest{
			SpaceRequest: dto4spaceus.SpaceRequest{SpaceID: spID},
			ContactID:    targetContactID,
		},
		To: dbo4invitus.InviteTo{InviteContact: dbo4invitus.InviteContact{
			Channel:   "link",
			ContactID: targetContactID,
		}},
		MemberRole: const4contactus.SpaceMemberRoleMember,
	}

	t.Run("opted-in gated space refuses invite creation without authorizer (M2)", func(t *testing.T) {
		ctx := facade.NewContextWithUser(context.Background(), facade.NewUserContext(inviterUID))
		ctxGated := facade.NewContextWithUserID(contract4spaceus.WithOptedInGate(ctx, gate, nil), inviterUID)

		_, err := service.CreateOrReuseInviteToContact(ctxGated, req, func() dbmodels.RemoteClientInfo {
			return dbmodels.RemoteClientInfo{HostOrApp: "test", RemoteAddr: "127.0.0.1"}
		})
		require.Error(t, err)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
	})
}

func TestCheckInviteGatedWrite(t *testing.T) {
	spID := coretypes.SpaceID("spcheckinv")
	ctx := context.Background()
	gate := "test.gated.check"

	// Ungated: allowed
	assert.NoError(t, CheckInviteGatedWrite(ctx, nil, spID, "", contract4spaceus.WriteActionCreateInvite, "u1", nil))

	// Opted-in without authorizer: denied
	ctxGated := contract4spaceus.WithOptedInGate(ctx, gate, nil)
	db := sneatcoretesting.NewMemoryDB()
	require.NoError(t, db.RunReadwriteTransaction(ctx, func(txCtx context.Context, tx dal.ReadwriteTransaction) error {
		err := CheckInviteGatedWrite(ctxGated, tx, spID, gate, contract4spaceus.WriteActionCreateInvite, "u1", nil)
		assert.ErrorIs(t, err, contract4spaceus.ErrGatedWriteDenied)
		return nil
	}))
}

type gatedWriteFakeContactusAccess struct {
	ContactusAccess
	runSpaceContactsTx func(ctx facade.ContextWithUser, req dto4spaceus.SpaceRequest, fn func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error) error
}

func (f *gatedWriteFakeContactusAccess) RunSpaceContactsTx(ctx facade.ContextWithUser, req dto4spaceus.SpaceRequest, fn func(facade.ContextWithUser, dal.ReadwriteTransaction, SpaceContactsSession) error) error {
	if f.runSpaceContactsTx != nil {
		return f.runSpaceContactsTx(ctx, req, fn)
	}
	return nil
}

type gatedWriteFakeSpaceContactsSession struct {
	SpaceContactsSession
	space dbo4spaceus.SpaceEntry
}

func (s *gatedWriteFakeSpaceContactsSession) Space() dbo4spaceus.SpaceEntry {
	return s.space
}

func (s *gatedWriteFakeSpaceContactsSession) GetRecords(ctx context.Context, tx dal.ReadSession, records ...dalrecord.Record) error {
	return nil
}
