package facade4spaceus

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

func TestHistoryR6CreateLineageFailureLeavesNativeRecordsUntouched(t *testing.T) {
	db := newProtectedMemoryDB(t)
	user := newLifecycleCreationUser(t)
	user.Data.AccountContinuityID = "0123456789abcdef0123456789abcdef"
	insertRenameFixtures(t, db, user.Record)
	failure := errors.New("r6 create lineage unavailable")
	params := CreateSpaceParams{User: user, Changes: new(dalrecord.Changes)}
	err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		err := createSpaceTxWithCreatorRolesAndLineageFactory(ctx, tx, time.Now().UTC(), dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypeGroup, Title: "R6 ordinary space", RequestID: "r6lineage"}, &params, nil, func() (string, error) { return "", failure })
		require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
		return err
	})
	require.ErrorIs(t, err, failure)
	require.ErrorContains(t, err, "failed to mint space lineage ID")
	require.Nil(t, params.Space.Key, "failure precedes construction of any Space record")
	require.False(t, params.Created)
	loaded := dbo4userus.NewUserEntry(user.ID)
	require.NoError(t, db.Get(context.Background(), loaded.Record))
	require.Equal(t, *user.Data, *loaded.Data)
}

func TestHistoryR6BootstrapFactoriesFailBeforeNativeWrites(t *testing.T) {
	for _, stage := range []string{"lineage", "account", "owner_read"} {
		t.Run(stage, func(t *testing.T) {
			db := newProtectedMemoryDB(t)
			seq := atomic.AddUint64(&historyTestGateSeq, 1)
			gate := fmt.Sprintf("test.r6.bootstrap.%s.%d", stage, seq)
			spaceID := coretypes.SpaceID(fmt.Sprintf("r6_boot_%s_%d", stage, seq))
			require.NoError(t, c.RegisterSpaceRolePolicy(c.SpaceRolePolicy{Gate: gate, ReservedSpaceIDs: []coretypes.SpaceID{spaceID}, RequiredSpaceType: coretypes.SpaceTypeCompany, RequiredMarker: "r6marker", ReservedRoles: []string{"r6-system"}}))
			request := c.BootstrapReservedSpaceRequest{SpaceID: spaceID, Gate: gate, SpaceType: coretypes.SpaceTypeCompany, Marker: "r6marker", Title: "R6 native bootstrap", OwnerUserID: "r6_owner", ReservedUserID: "r6_system", SystemContactID: "r6_contact", SystemRoles: []string{"r6-system"}}
			failure := errors.New("r6 bootstrap identity unavailable")
			epochCalls, lineageCalls, accountCalls := 0, 0, 0
			err := runOrderedRW(t, db, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				use := tx
				if stage == "owner_read" {
					use = historyR4ResourceFaultTx{ReadwriteTransaction: tx, key: dbo4userus.NewUserKey(request.OwnerUserID).String(), mode: "get_error", err: failure}
				}
				_, err := bootstrapReservedSpaceTxWorkerWithFactories(ctx, use, time.Now().UTC(), request, &fakeBootstrapContributor{id: "r6"},
					func() (string, error) { epochCalls++; return "0123456789abcdef0123456789abcdef", nil },
					func() (string, error) {
						lineageCalls++
						if stage == "lineage" {
							return "", failure
						}
						return "abcdef0123456789abcdef0123456789", nil
					},
					func() (string, error) { accountCalls++; return "", failure })
				require.False(t, tx.(*orderEnforcingReadwriteTx).seenWrite)
				return err
			})
			require.ErrorIs(t, err, failure)
			require.Equal(t, 1, epochCalls)
			require.Equal(t, 1, lineageCalls)
			if stage == "lineage" || stage == "owner_read" {
				require.Zero(t, accountCalls)
			} else {
				require.Equal(t, 1, accountCalls)
			}
			for _, key := range []*dalrecord.Key{dbo4spaceus.NewSpaceEntry(spaceID).Key, dbo4userus.NewUserKey(request.ReservedUserID), dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", request.SystemContactID), contract4authority.ReservedPrincipalClaimKey(request.ReservedUserID)} {
				exists, err := db.Exists(context.Background(), key)
				require.NoError(t, err)
				require.False(t, exists, key.String())
			}
		})
	}
}
