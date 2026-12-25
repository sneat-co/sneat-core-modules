package facade4spaceus

import (
	"context"
	"errors"
	"testing"

	"github.com/dal-go/dalgo/dal"
	"github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/spaceus/dto4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
)

func seedUserWithSpaces(t *testing.T, db dal.DB, userID string, spaceIDs ...string) {
	t.Helper()
	user := dbo4userus.NewUserEntry(userID)
	user.Data.CountryID = "--"
	user.Data.Status = dbmodels.StatusActive
	user.Data.Gender = dbmodels.GenderUnknown
	user.Data.AgeGroup = dbmodels.AgeGroupAdult
	user.Data.Type = briefs4contactus.ContactTypePerson
	user.Data.Names = &person.NameFields{FirstName: "Reader"}
	user.Data.Created = dbmodels.CreatedInfo{
		Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"},
	}
	user.Data.Spaces = make(map[string]*dbo4userus.UserSpaceBrief)
	for _, id := range spaceIDs {
		brief := new(dbo4userus.UserSpaceBrief)
		brief.Title, brief.Type, brief.Status, brief.UserContactID = "old title", coretypes.SpaceTypeClub, dbmodels.StatusActive, "c1"
		brief.Roles = []string{"member"}
		user.Data.Spaces[id] = brief
		user.Data.SpaceIDs = append(user.Data.SpaceIDs, id)
	}
	require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
		return tx.Set(ctx, user.Record)
	}))
}

func TestGetMySpaces(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedSpace(t, db, "work", "Work", coretypes.SpaceTypeCompany, "", []string{"u1", "u2"})
	seedSpace(t, db, "family1", "", coretypes.SpaceTypeFamily, "", []string{"u1"})
	seedSpace(t, db, "home", "", "private", "", []string{"u1"}) // the type's former name
	seedSpace(t, db, "left", "Left", coretypes.SpaceTypeClub, "", []string{"u2"})
	seedSpace(t, db, "archived", "Archived", coretypes.SpaceTypeClub, "", []string{"u1"})
	seedSpace(t, db, "unlisted", "Unlisted", coretypes.SpaceTypeClub, "", []string{"u1"})
	for id, change := range map[string]func(*dbo4spaceus.SpaceDbo){
		"archived": func(dbo *dbo4spaceus.SpaceDbo) { dbo.Status = dbmodels.StatusArchived },
		"family1":  func(dbo *dbo4spaceus.SpaceDbo) { dbo.Timezone = &dbmodels.Timezone{Iana: "Europe/Dublin"} },
	} {
		space := dbo4spaceus.NewSpaceEntry(coretypes.SpaceID(id))
		require.NoError(t, db.Get(context.Background(), space.Record))
		change(space.Data)
		require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
			return tx.Set(ctx, space.Record)
		}))
	}
	seedUserWithSpaces(t, db, "u1", "work", "family1", "home", "left", "archived", "deleted", "not/an/id")

	response, err := GetMySpaces(childSpacesCtx(db, nil, "u1"))
	require.NoError(t, err)
	require.Equal(t, []dto4spaceus.MySpace{
		{ID: "family1", Type: coretypes.SpaceTypeFamily, TimeZone: "Europe/Dublin"},
		{ID: "home", Type: coretypes.SpaceTypePersonal},
		{ID: "work", Type: coretypes.SpaceTypeCompany, Title: "Work"},
	}, response.Spaces)
}

func TestGetMySpacesWithoutAny(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedUserWithSpaces(t, db, "u1")
	for _, userID := range []string{"u1", "never-opened-an-app"} {
		response, err := GetMySpaces(childSpacesCtx(db, nil, userID))
		require.NoError(t, err)
		require.NotNil(t, response.Spaces)
		require.Empty(t, response.Spaces)
	}
}

type failingReadsDB struct {
	dal.DB
	get, getMulti error
}

func (db failingReadsDB) Get(ctx context.Context, r record.Record) error {
	if db.get != nil {
		return db.get
	}
	return db.DB.Get(ctx, r)
}

func (db failingReadsDB) GetMulti(context.Context, []record.Record) error { return db.getMulti }

func TestGetMySpacesErrors(t *testing.T) {
	db := sneatcoretesting.NewMemoryDB()
	seedUserWithSpaces(t, db, "u1", "family1")
	failure := errors.New("storage is down")

	_, err := GetMySpaces(facade.NewContextWithUser(context.Background(), nil))
	require.ErrorIs(t, err, facade.ErrUnauthenticated)
	for name, ctx := range map[string]facade.ContextWithUser{
		"no database": childSpacesCtx(nil, failure, "u1"),
		"user":        childSpacesCtx(failingReadsDB{DB: db, get: failure}, nil, "u1"),
		"spaces":      childSpacesCtx(failingReadsDB{DB: db, getMulti: failure}, nil, "u1"),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := GetMySpaces(ctx)
			require.ErrorIs(t, err, failure)
		})
	}
}
