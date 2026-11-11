package facade4linkage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/linkage/const4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dbo4linkage"
	"github.com/sneat-co/sneat-core-modules/linkage/dto4linkage"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
)

// grantEverythingAccessAuthority is the WORST case for this guard: a caller who
// genuinely holds "owner" on both endpoint Spaces. Before the reservation
// existed, such a caller could mint an edge carrying any module's role names
// through the public route POST /linkage/apply_space_link, with none of that
// module's own preconditions met and no record behind it.
type grantEverythingAccessAuthority struct{}

func (grantEverythingAccessAuthority) VerifyActiveOrdinarySpace(
	context.Context, coretypes.SpaceID, string,
) error {
	return nil
}

func (grantEverythingAccessAuthority) AuthorizeCurrentRoles(
	context.Context, coretypes.SpaceID, string, []string,
) error {
	return nil
}

func reservedRoleRequest(source, target dbo4linkage.RelationshipRoleID) SpaceLinkAuthorizationRequest {
	return SpaceLinkAuthorizationRequest{
		ActorID:       "owner-of-both",
		SourceSpaceID: "space_a",
		TargetSpaceID: "space_b",
		Action:        dto4linkage.SpaceLinkActionAdd,
		Roles:         dto4linkage.SpaceLinkRolePair{Source: source, Target: target},
	}
}

// TestOwnerAuthorizerRefusesAReservedRoleEvenForADualOwner is the S1 guard.
func TestOwnerAuthorizerRefusesAReservedRoleEvenForADualOwner(t *testing.T) {
	authorizer := NewSpaceLinkOwnerAuthorizer(grantEverythingAccessAuthority{})

	for name, request := range map[string]SpaceLinkAuthorizationRequest{
		"both ends reserved": reservedRoleRequest(
			const4linkage.SpaceLinkRoleWindowHost, const4linkage.SpaceLinkRoleWindowHome),
		"source end reserved": reservedRoleRequest(
			const4linkage.SpaceLinkRoleWindowHost, "someOtherRole"),
		"target end reserved": reservedRoleRequest(
			"someOtherRole", const4linkage.SpaceLinkRoleWindowHome),
	} {
		t.Run(name, func(t *testing.T) {
			err := authorizer.AuthorizeSpaceLink(context.Background(), nil, request)
			if err == nil {
				t.Fatal("a dual-owner minted an edge carrying a reserved role")
			}
			if !errors.Is(err, facade.ErrForbidden) {
				t.Fatalf("a reserved-role refusal must be a 403: %v", err)
			}
			if !strings.Contains(err.Error(), "reserved to the windowus module") {
				t.Fatalf("the refusal does not name the owning module: %v", err)
			}
		})
	}
}

// TestOwnerAuthorizerStillGrantsUnreservedRoles keeps the guard from becoming a
// blanket refusal: reserving two strings must not close the Core route.
func TestOwnerAuthorizerStillGrantsUnreservedRoles(t *testing.T) {
	authorizer := NewSpaceLinkOwnerAuthorizer(grantEverythingAccessAuthority{})
	request := reservedRoleRequest("family-origin", "circle-origin")

	memDB := sneatcoretesting.NewMemoryDB()
	seedSpace := func(id coretypes.SpaceID) dbo4spaceus.SpaceEntry {
		now := time.Now()
		dbo := &dbo4spaceus.SpaceDbo{}
		dbo.Type = coretypes.SpaceTypeTeam
		dbo.Title = string(id)
		dbo.Status = dbmodels.StatusActive
		dbo.UserIDs = []string{request.ActorID}
		dbo.CreatedBy = request.ActorID
		dbo.CreatedAt = now
		dbo.UpdatedBy = request.ActorID
		dbo.UpdatedAt = now
		dbo.Version = 1
		return dbo4spaceus.NewSpaceEntryWithDbo(id, dbo)
	}
	ctx := context.Background()
	if err := memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := tx.Set(c, seedSpace("space_a").Record); err != nil {
			return err
		}
		return tx.Set(c, seedSpace("space_b").Record)
	}); err != nil {
		t.Fatalf("failed to seed test spaces: %v", err)
	}
	_ = memDB.RunReadwriteTransaction(ctx, func(c context.Context, tx dal.ReadwriteTransaction) error {
		if err := authorizer.AuthorizeSpaceLink(c, tx, request); err != nil {
			t.Fatalf("an ordinary role pair was refused: %v", err)
		}
		return nil
	})
}

// TestReservedRolesAreCheckedBeforeOwnership pins the ORDER. If the ownership
// check ran first, a caller who owns neither Space would get an ownership
// refusal and never learn the pair is reserved -- harmless -- but a caller who
// owns both would reach the proof check and, with an empty proof, be GRANTED.
// The reservation only closes the hole if it is first.
func TestReservedRolesAreCheckedBeforeOwnership(t *testing.T) {
	authorizer := NewSpaceLinkOwnerAuthorizer(refuseEverythingAccessAuthority{})
	request := reservedRoleRequest(
		const4linkage.SpaceLinkRoleWindowHost, const4linkage.SpaceLinkRoleWindowHome)
	err := authorizer.AuthorizeSpaceLink(context.Background(), nil, request)
	if err == nil {
		t.Fatal("expected a refusal")
	}
	if !strings.Contains(err.Error(), "reserved to the windowus module") {
		t.Fatalf("the reservation check no longer runs first: %v", err)
	}
}

type refuseEverythingAccessAuthority struct{}

func (refuseEverythingAccessAuthority) VerifyActiveOrdinarySpace(
	context.Context, coretypes.SpaceID, string,
) error {
	return facade.ErrUnauthorized
}

func (refuseEverythingAccessAuthority) AuthorizeCurrentRoles(
	context.Context, coretypes.SpaceID, string, []string,
) error {
	return facade.ErrUnauthorized
}

func TestReservationTableIsACopy(t *testing.T) {
	reserved := const4linkage.ReservedSpaceLinkRoles()
	if reserved[const4linkage.SpaceLinkRoleWindowHost] != "windowus" {
		t.Fatalf("windowHost is not reserved to windowus: %v", reserved)
	}
	delete(reserved, const4linkage.SpaceLinkRoleWindowHost)
	if _, stillReserved := const4linkage.SpaceLinkRoleOwner(const4linkage.SpaceLinkRoleWindowHost); !stillReserved {
		t.Fatal("ReservedSpaceLinkRoles returned the package-level map")
	}
	if _, reservedAtAll := const4linkage.SpaceLinkRoleOwner("family-origin"); reservedAtAll {
		t.Fatal("an ordinary role is reported as reserved")
	}
}
