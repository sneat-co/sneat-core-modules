package facade4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/stretchr/testify/require"
)

func personalCapabilityRequest() contract4spaceus.ReserveCapabilityRequest {
	return contract4spaceus.ReserveCapabilityRequest{
		SpaceID: personalOwnerSpace, Capability: "datatug", Purpose: "detective-demo-create", Stage: "enable-datatug", CommandID: "demo-operation",
	}
}

func TestCapabilityAuthorityPersonalActivationIsAtomicSingleUseAndIdempotent(t *testing.T) {
	db := personalOwnerFixture(t)
	authority := NewCapabilityAuthority()
	caller := facade.NewContextWithUserID(context.Background(), personalOwnerBuyer)
	request := personalCapabilityRequest()
	before := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), before.Record))
	observedAt := before.Data.UpdatedAt.Add(time.Minute).UTC()

	// Planning performs only reads. The owning domain command may still refuse,
	// even after Apply, without leaving a capability marker behind.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt)
		require.NoError(t, err)
		require.NotNil(t, plan)
		return nil
	}))
	unchanged := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), unchanged.Record))
	require.Equal(t, before.Data, unchanged.Data)

	rejected := errors.New("domain command rejected")
	err := db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt)
		if err != nil {
			return err
		}
		if err := plan.Apply(ctx, tx); err != nil {
			return err
		}
		return rejected
	})
	require.ErrorIs(t, err, rejected)
	require.NoError(t, db.Get(context.Background(), unchanged.Record))
	require.Equal(t, before.Data, unchanged.Data)

	var abandoned contract4spaceus.PreparedRoleCapabilityActivation
	require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		var err error
		abandoned, err = authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt)
		if err != nil {
			return err
		}
		return rejected
	}), rejected)
	require.ErrorContains(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return abandoned.Apply(ctx, tx)
	}), "transaction that prepared it")

	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt)
		if err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	}))
	after := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), after.Record))
	require.Contains(t, after.Data.Modules, "datatug")
	require.Equal(t, before.Data.Version+1, after.Data.Version)
	require.Equal(t, observedAt, after.Data.UpdatedAt)
	require.Equal(t, personalOwnerBuyer, after.Data.UpdatedBy)

	// Reaching the same capability from another accepted operation is a no-op.
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt.Add(time.Minute))
		if err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	}))
	retained := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
	require.NoError(t, db.Get(context.Background(), retained.Record))
	require.Equal(t, after.Data, retained.Data)

	require.ErrorContains(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		plan, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, observedAt.Add(2*time.Minute))
		if err != nil {
			return err
		}
		if err := plan.Apply(ctx, tx); err != nil {
			return err
		}
		return plan.Apply(ctx, tx)
	}), "already been applied")
}

func TestCapabilityAuthorityPersonalActivationRejectsInvalidOwnershipAndOrdinaryTargets(t *testing.T) {
	request := personalCapabilityRequest()
	for _, test := range []struct {
		name   string
		actor  string
		mutate func(context.Context, dal.ReadwriteTransaction) error
	}{
		{name: "foreign actor", actor: "other"},
		{name: "inactive user", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(personalOwnerBuyer)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			user.Data.Status = dbmodels.StatusArchived
			return tx.Set(ctx, user.Record)
		}},
		{name: "multiple personal spaces", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(personalOwnerBuyer)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			user.Data.SetSpaceBrief("personal2", &dbo4userus.UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypePersonal, Status: dbmodels.StatusActive}, UserContactID: "second-contact", Roles: []string{const4contactus.SpaceMemberRoleOwner}})
			return tx.Set(ctx, user.Record)
		}},
		{name: "missing reciprocal user index", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(personalOwnerBuyer)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldName("spaceIDs", []string{})})
		}},
		{name: "missing owner contact", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(personalOwnerBuyer)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			return tx.Update(ctx, user.Key, []update.Update{update.ByFieldPath([]string{"spaces", string(personalOwnerSpace), "userContactID"}, "")})
		}},
		{name: "owner role revoked", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			user := dbo4userus.NewUserEntry(personalOwnerBuyer)
			if err := tx.Get(ctx, user.Record); err != nil {
				return err
			}
			user.Data.Spaces[string(personalOwnerSpace)].Roles = []string{const4contactus.SpaceMemberRoleMember}
			return tx.Set(ctx, user.Record)
		}},
		{name: "inactive space", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			space := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
			if err := tx.Get(ctx, space.Record); err != nil {
				return err
			}
			space.Data.Status = dbmodels.StatusArchived
			return tx.Set(ctx, space.Record)
		}},
		{name: "ordinary space", mutate: func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			space := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
			if err := tx.Get(ctx, space.Record); err != nil {
				return err
			}
			space.Data.Type = coretypes.SpaceTypeFamily
			return tx.Set(ctx, space.Record)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			db := personalOwnerFixture(t)
			if test.mutate != nil {
				require.NoError(t, db.RunReadwriteTransaction(context.Background(), test.mutate))
			}
			actor := test.actor
			if actor == "" {
				actor = personalOwnerBuyer
			}
			caller := facade.NewContextWithUserID(context.Background(), actor)
			err := db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
				_, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, tx, request, time.Now().UTC())
				return err
			})
			require.ErrorIs(t, err, facade.ErrUnauthorized)
			space := dbo4spaceus.NewSpaceEntry(personalOwnerSpace)
			require.NoError(t, db.Get(context.Background(), space.Record))
			require.NotContains(t, space.Data.Modules, request.Capability)
		})
	}

	db := personalOwnerFixture(t)
	caller := facade.NewContextWithUserID(context.Background(), personalOwnerBuyer)
	require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		_, err := NewCapabilityAuthority().PlanRoleCapabilityActivationInTransaction(caller, tx, contract4spaceus.ReserveRoleCapabilityRequest{ReserveCapabilityRequest: request, RequiredRoles: []string{const4contactus.SpaceMemberRoleOwner}}, time.Now().UTC())
		return err
	}), facade.ErrUnauthorized)
	require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		_, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, tx, request, time.Time{})
		return err
	}), facade.ErrUnauthorized)
	require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		var authority *CapabilityAuthority
		_, err := authority.PlanPersonalCapabilityActivationInTransaction(caller, tx, request, time.Now().UTC())
		return err
	}), facade.ErrUnauthorized)
	_, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, nil, request, time.Now().UTC())
	require.ErrorIs(t, err, facade.ErrUnauthorized)
	request.Capability = "invalid capability"
	require.Error(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		_, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(caller, tx, request, time.Now().UTC())
		return err
	}))
	request = personalCapabilityRequest()
	require.ErrorIs(t, db.RunReadwriteTransaction(context.Background(), func(_ context.Context, tx dal.ReadwriteTransaction) error {
		_, err := NewCapabilityAuthority().PlanPersonalCapabilityActivationInTransaction(facade.NewContextWithUser(context.Background(), nil), tx, request, time.Now().UTC())
		return err
	}), facade.ErrUnauthenticated)
}
