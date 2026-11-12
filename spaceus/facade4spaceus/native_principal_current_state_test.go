// Copyright 2026 Sneat Co.
package facade4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/auth/contract4authority"
	c "github.com/sneat-co/sneat-core-modules/spaceus/contract4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/stretchr/testify/require"
)

type currentPrincipalReadFault struct {
	dal.ReadTransaction
	key *record.Key
}

func (tx currentPrincipalReadFault) Get(ctx context.Context, r record.Record) error {
	if r.Key().String() == tx.key.String() {
		return errors.New("controlled current authority read failure")
	}
	return tx.ReadTransaction.Get(ctx, r)
}
func TestCurrentSystemPrincipalUsesActualBootstrapState(t *testing.T) {
	resetContactusBootstrapContributorForTest()
	t.Cleanup(resetContactusBootstrapContributorForTest)
	RegisterContactusBootstrapContributor(&fakeBootstrapContributor{id: "current_native"})
	const spaceID coretypes.SpaceID = "current_native_company"
	const gate = "commitius.current_native"
	require.NoError(t, c.RegisterSpaceRolePolicy(c.SpaceRolePolicy{Gate: gate, ReservedSpaceIDs: []coretypes.SpaceID{spaceID}, RequiredSpaceType: coretypes.SpaceTypeCompany, RequiredMarker: "current_native_marker", ReservedRoles: []string{"cm-system"}}))
	for _, kind := range []string{"healthy", "space-type", "space-status", "space-user", "claim-membership", "claim-binding", "user-marker", "user-status", "user-merged", "user-account", "user-brief", "user-contact", "user-space", "space-read", "claim-read", "contact-read", "user-read"} {
		t.Run(kind, func(t *testing.T) {
			db := setupTestDB(t)
			ctx := context.Background()
			request := c.BootstrapReservedSpaceRequest{SpaceID: spaceID, Gate: gate, SpaceType: coretypes.SpaceTypeCompany, Marker: "current_native_marker", Title: "Current native company", OwnerUserID: "human_owner_current", ReservedUserID: "system_current", SystemContactID: "system", SystemRoles: []string{"cm-system"}}
			result, err := BootstrapReservedSpace(ctx, db, request)
			require.NoError(t, err)
			user := dbo4userus.NewUserEntry(result.ReservedUserID)
			space := dbo4spaceus.NewSpaceEntry(result.SpaceID)
			var claim contract4authority.ReservedPrincipalClaim
			claimRecord := record.NewRecordWithData(contract4authority.ReservedPrincipalClaimKey(result.ReservedUserID), &claim)
			require.NoError(t, db.GetMulti(ctx, []record.Record{user.Record, space.Record, claimRecord}))
			params := c.VerifySystemPrincipalParams{SpaceID: spaceID, ContactID: result.SystemContactID, ExpectedUserID: result.ReservedUserID, Gate: gate, RequiredRole: "cm-system", ExpectedMembershipGeneration: claim.MembershipGeneration, ExpectedBindingGeneration: claim.BindingGeneration}
			verify := func() error {
				return db.RunReadonlyTransaction(ctx, func(ctx context.Context, tx dal.ReadTransaction) error {
					var fault *record.Key
					switch kind {
					case "space-read":
						fault = space.Record.Key()
					case "claim-read":
						fault = claimRecord.Key()
					case "contact-read":
						fault = dbo4spaceus.NewSpaceModuleItemKey(spaceID, "contactus", "contacts", result.SystemContactID)
					case "user-read":
						fault = user.Record.Key()
					}
					if fault != nil {
						return VerifySystemPrincipalInTransaction(ctx, currentPrincipalReadFault{tx, fault}, params)
					}
					return VerifySystemPrincipalInTransaction(ctx, tx, params)
				})
			}
			switch kind {
			case "space-type":
				space.Data.Type = coretypes.SpaceTypeTeam
			case "space-status":
				space.Data.Status = "archived"
			case "space-user":
				space.Data.UserIDs = nil
			case "claim-membership":
				claim.MembershipGeneration = "changed"
			case "claim-binding":
				claim.BindingGeneration = "changed"
			case "user-marker":
				user.Data.BootstrapMarker = "other"
			case "user-status":
				user.Data.Status = "deleted"
			case "user-merged":
				user.Data.MergedIntoUserID = "different_account"
			case "user-account":
				user.Data.AccountContinuityID = ""
			case "user-brief":
				user.Data.Spaces = nil
				user.Data.SpaceIDs = nil
			case "user-contact":
				user.Data.Spaces[string(spaceID)].UserContactID = "other"
			case "user-space":
				user.Data.SpaceIDs = nil
				user.Data.Spaces = nil
			}
			require.NoError(t, db.RunReadwriteTransaction(ctx, func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				for _, r := range []record.Record{space.Record, user.Record, claimRecord} {
					if err := tx.Set(ctx, r); err != nil {
						return err
					}
				}
				return nil
			}))
			if kind == "healthy" {
				require.NoError(t, verify())
				_, err = BootstrapReservedSpace(ctx, db, request)
				require.NoError(t, err)
				require.NoError(t, verify())
			} else {
				require.Error(t, verify())
			}
			// Canonical reserved SYSTEM remains a Person, never a new contact type.
			require.Equal(t, briefs4contactus.ContactType(briefs4contactus.ContactTypePerson), user.Data.Type)
		})
	}
}
