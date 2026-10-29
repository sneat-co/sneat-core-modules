package dal4spaceus

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dal-go/dalgo/dal"
	dalrecord "github.com/dal-go/record"
	"github.com/sneat-co/sneat-core-modules/spaceus/dbo4spaceus"
	"github.com/sneat-co/sneat-core-modules/userus/dbo4userus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/briefs4contactus"
	"github.com/sneat-co/sneat-ext-contracts/contactus/contactusmodels/const4contactus"
	"github.com/sneat-co/sneat-go-core/coretypes"
	"github.com/sneat-co/sneat-go-core/facade"
	"github.com/sneat-co/sneat-go-core/models/dbmodels"
	"github.com/sneat-co/sneat-go-core/sneatcoretesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/strongo/strongoapp/person"
	"github.com/strongo/strongoapp/with"
)

const ownerTestSpaceID coretypes.SpaceID = "ownerspace"

func ownerTestUser(userID string, space dbo4spaceus.SpaceEntry, role string) dbo4userus.UserEntry {
	data := new(dbo4userus.UserDbo)
	data.Type = briefs4contactus.ContactTypePerson
	data.Status = dbmodels.StatusActive
	data.Names = &person.NameFields{FirstName: "First", LastName: "Last"}
	data.Gender = "unknown"
	data.AgeGroup = "unknown"
	data.CountryID = with.UnknownCountryID
	data.CreatedAt = time.Now()
	data.CreatedBy = userID
	data.Created = dbmodels.CreatedInfo{Client: dbmodels.RemoteClientInfo{HostOrApp: "unit-test", RemoteAddr: "127.0.0.1"}}
	data.SetSpaceBrief(space.ID, &dbo4userus.UserSpaceBrief{
		SpaceBrief:    space.Data.SpaceBrief,
		UserContactID: userID + "-contact",
		Roles:         []string{role},
	})
	return dbo4userus.NewUserEntryWithDbo(userID, data)
}

func TestReadSpaceOwnerInSession(t *testing.T) {
	const ownerID = "owner"
	for _, tc := range []struct {
		name    string
		actorID string
		spaceID coretypes.SpaceID
		mutate  func(space dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry)
		wantErr bool
	}{
		{name: "current_owner"},
		{name: "anonymous", actorID: "-", wantErr: true},
		{name: "missing_space", spaceID: "nospace", wantErr: true},
		{name: "missing_user", actorID: "nobody", wantErr: true},
		{name: "inactive_user", mutate: func(_ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) {
			user.Data.Status = dbmodels.StatusArchived
		}, wantErr: true},
		{name: "merged_user", mutate: func(_ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) {
			user.Data.MergedIntoUserID = "survivor"
		}, wantErr: true},
		{name: "not_in_space_user_ids", mutate: func(space dbo4spaceus.SpaceEntry, _ dbo4userus.UserEntry) {
			space.Data.UserIDs = []string{"someone-else"}
		}, wantErr: true},
		{name: "space_not_in_user_space_ids", mutate: func(_ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) {
			user.Data.SpaceIDs = nil
			user.Data.Spaces = nil
		}, wantErr: true},
		{name: "brief_without_owner_role", mutate: func(_ dbo4spaceus.SpaceEntry, user dbo4userus.UserEntry) {
			user.Data.Spaces[string(ownerTestSpaceID)].Roles = []string{const4contactus.SpaceMemberRoleMember}
		}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			space := dbo4spaceus.NewSpaceEntryWithDbo(ownerTestSpaceID, validSpaceDbo(ownerID))
			user := ownerTestUser(ownerID, space, const4contactus.SpaceMemberRoleOwner)
			if tc.mutate != nil {
				tc.mutate(space, user)
			}
			db := sneatcoretesting.NewMemoryDB()
			require.NoError(t, db.RunReadwriteTransaction(context.Background(), func(ctx context.Context, tx dal.ReadwriteTransaction) error {
				for _, rec := range []dalrecord.Record{space.Record, user.Record} {
					if err := tx.Set(ctx, rec); err != nil {
						return err
					}
				}
				return nil
			}))
			actorID, spaceID := tc.actorID, tc.spaceID
			if actorID == "" {
				actorID = ownerID
			} else if actorID == "-" {
				actorID = ""
			}
			if spaceID == "" {
				spaceID = ownerTestSpaceID
			}
			gotSpace, gotUser, err := ReadSpaceOwnerInSession(context.Background(), db, spaceID, actorID)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrNotSpaceOwner)
				assert.True(t, IsNotSpaceOwner(err))
				assert.ErrorIs(t, err, facade.ErrForbidden)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, ownerTestSpaceID, gotSpace.ID)
			assert.Equal(t, ownerID, gotUser.ID)
		})
	}
}

type failingMultiGetter struct{ dal.ReadSession }

var errOwnerRead = errors.New("read failed")

func (failingMultiGetter) GetMulti(context.Context, []dalrecord.Record) error { return errOwnerRead }

func TestReadSpaceOwnerInSessionReadError(t *testing.T) {
	_, _, err := ReadSpaceOwnerInSession(context.Background(), failingMultiGetter{}, ownerTestSpaceID, "owner")
	require.ErrorIs(t, err, errOwnerRead)
	assert.False(t, IsNotSpaceOwner(err))
}
