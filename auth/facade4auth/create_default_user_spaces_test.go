package facade4auth

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record/update"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/strongo/strongoapp/appuser"
)

func stubVerifyPersonalSpaceOwner(t *testing.T, stub func(context.Context, dal.ReadTransaction, string, coretypes.SpaceID) error) {
	t.Helper()
	previous := verifyPersonalSpaceOwner
	t.Cleanup(func() { verifyPersonalSpaceOwner = previous })
	verifyPersonalSpaceOwner = stub
}

func TestExistingUserNeedsDefaultSpacesRefusesTwoPersonalBriefs(t *testing.T) {
	stubVerifyPersonalSpaceOwner(t, func(context.Context, dal.ReadTransaction, string, coretypes.SpaceID) error {
		t.Fatal("ownership must not be read for a user the resolver refuses outright")
		return nil
	})
	user := dbo4userus.NewUserEntry("two-personal")
	user.Data.Status = "active"
	for _, id := range []coretypes.SpaceID{"personal1", "personal2"} {
		user.Data.SetSpaceBrief(id, &dbo4userus.UserSpaceBrief{
			SpaceBrief:    dbo4spaceus.SpaceBrief{Type: coretypes.SpaceTypePersonal},
			UserContactID: "self",
		})
	}
	needs, refused, err := existingUserNeedsDefaultSpaces(context.Background(), nil, user)
	if err != nil || needs || !refused {
		t.Fatalf("needs=%v refused=%v err=%v, want a refusal and no error", needs, refused, err)
	}
}

// A failure to read the ownership (not a refusal) fails init, so the transaction can retry.
func TestInitFailsWhenPersonalOwnershipCannotBeRead(t *testing.T) {
	fixtureCtx, memoryDB, _ := personalResolverFixture(t)
	userID := fixtureCtx.User().GetUserID()
	ctx := facade.NewContextWithUserID(facade.WithSneatDB(fixtureCtx, memoryDB), userID)
	request := dto4auth.DataToCreateUser{
		AuthAccount: appuser.AccountKey{Provider: "password", ID: "resolver@example.test"},
		Email:       "resolver@example.test", EmailIsVerified: true,
		RemoteClient: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	if _, err := CreateUserRecords(ctx, request, false); err != nil {
		t.Fatalf("sign-up: %v", err)
	}
	if _, err := facade4spaceus.CreateSpace(ctx, dto4spaceus.CreateSpaceRequest{Type: coretypes.SpaceTypePersonal}); err != nil {
		t.Fatalf("create personal Space: %v", err)
	}
	readErr := errors.New("transient read failure")
	stubVerifyPersonalSpaceOwner(t, func(context.Context, dal.ReadTransaction, string, coretypes.SpaceID) error {
		return readErr
	})
	if _, err := CreateUserRecords(ctx, request, true); !errors.Is(err, readErr) {
		t.Fatalf("init err = %v, want the ownership read error", err)
	}
}

func TestLastUpdatePerPath(t *testing.T) {
	got := lastUpdatePerPath([]update.Update{
		update.ByFieldPath([]string{"spaces", "a"}, 1),
		update.ByFieldName("spaceIDs", []string{"a"}),
		update.ByFieldName("names", "first"),
		update.ByFieldName("spaces.b", 2),
		update.ByFieldName("spaceIDs", []string{"a", "b"}),
		update.ByFieldPath([]string{"spaces", "a"}, 3),
	})
	if len(got) != 4 {
		t.Fatalf("got %d updates, want 4: %+v", len(got), got)
	}
	if got[0].Value() != 3 || got[3].Value() != 2 {
		t.Errorf("spaces.a=%v spaces.b=%v, want the last values 3 and 2", got[0].Value(), got[3].Value())
	}
	if got[2].FieldName() != "names" || got[2].Value() != "first" {
		t.Errorf("names update = %s %v, want a separate plain-name update kept", got[2].FieldName(), got[2].Value())
	}
	if ids := got[1].Value().([]string); len(ids) != 2 || got[1].FieldName() != "spaceIDs" {
		t.Errorf("spaceIDs update = %s %v, want the full list", got[1].FieldName(), ids)
	}
	if err := checkFirestoreUpdatePaths(got); err != nil {
		t.Errorf("deduplicated updates rejected: %v", err)
	}
}
