package facade4auth

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/facade4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dal4userus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/dto4auth"
	"github.com/sneat-co/sneat-go-core/sneatauth"
)

// N7 "create later": an existing user who calls init with default Spaces gets
// each MISSING default Space (family, personal) exactly once. A user who has
// only a non-default Space (e.g. an AskStage host's team Space) is no longer
// skipped. Repeating init creates nothing more.
func TestCreateUserRecordsTxWorker_CreatesMissingDefaultSpacesIdempotently(t *testing.T) {
	origCreateSpace := createSpaceTxWorker
	origUpdate := updateUserRecordWithInitData
	defer func() {
		createSpaceTxWorker = origCreateSpace
		updateUserRecordWithInitData = origUpdate
	}()
	updateUserRecordWithInitData = func(dto4auth.DataToCreateUser, *dal4userus.UserWorkerParams) error { return nil }
	var created []coretypes.SpaceType
	createSpaceTxWorker = func(_ context.Context, _ dal.ReadwriteTransaction, _ time.Time, request dto4spaceus.CreateSpaceRequest, params *facade4spaceus.CreateSpaceParams) error {
		created = append(created, request.Type)
		params.User.Data.Spaces[string(request.Type)+"ID"] = &dbo4userus.UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: request.Type}}
		return nil
	}
	family, personal, team := coretypes.SpaceTypeFamily, coretypes.SpaceTypePersonal, coretypes.SpaceTypeTeam
	both := []coretypes.SpaceType{family, personal}
	tests := []struct {
		name          string
		has           []coretypes.SpaceType
		defaultSpaces bool
		want          []coretypes.SpaceType
	}{
		{name: "no_spaces", want: both, defaultSpaces: true},
		{name: "team_only", has: []coretypes.SpaceType{team}, defaultSpaces: true, want: both},
		{name: "family_only", has: []coretypes.SpaceType{family}, defaultSpaces: true, want: []coretypes.SpaceType{personal}},
		{name: "personal_only", has: []coretypes.SpaceType{personal}, defaultSpaces: true, want: []coretypes.SpaceType{family}},
		{name: "both_and_team", has: []coretypes.SpaceType{family, personal, team}, defaultSpaces: true},
		{name: "team_only_without_default_spaces", has: []coretypes.SpaceType{team}},
		{name: "no_spaces_without_default_spaces"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			user := dbo4userus.NewUserEntryWithDbo("u1", &dbo4userus.UserDbo{Spaces: map[string]*dbo4userus.UserSpaceBrief{}})
			for _, spaceType := range tt.has {
				user.Data.Spaces[string(spaceType)+"ID"] = &dbo4userus.UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: spaceType}}
			}
			user.Record.SetError(nil) // the user record exists
			params := &CreateUserWorkerParams{UserWorkerParams: &dal4userus.UserWorkerParams{User: user}}
			for round := 1; round <= 2; round++ {
				created = nil
				if err := CreateUserRecordsTxWorker(context.Background(), nil, &sneatauth.AuthUserInfo{}, dto4auth.DataToCreateUser{}, params, tt.defaultSpaces); err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				want := tt.want
				if round == 2 {
					want = nil // idempotent: nothing is missing any more
				}
				if !reflect.DeepEqual(created, want) {
					t.Errorf("round %d: created %v, want %v", round, created, want)
				}
			}
		})
	}
}

func TestHasAllDefaultSpaces(t *testing.T) {
	brief := func(spaceType coretypes.SpaceType) *dbo4userus.UserSpaceBrief {
		return &dbo4userus.UserSpaceBrief{SpaceBrief: dbo4spaceus.SpaceBrief{Type: spaceType}}
	}
	for name, tt := range map[string]struct {
		spaces map[string]*dbo4userus.UserSpaceBrief
		want   bool
	}{
		"nil":      {},
		"team":     {spaces: map[string]*dbo4userus.UserSpaceBrief{"t": brief(coretypes.SpaceTypeTeam)}},
		"family":   {spaces: map[string]*dbo4userus.UserSpaceBrief{"f": brief(coretypes.SpaceTypeFamily)}},
		"personal": {spaces: map[string]*dbo4userus.UserSpaceBrief{"p": brief(coretypes.SpaceTypePersonal)}},
		"both":     {spaces: map[string]*dbo4userus.UserSpaceBrief{"f": brief(coretypes.SpaceTypeFamily), "p": brief(coretypes.SpaceTypePersonal)}, want: true},
	} {
		if got := hasAllDefaultSpaces(&dbo4userus.UserDbo{Spaces: tt.spaces}); got != tt.want {
			t.Errorf("%s: hasAllDefaultSpaces = %v, want %v", name, got, tt.want)
		}
	}
}
